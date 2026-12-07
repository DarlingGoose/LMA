package template

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/google/uuid"
)

const (
	// TemplateSchemaVersion is the current declarative workflow definition version.
	TemplateSchemaVersion = "1"
	// MaxTemplateBytes caps raw template definition size.
	MaxTemplateBytes = 256 * 1024
)

// TemplateMode declares whether a template compiles directly to a fixed DAG or
// constrains a dynamic planner.
type TemplateMode string

const (
	ModeFixed   TemplateMode = "fixed"
	ModeDynamic TemplateMode = "dynamic"
)

// ParamType declares the typed value class of a template parameter.
type ParamType string

const (
	ParamString  ParamType = "string"
	ParamInteger ParamType = "integer"
	ParamBoolean ParamType = "boolean"
	ParamArray   ParamType = "array"
)

// ParameterSpec defines a typed input parameter for a workflow template.
// Parameter values are substituted strictly as typed data, never executable code.
type ParameterSpec struct {
	Name        string          `json:"name"`
	Type        ParamType       `json:"type"`
	Description string          `json:"description,omitempty"`
	Required    bool            `json:"required,omitempty"`
	Default     json.RawMessage `json:"default,omitempty"`
}

// TemplateDefinition is a versioned, declarative, domain-agnostic workflow template.
type TemplateDefinition struct {
	SchemaVersion        string                     `json:"schema_version"`
	ID                   string                     `json:"id"`
	Version              string                     `json:"version"`
	Name                 string                     `json:"name"`
	Description          string                     `json:"description,omitempty"`
	Mode                 TemplateMode               `json:"mode"`
	Parameters           []ParameterSpec            `json:"parameters,omitempty"`
	RequiredCapabilities []string                   `json:"required_capabilities,omitempty"`
	Tasks                []workflow.TaskSpec        `json:"tasks"`
	Deliverables         []workflow.DeliverableSpec `json:"deliverables,omitempty"`
	SuggestedReliability *reliability.Mode          `json:"suggested_reliability,omitempty"`
	SuggestedBudget      *workflow.Budget           `json:"suggested_budget,omitempty"`
	ContentHash          string                     `json:"content_hash,omitempty"`
}

// ComputeHash returns the canonical SHA-256 hex digest of the template body.
func (d TemplateDefinition) ComputeHash() (string, error) {
	cp := d
	cp.ContentHash = ""
	return workflow.ComputeCanonicalHash(cp)
}

// Validate checks structural validity, rejects unsupported versions, unsafe
// expressions, and privilege-escalation capabilities.
func (d TemplateDefinition) Validate() error {
	if d.SchemaVersion != TemplateSchemaVersion {
		return workflow.FieldError(workflow.ErrCodeUnsupportedVersion, "schema_version", fmt.Sprintf("unsupported template schema version %q", d.SchemaVersion))
	}
	if strings.TrimSpace(d.ID) == "" || strings.TrimSpace(d.Version) == "" || strings.TrimSpace(d.Name) == "" {
		return workflow.NewError(workflow.ErrCodeInvalidContract, "template id, version, and name are required")
	}
	if d.Mode != ModeFixed && d.Mode != ModeDynamic {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "mode", fmt.Sprintf("unknown template mode %q", d.Mode))
	}
	seenParam := make(map[string]bool, len(d.Parameters))
	for _, p := range d.Parameters {
		if strings.TrimSpace(p.Name) == "" || seenParam[p.Name] {
			return workflow.FieldError(workflow.ErrCodeInvalidContract, "parameters", fmt.Sprintf("invalid or duplicate parameter %q", p.Name))
		}
		seenParam[p.Name] = true
		switch p.Type {
		case ParamString, ParamInteger, ParamBoolean, ParamArray:
		default:
			return workflow.FieldError(workflow.ErrCodeInvalidContract, "parameters.type", fmt.Sprintf("unsupported parameter type %q", p.Type))
		}
	}
	if d.Mode == ModeFixed && len(d.Tasks) == 0 {
		return workflow.NewError(workflow.ErrCodeInvalidContract, "fixed template must declare at least one task")
	}
	for _, t := range d.Tasks {
		if t.Capability != nil {
			lower := strings.ToLower(t.Capability.CapabilityID)
			if strings.HasPrefix(lower, "shell.") || strings.HasPrefix(lower, "exec.") || strings.HasPrefix(lower, "bash.") {
				return workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("template task %q references disallowed capability %q", t.ID, t.Capability.CapabilityID))
			}
		}
		if containsUnsafeTemplateExpr(t.Description) || containsUnsafeTemplateExpr(string(t.Arguments)) {
			return workflow.NewError(workflow.ErrCodeInvalidContract, fmt.Sprintf("template task %q contains unsafe executable expression", t.ID))
		}
	}
	return nil
}

func containsUnsafeTemplateExpr(s string) bool {
	lower := strings.ToLower(s)
	for _, bad := range []string{"${{", "eval(", "$(", "`", "exec(", "import os", "require("} {
		if strings.Contains(lower, bad) {
			return true
		}
	}
	return false
}

// ParseDefinition strictly parses a JSON (or safe YAML subset) workflow template.
// Rejects unknown fields, YAML anchors/aliases (alias bombs), and custom tags.
func ParseDefinition(raw []byte) (TemplateDefinition, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return TemplateDefinition{}, workflow.NewError(workflow.ErrCodeInvalidContract, "empty template definition")
	}
	if len(trimmed) > MaxTemplateBytes {
		return TemplateDefinition{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, "template definition exceeds maximum size")
	}

	// Reject YAML alias bombs (&anchor, *alias, << merge) and custom tags (!tag).
	if !bytes.HasPrefix(trimmed, []byte("{")) {
		if err := rejectUnsafeYAML(string(trimmed)); err != nil {
			return TemplateDefinition{}, err
		}
		return TemplateDefinition{}, workflow.NewError(workflow.ErrCodeInvalidContract, "only canonical JSON template definitions are accepted by strict parser")
	}

	var def TemplateDefinition
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&def); err != nil {
		return TemplateDefinition{}, workflow.WrapError(workflow.ErrCodeInvalidContract, "failed to decode template definition", err)
	}
	if err := def.Validate(); err != nil {
		return TemplateDefinition{}, err
	}
	hash, err := def.ComputeHash()
	if err != nil {
		return TemplateDefinition{}, err
	}
	def.ContentHash = hash
	return def, nil
}

func rejectUnsafeYAML(text string) error {
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if strings.Contains(trim, "&") && strings.Contains(trim, "*") {
			return workflow.NewError(workflow.ErrCodeInvalidContract, "YAML anchors/aliases are forbidden (alias bomb protection)")
		}
		if strings.HasPrefix(trim, "<<:") || strings.Contains(trim, " *") || strings.Contains(trim, " &") || strings.Contains(trim, "!") {
			return workflow.NewError(workflow.ErrCodeInvalidContract, "YAML anchors, aliases, merges, and custom tags are forbidden")
		}
	}
	return nil
}

// ExportJSON returns the canonical JSON export of def with its ContentHash populated.
func ExportJSON(def TemplateDefinition) ([]byte, error) {
	if err := def.Validate(); err != nil {
		return nil, err
	}
	hash, err := def.ComputeHash()
	if err != nil {
		return nil, err
	}
	def.ContentHash = hash
	return json.MarshalIndent(def, "", "  ")
}

// CompileToPlan validates typed parameter bindings, attaches them as immutable
// literal inputs (never executable expressions), preserves TemplateProvenance,
// and compiles the fixed template into a validated workflow.PlanRevision.
func CompileToPlan(
	ctx context.Context,
	auth reliability.AuthContext,
	scope workflow.Scope,
	runID string,
	def TemplateDefinition,
	params map[string]any,
	catalog workflow.CapabilityCatalog,
	limits engine.DAGLimits,
	now time.Time,
) (workflow.PlanRevision, *engine.ValidatedDAG, error) {
	if err := def.Validate(); err != nil {
		return workflow.PlanRevision{}, nil, err
	}
	resolvedParams, err := resolveParameters(def.Parameters, params)
	if err != nil {
		return workflow.PlanRevision{}, nil, err
	}

	hash := def.ContentHash
	if hash == "" {
		hash, err = def.ComputeHash()
		if err != nil {
			return workflow.PlanRevision{}, nil, err
		}
	}

	// Copy tasks and attach bound parameters as typed literal inputs on root tasks.
	tasks := make([]workflow.TaskSpec, len(def.Tasks))
	for i, t := range def.Tasks {
		tCopy := t
		tCopy.Inputs = append([]workflow.InputRef(nil), t.Inputs...)
		if len(tCopy.Arguments) > 0 {
			bound, bindErr := bindArgumentParameters(tCopy.Arguments, resolvedParams)
			if bindErr != nil {
				return workflow.PlanRevision{}, nil, bindErr
			}
			tCopy.Arguments = bound
		}
		if len(tCopy.Dependencies) == 0 && len(resolvedParams) > 0 {
			for k, rawVal := range resolvedParams {
				tCopy.Inputs = append(tCopy.Inputs, workflow.InputRef{
					Name:    "param_" + k,
					Kind:    workflow.InputRefLiteral,
					Literal: rawVal,
				})
			}
		}
		tasks[i] = tCopy
	}

	plan := workflow.PlanRevision{
		SchemaVersion: workflow.SchemaVersion,
		ID:            "plan-" + uuid.NewString(),
		RunID:         runID,
		Revision:      1,
		CreatedAt:     now.UTC(),
		Reason:        fmt.Sprintf("instantiated from template %s@%s", def.ID, def.Version),
		Template: &workflow.TemplateProvenance{
			TemplateID:      def.ID,
			TemplateVersion: def.Version,
			TemplateHash:    hash,
		},
		Tasks:        tasks,
		Deliverables: append([]workflow.DeliverableSpec(nil), def.Deliverables...),
	}

	dag, err := engine.ValidatePlan(ctx, auth, scope, plan, catalog, limits)
	if err != nil {
		return workflow.PlanRevision{}, nil, err
	}
	return plan, dag, nil
}

// bindArgumentParameters replaces only whole JSON string values. Parameters
// remain typed JSON data and can never become executable template expressions.
func bindArgumentParameters(raw json.RawMessage, params map[string]json.RawMessage) (json.RawMessage, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, workflow.WrapError(workflow.ErrCodeInvalidArguments, "invalid task arguments", err)
	}
	var bind func(any) (any, error)
	bind = func(v any) (any, error) {
		switch typed := v.(type) {
		case string:
			if strings.HasPrefix(typed, "{{params.") && strings.HasSuffix(typed, "}}") {
				name := strings.TrimSuffix(strings.TrimPrefix(typed, "{{params."), "}}")
				encoded, ok := params[name]
				if !ok {
					return nil, workflow.FieldError(workflow.ErrCodeInvalidArguments, "parameters."+name, "parameter is missing")
				}
				var decoded any
				if err := json.Unmarshal(encoded, &decoded); err != nil {
					return nil, err
				}
				return decoded, nil
			}
		case map[string]any:
			for key, item := range typed {
				bound, err := bind(item)
				if err != nil {
					return nil, err
				}
				typed[key] = bound
			}
		case []any:
			for i, item := range typed {
				bound, err := bind(item)
				if err != nil {
					return nil, err
				}
				typed[i] = bound
			}
		}
		return v, nil
	}
	bound, err := bind(value)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(bound)
	return encoded, err
}

func resolveParameters(specs []ParameterSpec, supplied map[string]any) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(specs))
	for _, s := range specs {
		val, ok := supplied[s.Name]
		if !ok {
			if len(s.Default) > 0 {
				out[s.Name] = s.Default
				continue
			}
			if s.Required {
				return nil, workflow.FieldError(workflow.ErrCodeInvalidArguments, "parameters."+s.Name, fmt.Sprintf("required template parameter %q is missing", s.Name))
			}
			continue
		}
		if err := validateParamValue(s, val); err != nil {
			return nil, err
		}
		b, err := json.Marshal(val)
		if err != nil {
			return nil, workflow.WrapError(workflow.ErrCodeInvalidArguments, "failed to serialize parameter", err)
		}
		out[s.Name] = b
	}
	return out, nil
}

func validateParamValue(spec ParameterSpec, val any) error {
	switch spec.Type {
	case ParamString:
		if _, ok := val.(string); !ok {
			return workflow.FieldError(workflow.ErrCodeInvalidArguments, "parameters."+spec.Name, "expected string")
		}
	case ParamBoolean:
		if _, ok := val.(bool); !ok {
			return workflow.FieldError(workflow.ErrCodeInvalidArguments, "parameters."+spec.Name, "expected boolean")
		}
	case ParamInteger:
		switch val.(type) {
		case int, int64, float64:
		default:
			return workflow.FieldError(workflow.ErrCodeInvalidArguments, "parameters."+spec.Name, "expected integer")
		}
	case ParamArray:
		switch val.(type) {
		case []any, []string:
		default:
			return workflow.FieldError(workflow.ErrCodeInvalidArguments, "parameters."+spec.Name, "expected array")
		}
	}
	return nil
}

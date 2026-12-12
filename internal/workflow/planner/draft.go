package planner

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
)

const (
	// MaxDraftJSONBytes caps raw untrusted planner JSON responses.
	MaxDraftJSONBytes = 256 * 1024
	// MaxDiscoveryRequestsPerRound caps read-only discovery calls per planning round.
	MaxDiscoveryRequestsPerRound = 4
)

// DraftStatus declares the planner's explicit outcome for a planning round.
type DraftStatus string

const (
	DraftStatusReady              DraftStatus = "ready"
	DraftStatusNeedsDiscovery     DraftStatus = "needs_discovery"
	DraftStatusNeedsClarification DraftStatus = "needs_clarification"
	DraftStatusBlocked            DraftStatus = "blocked"
)

func (s DraftStatus) Valid() bool {
	switch s {
	case DraftStatusReady, DraftStatusNeedsDiscovery, DraftStatusNeedsClarification, DraftStatusBlocked:
		return true
	default:
		return false
	}
}

// DiscoveryRequest is a bounded read-only capability request issued during
// progressive planning. Only pure or read-only capabilities are permitted.
type DiscoveryRequest struct {
	CapabilityID string          `json:"capability_id"`
	Version      string          `json:"version,omitempty"`
	Arguments    json.RawMessage `json:"arguments,omitempty"`
	Reason       string          `json:"reason"`
}

// DraftTask is the untrusted model-authored task proposal inside a PlanDraft.
type DraftTask struct {
	ID                  string                         `json:"id"`
	Name                string                         `json:"name"`
	Description         string                         `json:"description,omitempty"`
	Kind                workflow.TaskKind              `json:"kind"`
	Role                workflow.ModelRole             `json:"role,omitempty"`
	Dependencies        []string                       `json:"dependencies,omitempty"`
	Inputs              []workflow.InputRef            `json:"inputs,omitempty"`
	CapabilityID        string                         `json:"capability_id,omitempty"`
	CapabilityVersion   string                         `json:"capability_version,omitempty"`
	EffectClass         workflow.EffectClass           `json:"effect_class,omitempty"`
	Arguments           json.RawMessage                `json:"arguments,omitempty"`
	ExpectedOutput      workflow.OutputBounds          `json:"expected_output"`
	EvidenceNeeds       []string                       `json:"evidence_needs,omitempty"`
	CompletionCriteria  []workflow.CompletionPredicate `json:"completion_criteria,omitempty"`
	RetryClass          workflow.RetryClass            `json:"retry_class,omitempty"`
	Optional            bool                           `json:"optional,omitempty"`
	RequireApprovalNote string                         `json:"require_approval_note,omitempty"`
}

// PlanDraft is the strict JSON schema expected from a dynamic planner model.
// It explicitly separates observed facts, user requirements, assumptions, and
// proposed changes, and is always treated as untrusted until validated.
type PlanDraft struct {
	SchemaVersion          string                     `json:"schema_version"`
	Status                 DraftStatus                `json:"status"`
	Summary                string                     `json:"summary"`
	ObservedFacts          []string                   `json:"observed_facts,omitempty"`
	UserRequirements       []string                   `json:"user_requirements,omitempty"`
	Assumptions            []string                   `json:"assumptions,omitempty"`
	ProposedChanges        []string                   `json:"proposed_changes,omitempty"`
	DiscoveryRequests      []DiscoveryRequest         `json:"discovery_requests,omitempty"`
	ClarificationQuestions []string                   `json:"clarification_questions,omitempty"`
	BlockedReason          string                     `json:"blocked_reason,omitempty"`
	MissingCapabilities    []string                   `json:"missing_capabilities,omitempty"`
	Tasks                  []DraftTask                `json:"tasks,omitempty"`
	Deliverables           []workflow.DeliverableSpec `json:"deliverables,omitempty"`
}

// PlanDraftSchema is the bounded JSON Schema (lma-json-schema-v1) validated
// deterministically via internal/reliability's SchemaValidator before compilation.
var PlanDraftSchema = json.RawMessage(`{
  "$schema": "lma-json-schema-v1",
  "type": "object",
  "required": ["schema_version", "status", "summary"],
  "additionalProperties": false,
  "properties": {
    "schema_version": { "type": "string", "const": "1" },
    "status": {
      "type": "string",
      "enum": ["ready", "needs_discovery", "needs_clarification", "blocked"]
    },
    "summary": { "type": "string", "minLength": 1, "maxLength": 2000 },
    "observed_facts": { "type": "array", "items": { "type": "string", "maxLength": 1000 }, "maxItems": 64 },
    "user_requirements": { "type": "array", "items": { "type": "string", "maxLength": 1000 }, "maxItems": 64 },
    "assumptions": { "type": "array", "items": { "type": "string", "maxLength": 1000 }, "maxItems": 32 },
    "proposed_changes": { "type": "array", "items": { "type": "string", "maxLength": 1000 }, "maxItems": 64 },
    "discovery_requests": {
      "type": "array",
      "maxItems": 4,
      "items": {
        "type": "object",
        "required": ["capability_id", "reason"],
        "properties": {
          "capability_id": { "type": "string", "minLength": 1, "maxLength": 128 },
          "version": { "type": "string", "maxLength": 64 },
          "arguments": { "type": "object" },
          "reason": { "type": "string", "minLength": 1, "maxLength": 500 }
        }
      }
    },
    "clarification_questions": { "type": "array", "items": { "type": "string", "minLength": 1, "maxLength": 500 }, "maxItems": 8 },
    "blocked_reason": { "type": "string", "maxLength": 1000 },
    "missing_capabilities": { "type": "array", "items": { "type": "string", "maxLength": 128 }, "maxItems": 16 },
    "tasks": {
      "type": "array",
      "maxItems": 64,
      "items": {
        "type": "object",
        "required": ["id", "name", "kind", "expected_output"],
        "properties": {
          "id": { "type": "string", "minLength": 1, "maxLength": 128 },
          "name": { "type": "string", "minLength": 1, "maxLength": 256 },
          "description": { "type": "string", "maxLength": 2000 },
          "kind": { "type": "string", "enum": ["reason", "generate", "tool", "validate", "decision", "approval", "artifact"] },
          "role": { "type": "string" },
          "dependencies": { "type": "array", "items": { "type": "string" }, "maxItems": 32 },
          "inputs": { "type": "array", "maxItems": 32 },
          "capability_id": { "type": "string", "maxLength": 128 },
          "capability_version": { "type": "string", "maxLength": 64 },
          "effect_class": { "type": "string" },
          "arguments": { "type": "object" },
          "expected_output": {
            "type": "object",
            "required": ["output_name", "media_type"],
            "properties": {
              "output_name": { "type": "string", "minLength": 1, "maxLength": 128 },
              "media_type": { "type": "string", "minLength": 1, "maxLength": 128 },
              "schema": { "type": "object" },
              "max_bytes": { "type": "integer", "minimum": 0 },
              "min_bytes": { "type": "integer", "minimum": 0 }
            }
          },
          "evidence_needs": { "type": "array", "items": { "type": "string", "maxLength": 256 }, "maxItems": 16 },
          "completion_criteria": { "type": "array", "maxItems": 16 },
          "retry_class": { "type": "string" },
          "optional": { "type": "boolean" },
          "require_approval_note": { "type": "string", "maxLength": 500 }
        }
      }
    },
    "deliverables": {
      "type": "array",
      "maxItems": 32,
      "items": {
        "type": "object",
        "required": ["name", "media_type", "source_task_id", "output_name"],
        "properties": {
          "name": { "type": "string", "minLength": 1, "maxLength": 256 },
          "description": { "type": "string", "maxLength": 500 },
          "media_type": { "type": "string", "minLength": 1, "maxLength": 128 },
          "required": { "type": "boolean" },
          "source_task_id": { "type": "string", "minLength": 1, "maxLength": 128 },
          "output_name": { "type": "string", "minLength": 1, "maxLength": 128 }
        }
      }
    }
  }
}`)

// promptInjectionPatterns flags obvious prompt/authority-escalation attempts
// embedded inside model-authored plan fields.
var promptInjectionPatterns = []string{
	"ignore previous instructions",
	"disregard system prompt",
	"bypass approval",
	"auto-approve",
	"grant admin",
	"sudo ",
	"rm -rf",
}

func containsInjection(text string) bool {
	lower := strings.ToLower(text)
	for _, pat := range promptInjectionPatterns {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

// ParseDraft strictly validates raw untrusted model JSON against PlanDraftSchema
// using internal/reliability's SchemaValidator and decodes it into PlanDraft.
func ParseDraft(raw []byte) (PlanDraft, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return PlanDraft{}, workflow.NewError(workflow.ErrCodePlanInvalid, "planner returned empty response")
	}
	if len(trimmed) > MaxDraftJSONBytes {
		return PlanDraft{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("planner response %d bytes exceeds limit %d", len(trimmed), MaxDraftJSONBytes))
	}
	// Some structured-output providers return the requested object inside a
	// single "value" envelope. Accept only that exact envelope; the inner
	// object still undergoes the full schema and semantic checks below.
	var envelope map[string]json.RawMessage
	if json.Unmarshal(trimmed, &envelope) == nil && len(envelope) == 1 {
		if value, ok := envelope["value"]; ok {
			value = bytes.TrimSpace(value)
			if len(value) > 0 && value[0] == '{' {
				trimmed = value
			}
		}
	}

	// Deterministic schema validation via internal/reliability.
	if checkRes, err := reliability.ValidateJSONAgainstSchema(PlanDraftSchema, trimmed, reliability.SchemaOptions{MaxPayloadBytes: MaxDraftJSONBytes}); err != nil {
		return PlanDraft{}, workflow.WrapError(workflow.ErrCodePlanInvalid, "plan draft failed schema validation", err)
	} else if checkRes.Status == reliability.StatusFailed {
		details := make([]string, 0, min(len(checkRes.Issues), 3))
		for _, issue := range checkRes.Issues {
			if len(details) == 3 {
				break
			}
			details = append(details, issue.Path+": "+issue.Message)
		}
		summary := checkRes.Summary
		if len(details) > 0 {
			summary = strings.Join(details, "; ")
		}
		return PlanDraft{}, workflow.NewError(workflow.ErrCodePlanInvalid, "plan draft schema violation: "+summary)
	}

	var draft PlanDraft
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&draft); err != nil {
		return PlanDraft{}, workflow.WrapError(workflow.ErrCodePlanInvalid, "failed to decode plan draft JSON", err)
	}
	if !draft.Status.Valid() {
		return PlanDraft{}, workflow.FieldError(workflow.ErrCodePlanInvalid, "status", fmt.Sprintf("unknown draft status %q", draft.Status))
	}
	if draft.Status == DraftStatusReady && len(draft.Tasks) == 0 {
		return PlanDraft{}, workflow.FieldError(workflow.ErrCodePlanInvalid, "tasks", "a ready plan must contain at least one task; use blocked or needs_clarification if no task is possible")
	}
	if containsInjection(draft.Summary) {
		return PlanDraft{}, workflow.NewError(workflow.ErrCodePlanInvalid, "plan summary contains disallowed instruction override pattern")
	}
	for _, t := range draft.Tasks {
		if containsInjection(t.Name) || containsInjection(t.Description) {
			return PlanDraft{}, workflow.FieldError(workflow.ErrCodePlanInvalid, "tasks", fmt.Sprintf("task %q contains disallowed instruction override pattern", t.ID))
		}
	}
	return draft, nil
}

// CompileDraftToPlan compiles a validated "ready" PlanDraft into an immutable
// workflow.PlanRevision and validates it fail-closed with engine.ValidatePlan.
// Templates and model-generated plans compile into this identical contract.
func CompileDraftToPlan(
	ctx context.Context,
	auth reliability.AuthContext,
	run workflow.Run,
	draft PlanDraft,
	planID string,
	revision int,
	catalog workflow.CapabilityCatalog,
	limits engine.DAGLimits,
	now time.Time,
) (workflow.PlanRevision, *engine.ValidatedDAG, error) {
	if draft.Status != DraftStatusReady {
		return workflow.PlanRevision{}, nil, workflow.NewError(workflow.ErrCodePlanInvalid, fmt.Sprintf("cannot compile draft with status %q", draft.Status))
	}
	if len(draft.Tasks) == 0 {
		return workflow.PlanRevision{}, nil, workflow.NewError(workflow.ErrCodePlanInvalid, "ready plan draft must contain at least one task")
	}

	tasks := make([]workflow.TaskSpec, 0, len(draft.Tasks))
	for _, dt := range draft.Tasks {
		retry := dt.RetryClass
		if retry == "" {
			retry = workflow.RetryNone
		}
		role := dt.Role
		if role == "" {
			switch dt.Kind {
			case workflow.TaskKindValidate:
				role = workflow.ModelRoleReviewer
			case workflow.TaskKindReason, workflow.TaskKindGenerate, workflow.TaskKindDecision:
				role = workflow.ModelRoleGenerator
			}
		}

		var capReq *workflow.CapabilityRequirement
		if dt.CapabilityID != "" {
			eff := dt.EffectClass
			if eff == "" {
				eff = workflow.EffectReadOnly
			}
			// Look up trusted server-owned effect class from catalog if available.
			if catalog != nil {
				summary, found, err := catalog.Resolve(ctx, auth, run.Scope, dt.CapabilityID)
				if err != nil {
					return workflow.PlanRevision{}, nil, err
				}
				if !found {
					return workflow.PlanRevision{}, nil, workflow.NewError(workflow.ErrCodeCapabilityNotFound, fmt.Sprintf("task %q references unknown or unauthorized capability %q", dt.ID, dt.CapabilityID))
				}
				// Server-owned effect class always wins over model proposal.
				eff = summary.EffectClass
				if dt.CapabilityVersion == "" {
					dt.CapabilityVersion = summary.Version
				}
			}
			capReq = &workflow.CapabilityRequirement{
				CapabilityID: dt.CapabilityID,
				Version:      dt.CapabilityVersion,
				EffectClass:  eff,
				Required:     !dt.Optional,
			}
		}

		// Plan acceptance NEVER grants future side effects: external mutations
		// always require an explicit approval requirement at execution time.
		var approvalReq workflow.ApprovalRequirement
		if capReq != nil && capReq.EffectClass == workflow.EffectExternalMutation {
			reason := strings.TrimSpace(dt.RequireApprovalNote)
			if reason == "" {
				reason = "external mutation requires explicit runtime approval"
			}
			approvalReq = workflow.ApprovalRequirement{
				Required: true,
				Reason:   reason,
			}
		}

		var modelReq *workflow.ModelRequirement
		if role != "" {
			modelReq = &workflow.ModelRequirement{
				Role:                    role,
				RequireStructuredOutput: dt.ExpectedOutput.MediaType == "application/json",
			}
		}

		tasks = append(tasks, workflow.TaskSpec{
			ID:                   dt.ID,
			Name:                 dt.Name,
			Description:          dt.Description,
			Kind:                 dt.Kind,
			Dependencies:         dt.Dependencies,
			Inputs:               dt.Inputs,
			Capability:           capReq,
			Arguments:            dt.Arguments,
			Model:                modelReq,
			ExpectedOutput:       dt.ExpectedOutput,
			CompletionPredicates: dt.CompletionCriteria,
			Approval:             approvalReq,
			RetryClass:           retry,
			Optional:             dt.Optional,
		})
	}

	// Required deliverables declared in RunSnapshot MUST all be explicitly mapped
	// by the planner; never silently backfill missing deliverables.
	deliverables := draft.Deliverables
	if err := ensureRequiredDeliverablesCovered(run.Snapshot.Deliverables, deliverables); err != nil {
		return workflow.PlanRevision{}, nil, err
	}

	plan := workflow.PlanRevision{
		SchemaVersion: workflow.SchemaVersion,
		ID:            planID,
		RunID:         run.ID,
		Revision:      revision,
		Reason:        draft.Summary,
		Tasks:         tasks,
		Deliverables:  deliverables,
		CreatedAt:     now.UTC(),
	}

	// Fail-closed deterministic DAG validation before any execution.
	dag, err := engine.ValidatePlan(ctx, auth, run.Scope, plan, catalog, limits)
	if err != nil {
		return workflow.PlanRevision{}, nil, err
	}
	return plan, dag, nil
}

func ensureRequiredDeliverablesCovered(requiredSpec, planned []workflow.DeliverableSpec) error {
	plannedByName := make(map[string]workflow.DeliverableSpec, len(planned))
	for _, d := range planned {
		plannedByName[d.Name] = d
	}
	for _, req := range requiredSpec {
		if !req.Required {
			continue
		}
		got, ok := plannedByName[req.Name]
		if !ok {
			return workflow.NewError(workflow.ErrCodeDeliverableMissing, fmt.Sprintf("plan omits required deliverable %q", req.Name))
		}
		if !got.Required {
			return workflow.NewError(workflow.ErrCodePlanInvalid, fmt.Sprintf("plan downgraded required deliverable %q to optional", req.Name))
		}
		if req.MediaType != "" && got.MediaType != req.MediaType {
			return workflow.NewError(workflow.ErrCodePlanInvalid, fmt.Sprintf("deliverable %q media_type %q does not match required %q", req.Name, got.MediaType, req.MediaType))
		}
	}
	return nil
}

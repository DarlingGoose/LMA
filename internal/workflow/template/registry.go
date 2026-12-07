package template

import (
	"context"
	"fmt"
	"sync"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// StoredTemplate binds a TemplateDefinition to an owner project (or "" for
// server-authored built-ins). Sharing copies definition metadata ONLY, never
// evidence, credentials, private artifacts, or previous run results.
type StoredTemplate struct {
	ProjectID  string             `json:"project_id,omitempty"` // "" = built-in catalog
	Definition TemplateDefinition `json:"definition"`
}

// AvailabilityReport reports which required capabilities are currently
// authorized for the invoking principal.
type AvailabilityReport struct {
	Available   []string `json:"available,omitempty"`
	Unavailable []string `json:"unavailable,omitempty"`
	Ready       bool     `json:"ready"`
}

// Registry manages built-in and project-scoped immutable workflow templates.
type Registry struct {
	mu    sync.RWMutex
	items map[string]StoredTemplate // key: projectID|id|version
}

// NewRegistry creates a Registry pre-populated with built-in generic templates.
func NewRegistry() *Registry {
	r := &Registry{
		items: make(map[string]StoredTemplate),
	}
	_ = r.Publish("", BuiltinGenericReportTemplate())
	return r
}

func keyFor(projectID, id, version string) string {
	return projectID + "|" + id + "|" + version
}

// Publish stores an immutable published template version. Overwriting an
// existing (projectID, id, version) fails closed so pinned runs remain stable.
func (r *Registry) Publish(projectID string, def TemplateDefinition) error {
	if err := def.Validate(); err != nil {
		return err
	}
	hash, err := def.ComputeHash()
	if err != nil {
		return err
	}
	def.ContentHash = hash

	k := keyFor(projectID, def.ID, def.Version)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.items[k]; exists {
		return workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("template %s@%s is immutable and already published", def.ID, def.Version))
	}
	r.items[k] = StoredTemplate{ProjectID: projectID, Definition: def}
	return nil
}

// Get retrieves a template strictly scoped to projectID (or built-in catalog).
func (r *Registry) Get(projectID, id, version string) (TemplateDefinition, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if st, ok := r.items[keyFor(projectID, id, version)]; ok {
		return st.Definition, nil
	}
	if st, ok := r.items[keyFor("", id, version)]; ok {
		return st.Definition, nil
	}
	return TemplateDefinition{}, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("template %s@%s not found in project scope", id, version))
}

// ShareCopy copies ONLY the template definition into targetProjectID.
// Publisher grants, credentials, evidence, and run history are NEVER copied.
func (r *Registry) ShareCopy(sourceProjectID, targetProjectID, id, version string) error {
	if targetProjectID == "" {
		return workflow.NewError(workflow.ErrCodeForbidden, "cannot share user template into global built-in catalog")
	}
	def, err := r.Get(sourceProjectID, id, version)
	if err != nil {
		return err
	}
	return r.Publish(targetProjectID, def)
}

// InspectAvailability checks which capabilities required by def are currently
// authorized for the invoking principal under scope.
func InspectAvailability(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, def TemplateDefinition, catalog workflow.CapabilityCatalog) (AvailabilityReport, error) {
	rep := AvailabilityReport{Ready: true}
	if catalog == nil {
		return rep, nil
	}
	for _, capID := range def.RequiredCapabilities {
		_, found, err := catalog.Resolve(ctx, auth, scope, capID)
		if err != nil {
			return AvailabilityReport{}, err
		}
		if found {
			rep.Available = append(rep.Available, capID)
		} else {
			rep.Unavailable = append(rep.Unavailable, capID)
			rep.Ready = false
		}
	}
	return rep, nil
}

// BuiltinGenericReportTemplate is a domain-agnostic fixed template using pure
// generation + deterministic Markdown artifact rendering.
func BuiltinGenericReportTemplate() TemplateDefinition {
	fast := reliability.ModeFast
	return TemplateDefinition{
		SchemaVersion: TemplateSchemaVersion,
		ID:            "builtin.generic.report",
		Version:       "1.0.0",
		Name:          "Generic Structured Report",
		Description:   "Generates a structured summary and renders a deterministic Markdown deliverable.",
		Mode:          ModeFixed,
		Parameters: []ParameterSpec{
			{Name: "topic", Type: ParamString, Required: true, Description: "Report topic"},
		},
		RequiredCapabilities: []string{"artifact.write_markdown"},
		SuggestedReliability: &fast,
		Tasks: []workflow.TaskSpec{
			{
				ID:         "draft",
				Name:       "Draft structured findings",
				Kind:       workflow.TaskKindGenerate,
				RetryClass: workflow.RetryTransient,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "findings",
					MediaType:  "text/markdown",
				},
			},
			{
				ID:           "render",
				Name:         "Render Markdown artifact",
				Kind:         workflow.TaskKindArtifact,
				Dependencies: []string{"draft"},
				Capability:   &workflow.CapabilityRequirement{CapabilityID: "artifact.write_markdown", Version: "1", EffectClass: workflow.EffectPure, Required: true},
				Inputs:       []workflow.InputRef{{Name: "findings", Kind: workflow.InputRefUpstreamOutput, TaskID: "draft", OutputName: "findings"}},
				RetryClass:   workflow.RetryIdempotent,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "report_md",
					MediaType:  "text/markdown",
				},
			},
		},
		Deliverables: []workflow.DeliverableSpec{
			{Name: "report.md", Required: true, MediaType: "text/markdown", SourceTaskID: "render", OutputName: "report_md"},
		},
	}
}

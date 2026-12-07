package api

import (
	"net/http"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/DarlingGoose/lma/internal/workflow/template"
	"github.com/gorilla/mux"
)

// TemplateValidationResponse returns actionable, path-specific validation
// errors from the server without persisting or executing any side effects.
type TemplateValidationResponse struct {
	Valid       bool                        `json:"valid"`
	ContentHash string                      `json:"content_hash,omitempty"`
	Errors      []string                    `json:"errors,omitempty"`
	ErrorCode   workflow.ErrorCode          `json:"error_code,omitempty"`
	Availability *template.AvailabilityReport `json:"availability,omitempty"`
}

// HandleValidateTemplate serves POST /v1/projects/{projectId}/templates/validate.
// Performs strict schema, safety, DAG, and capability checks with zero side effects.
func (s *Service) HandleValidateTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	projectID := mux.Vars(r)["projectId"]
	principal, ok := s.authenticate(w, r, projectID, "templates:validate")
	if !ok {
		return
	}

	var def template.TemplateDefinition
	if err := decodeStrictJSON(r, &def); err != nil {
		writeJSON(w, http.StatusOK, TemplateValidationResponse{
			Valid:     false,
			ErrorCode: workflow.CodeOf(err),
			Errors:    []string{err.Error()},
		})
		return
	}

	if err := def.Validate(); err != nil {
		writeJSON(w, http.StatusOK, TemplateValidationResponse{
			Valid:     false,
			ErrorCode: workflow.CodeOf(err),
			Errors:    []string{err.Error()},
		})
		return
	}

	scope := workflow.Scope{
		WorkspaceID:        principal.WorkspaceID,
		ProjectID:          projectID,
		PrincipalID:        principal.PrincipalID,
		PrincipalKind:      principal.PrincipalKind,
		AppID:              principal.AppID,
		StorageMode:        workflow.StorageModeHosted,
		StorageConnectorID: principal.ConnectorID,
	}
	if principal.StorageMode != "" {
		scope.StorageMode = principal.StorageMode
	}

	// Validate DAG structure (cycles, dangling refs, deliverable reachability)
	// with zero side effects by compiling a preview PlanRevision.
	dummyParams := make(map[string]any, len(def.Parameters))
	for _, p := range def.Parameters {
		switch p.Type {
		case template.ParamString:
			dummyParams[p.Name] = "preview"
		case template.ParamInteger:
			dummyParams[p.Name] = 1
		case template.ParamBoolean:
			dummyParams[p.Name] = true
		case template.ParamArray:
			dummyParams[p.Name] = []string{"preview"}
		}
	}
	if _, _, err := template.CompileToPlan(r.Context(), principal.AuthContext, scope, "preview-run", def, dummyParams, nil, engine.DefaultDAGLimits(), s.cfg.Clock.Now()); err != nil {
		writeJSON(w, http.StatusOK, TemplateValidationResponse{
			Valid:     false,
			ErrorCode: workflow.CodeOf(err),
			Errors:    []string{err.Error()},
		})
		return
	}

	hash, _ := def.ComputeHash()
	writeJSON(w, http.StatusOK, TemplateValidationResponse{
		Valid:       true,
		ContentHash: hash,
	})
}

package api

import (
	"context"
	"strings"
	"unicode"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
	"github.com/DarlingGoose/lma/internal/workflow/domains/review"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/DarlingGoose/lma/internal/workflow/template"
)

func (s *Service) planSelectedWorkflow(ctx context.Context, auth reliability.AuthContext, run workflow.Run, selection WorkflowSelection) (workflow.PlanRevision, error) {
	var def template.TemplateDefinition
	var params map[string]any
	repoID := strings.TrimSpace(selection.RepoID)
	if repoID == "" || len(repoID) > 256 || strings.ContainsAny(repoID, "\r\n\x00") {
		return workflow.PlanRevision{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "workflow.repo_id", "a bounded repository ID is required")
	}
	if s.cfg.Capabilities == nil {
		return workflow.PlanRevision{}, workflow.NewError(workflow.ErrCodeCapabilityNotFound, "specialized workflow capabilities are unavailable")
	}
	switch selection.Mode {
	case "coding":
		if !s.cfg.CodingEnabled {
			return workflow.PlanRevision{}, workflow.NewError(workflow.ErrCodeCapabilityNotFound, "coding workflow is unavailable")
		}
		if selection.Autonomy != coding.AutonomySuggest {
			return workflow.PlanRevision{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "workflow.autonomy", "only suggest mode is available through this workflow")
		}
		if selection.PRNumber != 0 {
			return workflow.PlanRevision{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "workflow.pr_number", "PR number is only valid for review")
		}
		def = coding.SuggestPatchTemplate(repoID, safeSearchQuery(run.Snapshot.Objective))
	case "review":
		if !s.cfg.ReviewEnabled {
			return workflow.PlanRevision{}, workflow.NewError(workflow.ErrCodeCapabilityNotFound, "PR review workflow is unavailable")
		}
		if selection.Autonomy != "" && selection.Autonomy != coding.AutonomyReadOnly {
			return workflow.PlanRevision{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "workflow.autonomy", "PR review must be read-only")
		}
		if selection.PRNumber <= 0 || selection.PRNumber > 1000000000 {
			return workflow.PlanRevision{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "workflow.pr_number", "a valid PR number is required")
		}
		def = review.CodeReviewTemplate()
		params = map[string]any{"repo_id": repoID, "pr_number": selection.PRNumber}
	default:
		return workflow.PlanRevision{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "workflow.mode", "unknown workflow mode")
	}
	plan, _, err := template.CompileToPlan(ctx, auth, run.Scope, run.ID, def, params, s.cfg.Capabilities, engine.DefaultDAGLimits(), s.cfg.Clock.Now())
	return plan, err
}

func safeSearchQuery(objective string) string {
	var b strings.Builder
	for _, r := range objective {
		if b.Len() >= 120 {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == ' ' {
			b.WriteRune(r)
		}
	}
	stop := map[string]bool{"fix": true, "add": true, "implement": true, "create": true, "update": true, "change": true, "make": true, "the": true, "and": true, "for": true, "with": true, "bug": true}
	for _, word := range strings.Fields(b.String()) {
		if len(word) >= 3 && !stop[strings.ToLower(word)] {
			return word
		}
	}
	return "code"
}

package apiserver

import (
	"context"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/security"
)

type workApprovalGate struct{ approvals *security.ApprovalStore }

func (g workApprovalGate) CheckOrRequest(ctx context.Context, run workflow.Run, plan workflow.PlanRevision, task workflow.TaskSpec) (string, string, error) {
	capID, capVersion := "workflow.approval", "1"
	if task.Capability != nil {
		capID, capVersion = task.Capability.CapabilityID, task.Capability.Version
	}
	argsHash, err := security.ComputeArgsHash(task.Arguments)
	if err != nil {
		return "", "", err
	}
	binding := security.ApprovalBinding{PrincipalID: run.Scope.PrincipalID, ProjectID: run.Scope.ProjectID, RunID: run.ID, TaskID: task.ID, CapabilityID: capID, CapabilityVersion: capVersion, NormalizedArgsHash: argsHash, Target: security.ApprovalTarget(capID, run.Scope), PolicyRevision: plan.Revision}
	rec, exists, err := g.approvals.FindForTask(ctx, run.Scope.ProjectID, run.ID, task.ID)
	if err != nil {
		return "", "", err
	}
	if !exists {
		reason := task.Approval.Reason
		if reason == "" {
			reason = "Approve workflow task before execution"
		}
		rec, err = g.approvals.Request(binding, reason, 15*time.Minute)
		if err != nil {
			return "", "", err
		}
	}
	if rec.Binding != binding {
		return "", "", workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval binding changed since request")
	}
	if !time.Now().UTC().Before(rec.ExpiresAt) {
		return "expired", rec.ID, nil
	}
	return string(rec.State), rec.ID, nil
}

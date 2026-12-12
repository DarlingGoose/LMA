package security

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// GrantAuthorizer re-verifies current principal, project membership, app token
// scope, and connector/tool grants at discovery, dispatch, resume, and publication.
// Plan acceptance or run IDs are NEVER treated as grants.
type GrantAuthorizer interface {
	Authorize(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, action string, capabilityID string) error
}

// AuditEntry is a redacted security audit log entry.
type AuditEntry struct {
	Timestamp    time.Time `json:"timestamp"`
	PrincipalID  string    `json:"principal_id"`
	ProjectID    string    `json:"project_id"`
	RunID        string    `json:"run_id,omitempty"`
	TaskID       string    `json:"task_id,omitempty"`
	Action       string    `json:"action"`
	CapabilityID string    `json:"capability_id,omitempty"`
	Allowed      bool      `json:"allowed"`
	Reason       string    `json:"reason,omitempty"`
}

// blockedCapabilities lists blanket/unrestricted capability prefixes that are
// never permitted even if proposed by a compromised planner or model.
var blockedCapabilities = []string{
	"shell.",
	"exec.",
	"bash.",
	"fs.unrestricted",
	"http.arbitrary",
}

// ssrfIndicators flags cloud metadata and loopback SSRF targets inside arguments.
var ssrfIndicators = []string{
	"169.254.169.254",
	"metadata.google.internal",
	"127.0.0.1",
	"localhost",
	"[::1]",
	"file://",
}

// ExecutionGuard enforces authorization, single-use approvals, SSRF/path guards,
// and redacted audit logging at every workflow execution boundary.
type ExecutionGuard struct {
	mu        sync.Mutex
	grants    GrantAuthorizer
	approvals *ApprovalStore
	budgets   *DurableBudgetLedger
	mutations *MutationLedger
	clock     workflow.Clock
	auditLog  []AuditEntry
}

// NewExecutionGuard constructs an ExecutionGuard.
func NewExecutionGuard(grants GrantAuthorizer, approvals *ApprovalStore, budgets *DurableBudgetLedger, mutations *MutationLedger, clock workflow.Clock) *ExecutionGuard {
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &ExecutionGuard{
		grants:    grants,
		approvals: approvals,
		budgets:   budgets,
		mutations: mutations,
		clock:     clock,
	}
}

// AuthorizeDispatch enforces all mandatory execution security checks before a
// capability or task runs:
//  1. Blocks blanket shell / unrestricted FS / arbitrary HTTP capabilities.
//  2. Rejects SSRF metadata/loopback targets and path traversal in arguments.
//  3. Rejects cross-project InputRefs.
//  4. Re-verifies current GrantAuthorizer (enforcing revocations & app scope).
//  5. For EffectExternalMutation, atomically consumes a single-use bound approval
//     and registers a MutationLedger operation (blocking replay of unknown_effect).
func (g *ExecutionGuard) AuthorizeDispatch(
	ctx context.Context,
	auth reliability.AuthContext,
	scope workflow.Scope,
	runID string,
	task workflow.TaskSpec,
	attemptID string,
	policyRevision int,
	approvalID string,
) (*MutationRecord, error) {
	capID := ""
	capVer := ""
	eff := workflow.EffectPure
	if task.Capability != nil {
		capID = task.Capability.CapabilityID
		capVer = task.Capability.Version
		eff = task.Capability.EffectClass
	}

	// 1. Reject blanket forbidden capabilities even if proposed by model.
	lowerCap := strings.ToLower(strings.TrimSpace(capID))
	for _, prefix := range blockedCapabilities {
		if strings.HasPrefix(lowerCap, prefix) {
			err := workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("capability %q is unconditionally blocked by security policy", capID))
			g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, err.Error())
			return nil, err
		}
	}

	// 2. Reject cross-project InputRefs.
	for _, in := range task.Inputs {
		if err := in.Validate(scope.ProjectID); err != nil {
			g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, err.Error())
			return nil, err
		}
	}

	// 3. Reject SSRF metadata/loopback URLs and path traversal in raw arguments.
	if err := inspectArgumentsSafety(task.Arguments); err != nil {
		g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, err.Error())
		return nil, err
	}

	// 4. Re-verify current server-side grants (revocations & app scope mismatch).
	if g.grants != nil {
		if err := g.grants.Authorize(ctx, auth, scope, "dispatch", capID); err != nil {
			werr := workflow.WrapError(workflow.ErrCodeForbidden, "grant authorization denied at dispatch", err)
			g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, werr.Error())
			return nil, werr
		}
	}

	// 5. External mutations require a valid, single-use, bound approval AND mutation tracking.
	if eff == workflow.EffectExternalMutation {
		if g.approvals == nil {
			err := workflow.NewError(workflow.ErrCodeApprovalRequired, "external mutation requires configured approval store")
			g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, err.Error())
			return nil, err
		}
		if strings.TrimSpace(approvalID) == "" {
			err := workflow.NewError(workflow.ErrCodeApprovalRequired, "external mutation requires explicit single-use approval_id")
			g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, err.Error())
			return nil, err
		}
		argsHash, err := ComputeArgsHash(task.Arguments)
		if err != nil {
			g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, err.Error())
			return nil, err
		}
		binding := ApprovalBinding{
			PrincipalID:        scope.PrincipalID,
			ProjectID:          scope.ProjectID,
			RunID:              runID,
			TaskID:             task.ID,
			AttemptID:          attemptID,
			CapabilityID:       capID,
			CapabilityVersion:  capVer,
			NormalizedArgsHash: argsHash,
			Target:             ApprovalTarget(capID, scope),
			PolicyRevision:     policyRevision,
		}
		if g.approvals.db != nil {
			// The durable gate is bound before a worker leases an attempt. The
			// task, plan revision and arguments remain fixed across that lease.
			binding.AttemptID = ""
			if g.mutations == nil {
				return nil, workflow.NewError(workflow.ErrCodeInternal, "mutation ledger is required for external effect")
			}
			rec, err := g.approvals.ConsumeAndBeginMutation(ctx, approvalID, binding, g.mutations, attemptID)
			if err != nil {
				g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, err.Error())
				return nil, err
			}
			g.recordAudit(scope, runID, task.ID, "dispatch_mutation", capID, true, "op="+rec.OpID)
			return &rec, nil
		}
		if _, err := g.approvals.Consume(ctx, approvalID, binding); err != nil {
			g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, err.Error())
			return nil, err
		}
		if g.mutations != nil {
			rec, merr := g.mutations.BeginDispatch(runID, task.ID, attemptID, capID, approvalID, argsHash)
			if merr != nil {
				g.recordAudit(scope, runID, task.ID, "dispatch", capID, false, merr.Error())
				return nil, merr
			}
			g.recordAudit(scope, runID, task.ID, "dispatch_mutation", capID, true, "op="+rec.OpID)
			return &rec, nil
		}
	}

	g.recordAudit(scope, runID, task.ID, "dispatch", capID, true, "authorized")
	return nil, nil
}

// AuditLog returns a copy of redacted audit entries.
func (g *ExecutionGuard) AuditLog() []AuditEntry {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]AuditEntry, len(g.auditLog))
	copy(out, g.auditLog)
	return out
}

func (g *ExecutionGuard) recordAudit(scope workflow.Scope, runID, taskID, action, capID string, allowed bool, reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.auditLog = append(g.auditLog, AuditEntry{
		Timestamp:    g.clock.Now().UTC(),
		PrincipalID:  scope.PrincipalID,
		ProjectID:    scope.ProjectID,
		RunID:        runID,
		TaskID:       taskID,
		Action:       action,
		CapabilityID: capID,
		Allowed:      allowed,
		Reason:       mcp.RedactSecrets(reason, nil),
	})
}

func inspectArgumentsSafety(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	lower := strings.ToLower(string(raw))
	for _, ind := range ssrfIndicators {
		if strings.Contains(lower, ind) {
			return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("arguments contain disallowed SSRF/local target %q", ind))
		}
	}
	if strings.Contains(lower, "../") || strings.Contains(lower, "..\\") {
		return workflow.NewError(workflow.ErrCodeMalformedRef, "arguments contain disallowed path traversal")
	}
	return nil
}

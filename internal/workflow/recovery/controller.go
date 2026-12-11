package recovery

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	"github.com/DarlingGoose/lma/internal/workflow/wreliability"
	"github.com/google/uuid"
)

const (
	// CancellationLimitationNotice truthfully documents that cancellation stops
	// new work and propagates context, without claiming to undo executed effects.
	CancellationLimitationNotice = "Cancellation stops new tasks and propagates context; it does not undo remote side effects already executed."
)

// StorageHealthChecker verifies whether a run's selected storage (especially a
// local connector) is online and matches the expected storage identity.
type StorageHealthChecker interface {
	VerifyStorageOnline(ctx context.Context, scope workflow.Scope) error
}

// CancelResult reports the idempotent outcome of CancelRun.
type CancelResult struct {
	Run    workflow.Run `json:"run"`
	Notice string       `json:"notice"`
}

// ReconcileReport summarizes bounded startup/periodic recovery actions.
type ReconcileReport struct {
	RequeuedTasks      []string `json:"requeued_tasks,omitempty"`
	UnknownEffectTasks []string `json:"unknown_effect_tasks,omitempty"`
	CleanedOrphans     int      `json:"cleaned_orphans"`
	ExpiredApprovals   int      `json:"expired_approvals"`
}

// ControllerConfig wires LifecycleController.
type ControllerConfig struct {
	Store       workflow.RunStore
	Checkpoints *CheckpointStore
	Grants      security.GrantAuthorizer
	Approvals   *security.ApprovalStore
	Budgets     *security.DurableBudgetLedger
	Storage     StorageHealthChecker
	Clock       workflow.Clock
}

// LifecycleController coordinates checkpointing, pause, idempotent cancel,
// reauthorized resume, startup lease/orphan reconciliation, and local-offline
// safe pausing.
type LifecycleController struct {
	cfg     ControllerConfig
	mu      sync.Mutex
	cancels map[string]context.CancelFunc // key: projectID:runID
}

// NewLifecycleController constructs a LifecycleController.
func NewLifecycleController(cfg ControllerConfig) (*LifecycleController, error) {
	if cfg.Store == nil {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "recovery requires a RunStore")
	}
	if cfg.Checkpoints == nil {
		cfg.Checkpoints = NewCheckpointStore()
	}
	if cfg.Clock == nil {
		cfg.Clock = workflow.RealClock{}
	}
	return &LifecycleController{
		cfg:     cfg,
		cancels: make(map[string]context.CancelFunc),
	}, nil
}

// RegisterCancel registers an active in-flight run cancel func so PauseRun or
// CancelRun propagates context immediately.
func (c *LifecycleController) RegisterCancel(projectID, runID string, fn context.CancelFunc) {
	c.mu.Lock()
	c.cancels[projectID+":"+runID] = fn
	c.mu.Unlock()
}

// UnregisterCancel releases the in-flight cancellation hook after a worker exits.
func (c *LifecycleController) UnregisterCancel(projectID, runID string) {
	c.mu.Lock()
	delete(c.cancels, projectID+":"+runID)
	c.mu.Unlock()
}

func (c *LifecycleController) triggerCancel(projectID, runID string) {
	c.mu.Lock()
	fn := c.cancels[projectID+":"+runID]
	delete(c.cancels, projectID+":"+runID)
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// SaveCheckpoint builds and persists an integrity-checked Checkpoint for run.
func (c *LifecycleController) SaveCheckpoint(ctx context.Context, run workflow.Run, eventCursor int64, reason string) (Checkpoint, error) {
	states, err := c.cfg.Store.ListTaskStates(ctx, run.Scope.ProjectID, run.ID)
	if err != nil {
		return Checkpoint{}, err
	}
	taskStatuses := make(map[string]workflow.TaskStatus, len(states))
	acceptedOutputs := make(map[string]workflow.OutputRef)
	for _, ts := range states {
		taskStatuses[ts.TaskID] = ts.Status
		if ts.Status == workflow.TaskStatusAccepted && ts.AcceptedOutput != nil {
			acceptedOutputs[ts.TaskID] = *ts.AcceptedOutput
		}
	}
	polHash, err := workflow.ComputeCanonicalHash(run.Snapshot.ReliabilityPolicy)
	if err != nil {
		return Checkpoint{}, err
	}
	usage := run.BudgetUsage
	if c.cfg.Budgets != nil {
		usage = c.cfg.Budgets.Usage(run.ID)
	}
	return c.cfg.Checkpoints.Save(Checkpoint{
		SchemaVersion:       workflow.SchemaVersion,
		RunID:               run.ID,
		ProjectID:           run.Scope.ProjectID,
		PlanRevision:        run.ActivePlanRevision,
		RunStatus:           run.Status,
		StorageMode:         run.Scope.StorageMode,
		StorageConnectorID:  run.Scope.StorageConnectorID,
		EffectivePolicyHash: polHash,
		AcceptedOutputs:     acceptedOutputs,
		TaskStatuses:        taskStatuses,
		BudgetUsage:         usage,
		EventCursor:         eventCursor,
		Reason:              reason,
		CreatedAt:           c.cfg.Clock.Now().UTC(),
	})
}

// PauseRun idempotently pauses a running/queued run (or when local storage goes
// offline) without copying private content elsewhere, and records a checkpoint.
func (c *LifecycleController) PauseRun(ctx context.Context, projectID, runID, reason string) (workflow.Run, error) {
	run, err := c.cfg.Store.GetRun(ctx, projectID, runID)
	if err != nil {
		return workflow.Run{}, err
	}
	if run.Status == workflow.RunStatusPaused {
		return run, nil
	}
	if run.Status.IsTerminal() {
		return run, workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("cannot pause terminal run (%s)", run.Status))
	}

	c.triggerCancel(projectID, runID)

	next := run
	next.Status = workflow.RunStatusPaused
	next.ErrorMessage = reason
	next.UpdatedAt = c.cfg.Clock.Now().UTC()
	updated, err := c.cfg.Store.TransitionRun(ctx, projectID, runID, run.Version, next, &workflow.OutboxEvent{
		EventID:   "evt-" + uuid.NewString(),
		RunID:     runID,
		ProjectID: projectID,
		Type:      "run.paused",
		Status:    string(workflow.RunStatusPaused),
		CreatedAt: next.UpdatedAt,
	})
	if err != nil {
		return workflow.Run{}, err
	}
	_, _ = c.SaveCheckpoint(ctx, updated, 0, "paused: "+reason)
	return updated, nil
}

// CancelRun idempotently cancels a run, propagates context to stop in-flight
// work, and truthfully reports cancellation limitations.
func (c *LifecycleController) CancelRun(ctx context.Context, projectID, runID, reason string) (CancelResult, error) {
	run, err := c.cfg.Store.GetRun(ctx, projectID, runID)
	if err != nil {
		return CancelResult{}, err
	}
	if run.Status == workflow.RunStatusCanceled {
		return CancelResult{Run: run, Notice: CancellationLimitationNotice}, nil
	}
	if run.Status.IsTerminal() {
		return CancelResult{Run: run, Notice: CancellationLimitationNotice}, workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("cannot cancel terminal run (%s)", run.Status))
	}

	c.triggerCancel(projectID, runID)

	now := c.cfg.Clock.Now().UTC()
	next := run
	next.Status = workflow.RunStatusCanceled
	next.ErrorCode = workflow.ErrCodeCanceled
	next.ErrorMessage = reason
	next.CompletedAt = &now
	next.UpdatedAt = now
	updated, err := c.cfg.Store.TransitionRun(ctx, projectID, runID, run.Version, next, &workflow.OutboxEvent{
		EventID:   "evt-" + uuid.NewString(),
		RunID:     runID,
		ProjectID: projectID,
		Type:      "run.canceled",
		Status:    string(workflow.RunStatusCanceled),
		CreatedAt: now,
	})
	if err != nil {
		return CancelResult{}, err
	}
	return CancelResult{Run: updated, Notice: CancellationLimitationNotice}, nil
}

// ResumeRun reauthorizes principal/grants, verifies selected storage is online
// (with matching local connector identity), verifies checkpoint integrity,
// reapplies stricter server constraints, blocks auto-resume of unknown_effect
// tasks, preserves cumulative budget (NO reset), and transitions Paused -> Queued.
func (c *LifecycleController) ResumeRun(
	ctx context.Context,
	auth reliability.AuthContext,
	projectID, runID string,
	serverConstraints *reliability.ServerConstraints,
) (workflow.Run, error) {
	run, err := c.cfg.Store.GetRun(ctx, projectID, runID)
	if err != nil {
		return workflow.Run{}, err
	}
	if run.Status != workflow.RunStatusPaused && run.Status != workflow.RunStatusWaitingResource {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("cannot resume run in status %q", run.Status))
	}

	// 1. Reauthorize current principal/grants (enforcing revocations!).
	if c.cfg.Grants != nil {
		if err := c.cfg.Grants.Authorize(ctx, auth, run.Scope, "resume", ""); err != nil {
			return workflow.Run{}, workflow.WrapError(workflow.ErrCodeForbidden, "authorization revoked before resume", err)
		}
	}

	// 2. Verify selected storage is online and identity matches.
	if c.cfg.Storage != nil {
		if err := c.cfg.Storage.VerifyStorageOnline(ctx, run.Scope); err != nil {
			return workflow.Run{}, workflow.WrapError(workflow.ErrCodeStorageOffline, "selected project storage unavailable for resume", err)
		}
	}

	// 3. Verify latest checkpoint integrity if one exists.
	if cp, exists, err := c.cfg.Checkpoints.Latest(projectID, runID); err != nil {
		return workflow.Run{}, err
	} else if exists {
		if cp.StorageConnectorID != run.Scope.StorageConnectorID {
			return workflow.Run{}, workflow.NewError(workflow.ErrCodeConflict, "checkpoint storage connector identity mismatch")
		}
	}

	// 4. Revalidate effective reliability policy under current stricter server constraints.
	if _, err := wreliability.ResolveEffectivePolicy(run.Snapshot.ReliabilityPolicy, workflow.ValidationRequirement{}, serverConstraints, false); err != nil {
		return workflow.Run{}, err
	}

	// 5. Block auto-resume if any task has an unresolved unknown_effect.
	states, err := c.cfg.Store.ListTaskStates(ctx, projectID, runID)
	if err != nil {
		return workflow.Run{}, err
	}
	for _, ts := range states {
		if ts.Status == workflow.TaskStatusUnknownEffect {
			return workflow.Run{}, workflow.NewError(workflow.ErrCodeUnknownEffect, fmt.Sprintf("task %q has unresolved unknown_effect; explicit resolution required before resume", ts.TaskID))
		}
	}

	// 6. Re-bind budget without resetting accumulated usage.
	if c.cfg.Budgets != nil {
		c.cfg.Budgets.BindRun(run.ID, run.Snapshot.Budget, run.CreatedAt)
	}

	now := c.cfg.Clock.Now().UTC()
	next := run
	next.Status = workflow.RunStatusQueued
	next.ErrorMessage = ""
	next.UpdatedAt = now
	return c.cfg.Store.TransitionRun(ctx, projectID, runID, run.Version, next, &workflow.OutboxEvent{
		EventID:   "evt-" + uuid.NewString(),
		RunID:     runID,
		ProjectID: projectID,
		Type:      "run.resumed",
		Status:    string(workflow.RunStatusQueued),
		CreatedAt: now,
	})
}

// ReconcileOnStartup scans active attempts for expired worker leases, cleans up
// staged orphan payloads, and expires stale approvals.
// Pure/idempotent tasks with expired leases are failed/requeued safely; external
// mutations with expired leases are marked unknown_effect and NEVER auto-retried.
func (c *LifecycleController) ReconcileOnStartup(
	ctx context.Context,
	projectID, runID string,
	leaseTimeout time.Duration,
	orphanAge time.Duration,
) (ReconcileReport, error) {
	now := c.cfg.Clock.Now().UTC()
	rep := ReconcileReport{}

	run, err := c.cfg.Store.GetRun(ctx, projectID, runID)
	if err != nil {
		return rep, err
	}
	plan, err := c.cfg.Store.GetPlanRevision(ctx, projectID, runID, run.ActivePlanRevision)
	if err != nil {
		return rep, err
	}
	taskByID := make(map[string]workflow.TaskSpec, len(plan.Tasks))
	for _, t := range plan.Tasks {
		taskByID[t.ID] = t
	}

	attempts, err := c.cfg.Store.ListAttempts(ctx, projectID, runID, "")
	if err != nil {
		return rep, err
	}
	for _, att := range attempts {
		if att.Status.IsTerminal() {
			continue
		}
		if now.Sub(att.UpdatedAt) <= leaseTimeout {
			continue
		}
		spec := taskByID[att.TaskID]
		isExternalMut := spec.Capability != nil && spec.Capability.EffectClass == workflow.EffectExternalMutation
		if isExternalMut {
			if _, uerr := c.cfg.Store.UpdateAttemptStatus(ctx, projectID, runID, att.ID, att.LeaseEpoch, workflow.AttemptStatusUnknownEffect, workflow.TaskStatusUnknownEffect, workflow.ErrCodeUnknownEffect, "worker lease expired during external mutation", now); uerr == nil {
				rep.UnknownEffectTasks = append(rep.UnknownEffectTasks, att.TaskID)
			}
		} else {
			if _, uerr := c.cfg.Store.UpdateAttemptStatus(ctx, projectID, runID, att.ID, att.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusReady, workflow.ErrCodeDeadlineExceeded, "worker lease expired; requeued for recovery", now); uerr == nil {
				rep.RequeuedTasks = append(rep.RequeuedTasks, att.TaskID)
			}
		}
	}

	if orphanAge > 0 {
		cleaned, err := c.cfg.Store.CleanupStagedOrphans(ctx, projectID, now.Add(-orphanAge))
		if err != nil {
			return rep, err
		}
		rep.CleanedOrphans = cleaned
	}
	if c.cfg.Approvals != nil {
		rep.ExpiredApprovals = c.cfg.Approvals.ExpireStale()
	}
	return rep, nil
}

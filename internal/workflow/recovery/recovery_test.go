package recovery_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/recovery"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time { return c.t }

type toggleGrant struct{ revoked bool }

func (g *toggleGrant) Authorize(_ context.Context, _ reliability.AuthContext, _ workflow.Scope, _, _ string) error {
	if g.revoked {
		return errors.New("principal grant revoked")
	}
	return nil
}

type toggleStorage struct{ offline bool }

func (s *toggleStorage) VerifyStorageOnline(_ context.Context, _ workflow.Scope) error {
	if s.offline {
		return errors.New("local connector disconnected")
	}
	return nil
}

func seedRecoveryRun(t *testing.T, st *store.MemoryStore, clk *fakeClock, runID string) (workflow.Run, workflow.PlanRevision) {
	t.Helper()
	now := clk.Now()
	pol, _ := reliability.PresetPolicy(reliability.ModeFast)
	plan := workflow.PlanRevision{
		SchemaVersion: workflow.SchemaVersion,
		ID:            "plan-1",
		RunID:         runID,
		Revision:      1,
		CreatedAt:     now,
		Tasks: []workflow.TaskSpec{
			{ID: "pure_task", Name: "Pure step", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryTransient, ExpectedOutput: workflow.OutputBounds{OutputName: "o1", MediaType: "text/plain"}},
			{ID: "mut_task", Name: "External mutation", Kind: workflow.TaskKindTool, Capability: &workflow.CapabilityRequirement{CapabilityID: "ext.write", EffectClass: workflow.EffectExternalMutation, Required: true}, RetryClass: workflow.RetryReconcileOnly, ExpectedOutput: workflow.OutputBounds{OutputName: "o2", MediaType: "text/plain"}},
		},
	}
	run := workflow.Run{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               runID,
		Status:           workflow.RunStatusRunning,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		Scope: workflow.Scope{
			ProjectID:          "proj-1",
			PrincipalID:        "user-1",
			PrincipalKind:      workflow.PrincipalBrowser,
			StorageMode:        workflow.StorageModeLocal,
			StorageConnectorID: "conn-local-1",
		},
		Snapshot: workflow.RunSnapshot{
			Objective:         "Recoverable workflow",
			ReliabilityPolicy: pol,
			Budget:            workflow.DefaultBudget(),
			CreatedAt:         now,
		},
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	created, _, err := st.CreateRun(context.Background(), run, &plan)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return created, plan
}

func TestWorkerCrashReconciliationOrphanCleanupAndUnknownEffect(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{t: time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC)}
	st := store.NewMemoryStore()
	approvals := security.NewApprovalStore(clk)
	run, _ := seedRecoveryRun(t, st, clk, "run-crash")

	// Worker 1 leases both tasks, stages an unpublished payload for pure_task,
	// then crashes before committing! Also create an approval that will expire.
	attPure, err := st.LeaseTaskAttempt(ctx, "proj-1", run.ID, "pure_task", 1, "pod-1", "att-p1", clk.Now())
	if err != nil {
		t.Fatalf("LeaseTaskAttempt pure: %v", err)
	}
	attPure, _ = st.UpdateAttemptStatus(ctx, "proj-1", run.ID, attPure.ID, attPure.LeaseEpoch, workflow.AttemptStatusRunning, workflow.TaskStatusRunning, "", "", clk.Now())
	_, err = st.StagePayload(ctx, workflow.PayloadRecord{
		PayloadID:   "pay-orphan",
		RunID:       run.ID,
		ProjectID:   "proj-1",
		TaskID:      "pure_task",
		AttemptID:   attPure.ID,
		MediaType:   "text/plain",
		ContentHash: workflow.ComputeBytesHash([]byte("partial draft")),
		ByteSize:    13,
		CreatedAt:   clk.Now(),
	}, []byte("partial draft"))
	if err != nil {
		t.Fatalf("StagePayload: %v", err)
	}

	attMut, err := st.LeaseTaskAttempt(ctx, "proj-1", run.ID, "mut_task", 1, "pod-1", "att-m1", clk.Now())
	if err != nil {
		t.Fatalf("LeaseTaskAttempt mut: %v", err)
	}
	_, _ = st.UpdateAttemptStatus(ctx, "proj-1", run.ID, attMut.ID, attMut.LeaseEpoch, workflow.AttemptStatusRunning, workflow.TaskStatusRunning, "", "", clk.Now())

	_, _ = approvals.Request(security.ApprovalBinding{
		PrincipalID: "user-1", ProjectID: "proj-1", RunID: run.ID, TaskID: "mut_task", CapabilityID: "ext.write",
	}, "stale approval", 1*time.Minute)

	// Advance fake clock past lease timeout, orphan cutoff, and approval TTL.
	clk.t = clk.t.Add(10 * time.Minute)

	ctrl, err := recovery.NewLifecycleController(recovery.ControllerConfig{
		Store:     st,
		Approvals: approvals,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("NewLifecycleController: %v", err)
	}

	rep, err := ctrl.ReconcileOnStartup(ctx, "proj-1", run.ID, 2*time.Minute, 5*time.Minute)
	if err != nil {
		t.Fatalf("ReconcileOnStartup: %v", err)
	}
	if len(rep.RequeuedTasks) != 1 || rep.RequeuedTasks[0] != "pure_task" {
		t.Fatalf("expected pure_task requeued, got %+v", rep.RequeuedTasks)
	}
	if len(rep.UnknownEffectTasks) != 1 || rep.UnknownEffectTasks[0] != "mut_task" {
		t.Fatalf("expected mut_task marked unknown_effect, got %+v", rep.UnknownEffectTasks)
	}
	if rep.CleanedOrphans != 1 || rep.ExpiredApprovals != 1 {
		t.Fatalf("expected 1 cleaned orphan and 1 expired approval, got %+v", rep)
	}

	// Verify Pod 2 can now lease pure_task, while stale Pod 1 cannot commit with old epoch!
	attPure2, err := st.LeaseTaskAttempt(ctx, "proj-1", run.ID, "pure_task", 1, "pod-2", "att-p2", clk.Now())
	if err != nil {
		t.Fatalf("Pod 2 LeaseTaskAttempt pure_task: %v", err)
	}
	if attPure2.LeaseEpoch <= attPure.LeaseEpoch {
		t.Fatalf("expected strictly higher lease epoch for Pod 2")
	}
	if _, err := st.UpdateAttemptStatus(ctx, "proj-1", run.ID, attPure.ID, attPure.LeaseEpoch, workflow.AttemptStatusValidating, workflow.TaskStatusValidating, "", "", clk.Now()); workflow.CodeOf(err) != workflow.ErrCodeStaleLease {
		t.Fatalf("stale Pod 1 update must fail with stale_lease, got %v", err)
	}

	// Pause and try to resume: MUST be blocked because mut_task is in unknown_effect.
	if _, err := ctrl.PauseRun(ctx, "proj-1", run.ID, "operator pause"); err != nil {
		t.Fatalf("PauseRun: %v", err)
	}
	if _, err := ctrl.ResumeRun(ctx, nil, "proj-1", run.ID, nil); workflow.CodeOf(err) != workflow.ErrCodeUnknownEffect {
		t.Fatalf("expected unknown_effect blocking auto-resume, got %v", err)
	}
}

func TestPauseResumeAuthRevocationStorageOfflineCorruptedCheckpointAndCancel(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{t: time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC)}
	st := store.NewMemoryStore()
	cps := recovery.NewCheckpointStore()
	grants := &toggleGrant{}
	stor := &toggleStorage{}
	budgets := security.NewDurableBudgetLedger(clk)

	run, _ := seedRecoveryRun(t, st, clk, "run-life")
	budgets.BindRun(run.ID, run.Snapshot.Budget, clk.Now())
	res, _ := budgets.Reserve(ctx, run.ID, "pure_task", 1024, 1, 0)
	_ = budgets.Reconcile(ctx, res, wscheduler.ActualUsage{Tokens: 1024, ModelCall: 1})

	ctrl, _ := recovery.NewLifecycleController(recovery.ControllerConfig{
		Store:       st,
		Checkpoints: cps,
		Grants:      grants,
		Budgets:     budgets,
		Storage:     stor,
		Clock:       clk,
	})

	// Register active cancel func and pause -> context must be canceled and checkpoint saved.
	runCtx, cancelFn := context.WithCancel(ctx)
	ctrl.RegisterCancel("proj-1", run.ID, cancelFn)

	paused, err := ctrl.PauseRun(ctx, "proj-1", run.ID, "local connector offline")
	if err != nil || paused.Status != workflow.RunStatusPaused {
		t.Fatalf("PauseRun: %+v, %v", paused, err)
	}
	if runCtx.Err() == nil {
		t.Fatalf("expected PauseRun to cancel active context")
	}

	// 1. Auth revocation blocks resume.
	grants.revoked = true
	if _, err := ctrl.ResumeRun(ctx, nil, "proj-1", run.ID, nil); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden on revoked auth before resume, got %v", err)
	}
	grants.revoked = false

	// 2. Local storage offline blocks resume.
	stor.offline = true
	if _, err := ctrl.ResumeRun(ctx, nil, "proj-1", run.ID, nil); workflow.CodeOf(err) != workflow.ErrCodeStorageOffline {
		t.Fatalf("expected storage_offline before resume, got %v", err)
	}
	stor.offline = false

	// 3. Corrupted checkpoint hash fails closed on resume.
	cps.CorruptForTest("proj-1", run.ID)
	if _, err := ctrl.ResumeRun(ctx, nil, "proj-1", run.ID, nil); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
		t.Fatalf("expected validation_failed on corrupted checkpoint, got %v", err)
	}

	// Re-save valid checkpoint, then resume -> succeeds and preserves cumulative budget!
	if _, err := ctrl.SaveCheckpoint(ctx, paused, 5, "repaired valid checkpoint"); err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}
	resumed, err := ctrl.ResumeRun(ctx, nil, "proj-1", run.ID, nil)
	if err != nil || resumed.Status != workflow.RunStatusQueued {
		t.Fatalf("ResumeRun failed: %+v, %v", resumed, err)
	}
	if budgets.Usage(run.ID).Tokens != 1024 {
		t.Fatalf("budget usage was reset on resume: got %d, want 1024", budgets.Usage(run.ID).Tokens)
	}

	// 4. Idempotent CancelRun truthfully exposes cancellation limitation notice.
	c1, err := ctrl.CancelRun(ctx, "proj-1", run.ID, "user clicked cancel")
	if err != nil || c1.Run.Status != workflow.RunStatusCanceled {
		t.Fatalf("CancelRun 1: %+v, %v", c1, err)
	}
	if !strings.Contains(c1.Notice, "does not undo remote side effects") {
		t.Fatalf("missing truthful cancellation limitation notice: %q", c1.Notice)
	}
	c2, err := ctrl.CancelRun(ctx, "proj-1", run.ID, "duplicate cancel")
	if err != nil || c2.Run.Status != workflow.RunStatusCanceled {
		t.Fatalf("idempotent CancelRun 2 failed: %+v, %v", c2, err)
	}
}

package wscheduler_test

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/scheduler"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

type concurrentModelRunner struct {
	mu          sync.Mutex
	inFlight    int
	maxInFlight int
	calls       map[string]int
	delay       time.Duration
}

func (r *concurrentModelRunner) RunModel(ctx context.Context, _ reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	r.mu.Lock()
	r.inFlight++
	if r.inFlight > r.maxInFlight {
		r.maxInFlight = r.inFlight
	}
	if r.calls == nil {
		r.calls = make(map[string]int)
	}
	r.calls[req.TaskID]++
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		r.inFlight--
		r.mu.Unlock()
	}()

	if r.delay > 0 {
		select {
		case <-ctx.Done():
			return workflow.ModelCallResult{}, ctx.Err()
		case <-time.After(r.delay):
		}
	}

	b, _ := json.Marshal(map[string]any{"task": req.TaskID, "ok": true})
	return workflow.ModelCallResult{
		MediaType: "application/json",
		Payload:   b,
		Audit:     workflow.RouteAudit{InputTokens: 200, OutputTokens: 100},
	}, nil
}

func newDiamondRunAndPlan(runID string, maxConcurrency int, budget workflow.Budget) (workflow.Run, workflow.PlanRevision) {
	now := time.Now().UTC()
	pol, _ := reliability.PresetPolicy(reliability.ModeFast)
	budget.MaxConcurrency = maxConcurrency
	deliverables := []workflow.DeliverableSpec{
		{Name: "final.json", Required: true, MediaType: "application/json", SourceTaskID: "join", OutputName: "merged"},
	}
	run := workflow.Run{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               runID,
		Status:           workflow.RunStatusCreated,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		Scope: workflow.Scope{
			ProjectID:          "proj-1",
			PrincipalID:        "user-1",
			PrincipalKind:      workflow.PrincipalBrowser,
			StorageMode:        workflow.StorageModeHosted,
			StorageConnectorID: "conn-1",
		},
		Snapshot: workflow.RunSnapshot{
			Objective:         "Diamond parallel test",
			Deliverables:      deliverables,
			ReliabilityPolicy: pol,
			Budget:            budget,
			CreatedAt:         now,
		},
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	plan := workflow.PlanRevision{
		SchemaVersion: workflow.SchemaVersion,
		ID:            "plan-1",
		RunID:         runID,
		Revision:      1,
		CreatedAt:     now,
		Deliverables:  deliverables,
		Tasks: []workflow.TaskSpec{
			{ID: "root", Name: "Root", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "seed", MediaType: "application/json"}},
			{ID: "branch_a", Name: "Branch A", Kind: workflow.TaskKindGenerate, Dependencies: []string{"root"}, RetryClass: workflow.RetryNone, Inputs: []workflow.InputRef{{Name: "seed", Kind: workflow.InputRefUpstreamOutput, TaskID: "root", OutputName: "seed"}}, ExpectedOutput: workflow.OutputBounds{OutputName: "a", MediaType: "application/json"}},
			{ID: "branch_b", Name: "Branch B", Kind: workflow.TaskKindGenerate, Dependencies: []string{"root"}, RetryClass: workflow.RetryNone, Inputs: []workflow.InputRef{{Name: "seed", Kind: workflow.InputRefUpstreamOutput, TaskID: "root", OutputName: "seed"}}, ExpectedOutput: workflow.OutputBounds{OutputName: "b", MediaType: "application/json"}},
			{ID: "join", Name: "Join", Kind: workflow.TaskKindGenerate, Dependencies: []string{"branch_a", "branch_b"}, RetryClass: workflow.RetryNone, Inputs: []workflow.InputRef{{Name: "a", Kind: workflow.InputRefUpstreamOutput, TaskID: "branch_a", OutputName: "a"}, {Name: "b", Kind: workflow.InputRefUpstreamOutput, TaskID: "branch_b", OutputName: "b"}}, ExpectedOutput: workflow.OutputBounds{OutputName: "merged", MediaType: "application/json"}},
		},
	}
	return run, plan
}

func TestDiamondParallelismCapacityCapAndNoDeadlockWithVerifier(t *testing.T) {
	ctx := context.Background()

	t.Run("diamond_branches_run_concurrently_within_capacity_cap", func(t *testing.T) {
		st := store.NewMemoryStore()
		run, plan := newDiamondRunAndPlan("run-par", 2, workflow.DefaultBudget())
		_, _, _ = st.CreateRun(ctx, run, &plan)

		pool := wscheduler.NewCapacityPool(map[string]scheduler.QueuePolicy{
			"conn-1": {ConnectorID: "conn-1", MaxActive: 2, MaxQueued: 8},
		}, nil)
		runner := &concurrentModelRunner{delay: 25 * time.Millisecond}
		budget := wscheduler.NewMemoryBudgetAccountant()
		budget.RegisterRun(run.ID, run.Snapshot.Budget)

		var events []wscheduler.ScheduleEvent
		var evMu sync.Mutex
		coord, err := wscheduler.NewCoordinator(wscheduler.CoordinatorConfig{
			Store:        st,
			Models:       runner,
			CapacityPool: pool,
			Budget:       budget,
			Limits:       wscheduler.ConcurrencyLimits{MaxPerRun: 2, MaxPerActor: 4, MaxServer: 8},
			Events: func(ev wscheduler.ScheduleEvent) {
				evMu.Lock()
				events = append(events, ev)
				evMu.Unlock()
			},
		})
		if err != nil {
			t.Fatalf("NewCoordinator: %v", err)
		}

		finalRun, err := coord.ExecuteRun(ctx, nil, "proj-1", run.ID)
		if err != nil {
			t.Fatalf("ExecuteRun: %v", err)
		}
		if finalRun.Status != workflow.RunStatusCompleted {
			t.Fatalf("expected completed, got %s (%s)", finalRun.Status, finalRun.ErrorMessage)
		}
		if runner.maxInFlight != 2 {
			t.Fatalf("expected branch_a and branch_b to overlap with maxInFlight=2, got %d", runner.maxInFlight)
		}
		if pool.ActiveCount("conn-1") != 0 {
			t.Fatalf("expected all capacity slots released, got %d", pool.ActiveCount("conn-1"))
		}
		usage := budget.Usage(run.ID)
		if usage.ModelCalls != 4 || usage.Tokens != 1200 {
			t.Fatalf("unexpected reconciled budget usage: %+v", usage)
		}
		if len(events) == 0 {
			t.Fatalf("expected privacy-safe schedule events")
		}
	})

	t.Run("single_connector_max_active_1_queues_and_never_deadlocks_with_verifier", func(t *testing.T) {
		st := store.NewMemoryStore()
		run, plan := newDiamondRunAndPlan("run-nodeadlock", 2, workflow.DefaultBudget())
		_, _, _ = st.CreateRun(ctx, run, &plan)

		// Single constrained device with MaxActive = 1!
		pool := wscheduler.NewCapacityPool(map[string]scheduler.QueuePolicy{
			"conn-1": {ConnectorID: "conn-1", MaxActive: 1, MaxQueued: 8},
		}, nil)
		runner := &concurrentModelRunner{delay: 10 * time.Millisecond}

		// Verifier also acquires a slot on the SAME constrained conn-1!
		// Because Coordinator releases the generation slot BEFORE calling Validator,
		// this must complete without deadlocking.
		var verifierCalls atomic.Int32
		validator := validatorFunc(func(vctx context.Context, _ reliability.AuthContext, _ workflow.StageValidationRequest) (workflow.StageValidationResult, error) {
			adm, _, err := pool.AcquireSlot(vctx, "conn-1")
			if err != nil {
				return workflow.StageValidationResult{}, err
			}
			defer adm.Release()
			verifierCalls.Add(1)
			return workflow.StageValidationResult{Status: workflow.ValidationStatusPassed, Accepted: true}, nil
		})

		coord, _ := wscheduler.NewCoordinator(wscheduler.CoordinatorConfig{
			Store:        st,
			Models:       runner,
			Validator:    validator,
			CapacityPool: pool,
			Limits:       wscheduler.ConcurrencyLimits{MaxPerRun: 2, MaxPerActor: 4, MaxServer: 8},
		})

		vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		finalRun, err := coord.ExecuteRun(vctx, nil, "proj-1", run.ID)
		if err != nil {
			t.Fatalf("ExecuteRun deadlocked or failed: %v", err)
		}
		if finalRun.Status != workflow.RunStatusCompleted {
			t.Fatalf("expected completed, got %s", finalRun.Status)
		}
		if runner.maxInFlight > 1 {
			t.Fatalf("single connector capacity=1 was exceeded: maxInFlight=%d", runner.maxInFlight)
		}
		if verifierCalls.Load() != 4 {
			t.Fatalf("expected 4 verifier calls, got %d", verifierCalls.Load())
		}
	})
}

func TestMultiPodCompetingLeasesAndSharedBudgetExhaustion(t *testing.T) {
	ctx := context.Background()

	t.Run("two_pods_competing_on_shared_store_never_double_execute_task", func(t *testing.T) {
		st := store.NewMemoryStore()
		run, plan := newDiamondRunAndPlan("run-multipod", 2, workflow.DefaultBudget())
		_, _, _ = st.CreateRun(ctx, run, &plan)

		runner := &concurrentModelRunner{delay: 15 * time.Millisecond}
		podA, _ := wscheduler.NewCoordinator(wscheduler.CoordinatorConfig{
			Store:    st,
			Models:   runner,
			WorkerID: "pod-A",
			Limits:   wscheduler.ConcurrencyLimits{MaxPerRun: 2, MaxPerActor: 4, MaxServer: 8},
		})
		podB, _ := wscheduler.NewCoordinator(wscheduler.CoordinatorConfig{
			Store:    st,
			Models:   runner,
			WorkerID: "pod-B",
			Limits:   wscheduler.ConcurrencyLimits{MaxPerRun: 2, MaxPerActor: 4, MaxServer: 8},
		})

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = podA.ExecuteRun(ctx, nil, "proj-1", run.ID)
		}()
		go func() {
			defer wg.Done()
			_, _ = podB.ExecuteRun(ctx, nil, "proj-1", run.ID)
		}()
		wg.Wait()

		finalRun, err := st.GetRun(ctx, "proj-1", run.ID)
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		if finalRun.Status != workflow.RunStatusCompleted {
			t.Fatalf("expected completed run across two competing pods, got %s", finalRun.Status)
		}
		for taskID, count := range runner.calls {
			if count != 1 {
				t.Fatalf("task %q executed %d times across competing pods (expected exactly 1)", taskID, count)
			}
		}
	})

	t.Run("shared_budget_exhaustion_prevents_oversubscription", func(t *testing.T) {
		st := store.NewMemoryStore()
		tight := workflow.DefaultBudget()
		tight.MaxModelCalls = 2 // Only enough for root + 1 branch, not all 4 tasks
		run, plan := newDiamondRunAndPlan("run-budget", 2, tight)
		_, _, _ = st.CreateRun(ctx, run, &plan)

		runner := &concurrentModelRunner{delay: 10 * time.Millisecond}
		budget := wscheduler.NewMemoryBudgetAccountant()
		budget.RegisterRun(run.ID, tight)

		coord, _ := wscheduler.NewCoordinator(wscheduler.CoordinatorConfig{
			Store:  st,
			Models: runner,
			Budget: budget,
			Limits: wscheduler.ConcurrencyLimits{MaxPerRun: 2, MaxPerActor: 4, MaxServer: 8},
		})
		finalRun, err := coord.ExecuteRun(ctx, nil, "proj-1", run.ID)
		if err != nil {
			t.Fatalf("ExecuteRun: %v", err)
		}
		if finalRun.Status != workflow.RunStatusFailed || finalRun.ErrorCode != workflow.ErrCodeBudgetExhausted {
			t.Fatalf("expected failed/budget_exhausted, got %s/%s", finalRun.Status, finalRun.ErrorCode)
		}
		if budget.Usage(run.ID).ModelCalls > 2 {
			t.Fatalf("budget oversubscribed: %d > 2", budget.Usage(run.ID).ModelCalls)
		}
	})
}

type validatorFunc func(ctx context.Context, auth reliability.AuthContext, req workflow.StageValidationRequest) (workflow.StageValidationResult, error)

func (f validatorFunc) ValidateStage(ctx context.Context, auth reliability.AuthContext, req workflow.StageValidationRequest) (workflow.StageValidationResult, error) {
	return f(ctx, auth, req)
}

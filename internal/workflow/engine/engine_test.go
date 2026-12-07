package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/DarlingGoose/lma/internal/workflow/store"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

type fakeModelRunner struct {
	mu      sync.Mutex
	order   []string
	handler func(ctx context.Context, req workflow.ModelCallRequest) (workflow.ModelCallResult, error)
}

func (f *fakeModelRunner) RunModel(ctx context.Context, _ reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	f.mu.Lock()
	f.order = append(f.order, req.TaskID)
	f.mu.Unlock()
	return f.handler(ctx, req)
}

func newBaseRun(runID, projectID, objective string, deliverables []workflow.DeliverableSpec, now time.Time) workflow.Run {
	pol, _ := reliability.PresetPolicy(reliability.ModeFast)
	return workflow.Run{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               runID,
		Status:           workflow.RunStatusCreated,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		Scope: workflow.Scope{
			ProjectID:     projectID,
			PrincipalID:   "user-1",
			PrincipalKind: workflow.PrincipalBrowser,
			StorageMode:   workflow.StorageModeHosted,
		},
		Snapshot: workflow.RunSnapshot{
			Objective:         objective,
			Deliverables:      deliverables,
			ReliabilityPolicy: pol,
			Budget:            workflow.DefaultBudget(),
			CreatedAt:         now,
		},
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
}

func TestDeterministicDiamondGraphAndRepeatability(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)

	runOnce := func() (workflow.Run, []string, string) {
		st := store.NewMemoryStore()
		reg := capability.NewRegistry(capability.RegistryOptions{Clock: fixedClock{now}})
		_ = capability.RegisterPureFunc(reg, capability.NewPureDescriptor(
			"pure.echo", "1", "Echo", "Echoes literal input.", nil, nil,
		), func(_ context.Context, args map[string]any, _ map[string][]byte) (string, []byte, error) {
			b, _ := json.Marshal(args)
			return "application/json", b, nil
		})

		models := &fakeModelRunner{
			handler: func(_ context.Context, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
				switch req.TaskID {
				case "branch_a":
					return workflow.ModelCallResult{
						MediaType: "application/json",
						Payload:   []byte(`{"part":"A","from":"` + string(req.ResolvedInputs["seed"]) + `"}`),
					}, nil
				case "branch_b":
					return workflow.ModelCallResult{
						MediaType: "application/json",
						Payload:   []byte(`{"part":"B","from":"` + string(req.ResolvedInputs["seed"]) + `"}`),
					}, nil
				case "join":
					out, _ := json.Marshal(map[string]any{
						"a": string(req.ResolvedInputs["a"]),
						"b": string(req.ResolvedInputs["b"]),
					})
					return workflow.ModelCallResult{
						MediaType: "application/json",
						Payload:   out,
					}, nil
				default:
					return workflow.ModelCallResult{}, fmt.Errorf("unexpected task %s", req.TaskID)
				}
			},
		}

		deliverables := []workflow.DeliverableSpec{
			{Name: "final.json", Required: true, MediaType: "application/json", SourceTaskID: "join", OutputName: "merged"},
		}
		run := newBaseRun("run-diamond", "proj-1", "Diamond fan-out and fan-in", deliverables, now)
		plan := workflow.PlanRevision{
			SchemaVersion: workflow.SchemaVersion,
			ID:            "plan-1",
			RunID:         run.ID,
			Revision:      1,
			CreatedAt:     now,
			Deliverables:  deliverables,
			Tasks: []workflow.TaskSpec{
				{
					ID:         "root",
					Name:       "Seed",
					Kind:       workflow.TaskKindTool,
					RetryClass: workflow.RetryIdempotent,
					Capability: &workflow.CapabilityRequirement{CapabilityID: "pure.echo", Version: "1", EffectClass: workflow.EffectPure, Required: true},
					Arguments:  json.RawMessage(`{"seed":1}`),
					ExpectedOutput: workflow.OutputBounds{
						OutputName: "seed",
						MediaType:  "application/json",
					},
				},
				{
					ID:           "branch_b",
					Name:         "Branch B",
					Kind:         workflow.TaskKindGenerate,
					Dependencies: []string{"root"},
					RetryClass:   workflow.RetryTransient,
					Inputs:       []workflow.InputRef{{Name: "seed", Kind: workflow.InputRefUpstreamOutput, TaskID: "root", OutputName: "seed"}},
					ExpectedOutput: workflow.OutputBounds{
						OutputName: "b_out",
						MediaType:  "application/json",
					},
				},
				{
					ID:           "branch_a",
					Name:         "Branch A",
					Kind:         workflow.TaskKindGenerate,
					Dependencies: []string{"root"},
					RetryClass:   workflow.RetryTransient,
					Inputs:       []workflow.InputRef{{Name: "seed", Kind: workflow.InputRefUpstreamOutput, TaskID: "root", OutputName: "seed"}},
					ExpectedOutput: workflow.OutputBounds{
						OutputName: "a_out",
						MediaType:  "application/json",
					},
				},
				{
					ID:           "join",
					Name:         "Join",
					Kind:         workflow.TaskKindGenerate,
					Dependencies: []string{"branch_a", "branch_b"},
					RetryClass:   workflow.RetryTransient,
					Inputs: []workflow.InputRef{
						{Name: "a", Kind: workflow.InputRefUpstreamOutput, TaskID: "branch_a", OutputName: "a_out"},
						{Name: "b", Kind: workflow.InputRefUpstreamOutput, TaskID: "branch_b", OutputName: "b_out"},
					},
					ExpectedOutput: workflow.OutputBounds{
						OutputName: "merged",
						MediaType:  "application/json",
					},
				},
			},
		}
		if _, _, err := st.CreateRun(ctx, run, &plan); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		exec, err := engine.NewExecutor(engine.ExecutorConfig{
			Store:        st,
			Catalog:      reg,
			Capabilities: reg,
			Models:       models,
			Clock:        fixedClock{now},
		})
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		finalRun, err := exec.ExecuteRun(ctx, nil, "proj-1", run.ID)
		if err != nil {
			t.Fatalf("ExecuteRun: %v", err)
		}
		return finalRun, models.order, finalRun.DeliverableOutputs["final.json"].ContentHash
	}

	r1, order1, hash1 := runOnce()
	r2, order2, hash2 := runOnce()

	if r1.Status != workflow.RunStatusCompleted || r2.Status != workflow.RunStatusCompleted {
		t.Fatalf("expected completed runs, got %s and %s", r1.Status, r2.Status)
	}
	// Deterministic tie-breaking: branch_a always precedes branch_b
	expectedOrder := []string{"branch_a", "branch_b", "join"}
	for i := range expectedOrder {
		if order1[i] != expectedOrder[i] || order2[i] != expectedOrder[i] {
			t.Fatalf("non-deterministic execution order: run1=%v run2=%v want=%v", order1, order2, expectedOrder)
		}
	}
	if hash1 == "" || hash1 != hash2 {
		t.Fatalf("expected identical deliverable content hash across repeated runs: %q vs %q", hash1, hash2)
	}
}

func TestDAGValidationRejectsCyclesDanglingInputsNonAncestorAndUnknownCapabilities(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	scope := workflow.Scope{
		ProjectID:     "proj-1",
		PrincipalID:   "user-1",
		PrincipalKind: workflow.PrincipalBrowser,
		StorageMode:   workflow.StorageModeHosted,
	}
	reg := capability.NewRegistry(capability.RegistryOptions{})

	basePlan := func(tasks []workflow.TaskSpec) workflow.PlanRevision {
		return workflow.PlanRevision{
			SchemaVersion: workflow.SchemaVersion,
			ID:            "p1",
			RunID:         "r1",
			Revision:      1,
			CreatedAt:     now,
			Tasks:         tasks,
		}
	}

	t.Run("cycle_detected", func(t *testing.T) {
		plan := basePlan([]workflow.TaskSpec{
			{ID: "a", Name: "A", Kind: workflow.TaskKindGenerate, Dependencies: []string{"b"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
			{ID: "b", Name: "B", Kind: workflow.TaskKindGenerate, Dependencies: []string{"a"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
		})
		if _, err := engine.ValidatePlan(ctx, nil, scope, plan, reg, engine.DefaultDAGLimits()); workflow.CodeOf(err) != workflow.ErrCodeCycleDetected {
			t.Fatalf("expected cycle_detected, got %v", err)
		}
	})

	t.Run("dangling_dependency", func(t *testing.T) {
		plan := basePlan([]workflow.TaskSpec{
			{ID: "a", Name: "A", Kind: workflow.TaskKindGenerate, Dependencies: []string{"missing"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
		})
		if _, err := engine.ValidatePlan(ctx, nil, scope, plan, reg, engine.DefaultDAGLimits()); workflow.CodeOf(err) != workflow.ErrCodePlanInvalid {
			t.Fatalf("expected plan_invalid, got %v", err)
		}
	})

	t.Run("non_ancestor_input_ref", func(t *testing.T) {
		plan := basePlan([]workflow.TaskSpec{
			{ID: "a", Name: "A", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "oa", MediaType: "text/plain"}},
			{ID: "b", Name: "B", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryNone, Inputs: []workflow.InputRef{{Name: "in", Kind: workflow.InputRefUpstreamOutput, TaskID: "a", OutputName: "oa"}}, ExpectedOutput: workflow.OutputBounds{OutputName: "ob", MediaType: "text/plain"}},
		})
		if _, err := engine.ValidatePlan(ctx, nil, scope, plan, reg, engine.DefaultDAGLimits()); workflow.CodeOf(err) != workflow.ErrCodeMalformedRef {
			t.Fatalf("expected malformed_ref for non-ancestor input, got %v", err)
		}
	})

	t.Run("malicious_unknown_capability_ref", func(t *testing.T) {
		plan := basePlan([]workflow.TaskSpec{
			{
				ID:         "a",
				Name:       "Shell",
				Kind:       workflow.TaskKindTool,
				Capability: &workflow.CapabilityRequirement{CapabilityID: "shell.exec_arbitrary", EffectClass: workflow.EffectExternalMutation, Required: true},
				RetryClass: workflow.RetryNone,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "o",
					MediaType:  "text/plain",
				},
			},
		})
		if _, err := engine.ValidatePlan(ctx, nil, scope, plan, reg, engine.DefaultDAGLimits()); workflow.CodeOf(err) != workflow.ErrCodeCapabilityNotFound {
			t.Fatalf("expected capability_not_found, got %v", err)
		}
	})
}

func TestSchemaMismatchBlocksDownstreamAndRequiredDeliverableInvariant(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	st := store.NewMemoryStore()

	downstreamRan := false
	models := &fakeModelRunner{
		handler: func(_ context.Context, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
			if req.TaskID == "t1" {
				// Return JSON missing required field "items" -> fails schema check
				return workflow.ModelCallResult{
					MediaType: "application/json",
					Payload:   []byte(`{"wrong_key":123}`),
				}, nil
			}
			downstreamRan = true
			return workflow.ModelCallResult{MediaType: "text/markdown", Payload: []byte("# Report")}, nil
		},
	}

	deliverables := []workflow.DeliverableSpec{
		{Name: "report.md", Required: true, MediaType: "text/markdown", SourceTaskID: "t2", OutputName: "doc"},
	}
	run := newBaseRun("run-schema-fail", "proj-1", "Produce validated report", deliverables, now)
	plan := workflow.PlanRevision{
		SchemaVersion: workflow.SchemaVersion,
		ID:            "p1",
		RunID:         run.ID,
		Revision:      1,
		CreatedAt:     now,
		Deliverables:  deliverables,
		Tasks: []workflow.TaskSpec{
			{
				ID:         "t1",
				Name:       "Extract",
				Kind:       workflow.TaskKindGenerate,
				RetryClass: workflow.RetryNone,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "data",
					MediaType:  "application/json",
					Schema:     json.RawMessage(`{"type":"object","required":["items"],"properties":{"items":{"type":"array"}}}`),
				},
			},
			{
				ID:           "t2",
				Name:         "Render",
				Kind:         workflow.TaskKindGenerate,
				Dependencies: []string{"t1"},
				RetryClass:   workflow.RetryNone,
				Inputs:       []workflow.InputRef{{Name: "data", Kind: workflow.InputRefUpstreamOutput, TaskID: "t1", OutputName: "data"}},
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "doc",
					MediaType:  "text/markdown",
				},
			},
		},
	}
	_, _, _ = st.CreateRun(ctx, run, &plan)
	exec, _ := engine.NewExecutor(engine.ExecutorConfig{Store: st, Models: models, Clock: fixedClock{now}})
	finalRun, err := exec.ExecuteRun(ctx, nil, "proj-1", run.ID)
	if err != nil {
		t.Fatalf("ExecuteRun returned unexpected error: %v", err)
	}
	if downstreamRan {
		t.Fatalf("downstream task t2 must NOT execute after t1 schema validation failure")
	}
	if finalRun.Status == workflow.RunStatusCompleted || finalRun.Status == workflow.RunStatusCompletedWithWarnings {
		t.Fatalf("run must not complete when required deliverable is missing, got %s", finalRun.Status)
	}
	if finalRun.Status != workflow.RunStatusFailed {
		t.Fatalf("expected failed run status, got %s", finalRun.Status)
	}
}

func TestOptionalSkippedBranchAndCancellationAndUnknownEffect(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("optional_branch_skipped_when_optional_dep_fails", func(t *testing.T) {
		st := store.NewMemoryStore()
		models := &fakeModelRunner{
			handler: func(_ context.Context, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
				if req.TaskID == "opt_fetch" {
					return workflow.ModelCallResult{}, workflow.NewError(workflow.ErrCodeCapabilityDenied, "optional source denied")
				}
				return workflow.ModelCallResult{MediaType: "text/plain", Payload: []byte("ok")}, nil
			},
		}
		deliverables := []workflow.DeliverableSpec{
			{Name: "main.txt", Required: true, MediaType: "text/plain", SourceTaskID: "main", OutputName: "out"},
		}
		run := newBaseRun("run-opt", "proj-1", "Main with optional enrichment", deliverables, now)
		plan := workflow.PlanRevision{
			SchemaVersion: workflow.SchemaVersion,
			ID:            "p1",
			RunID:         run.ID,
			Revision:      1,
			CreatedAt:     now,
			Deliverables:  deliverables,
			Tasks: []workflow.TaskSpec{
				{ID: "main", Name: "Main", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "out", MediaType: "text/plain"}},
				{ID: "opt_fetch", Name: "Optional Fetch", Kind: workflow.TaskKindGenerate, Optional: true, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "extra", MediaType: "text/plain"}},
				{ID: "opt_summarize", Name: "Optional Summarize", Kind: workflow.TaskKindGenerate, Optional: true, Dependencies: []string{"opt_fetch"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "sum", MediaType: "text/plain"}},
			},
		}
		_, _, _ = st.CreateRun(ctx, run, &plan)
		exec, _ := engine.NewExecutor(engine.ExecutorConfig{Store: st, Models: models, Clock: fixedClock{now}})
		finalRun, err := exec.ExecuteRun(ctx, nil, "proj-1", run.ID)
		if err != nil {
			t.Fatalf("ExecuteRun: %v", err)
		}
		if finalRun.Status != workflow.RunStatusCompleted {
			t.Fatalf("expected completed run when only optional branch fails/skips, got %s", finalRun.Status)
		}
		states, _ := st.ListTaskStates(ctx, "proj-1", run.ID)
		stateMap := map[string]workflow.TaskStatus{}
		for _, s := range states {
			stateMap[s.TaskID] = s.Status
		}
		if stateMap["opt_summarize"] != workflow.TaskStatusSkipped {
			t.Fatalf("expected opt_summarize to be skipped, got %s", stateMap["opt_summarize"])
		}
	})

	t.Run("unknown_effect_preserved_and_not_retried", func(t *testing.T) {
		st := store.NewMemoryStore()
		calls := 0
		models := &fakeModelRunner{
			handler: func(_ context.Context, _ workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
				calls++
				return workflow.ModelCallResult{}, workflow.NewError(workflow.ErrCodeUnknownEffect, "remote timeout after dispatch")
			},
		}
		run := newBaseRun("run-unk", "proj-1", "Uncertain effect", nil, now)
		plan := workflow.PlanRevision{
			SchemaVersion: workflow.SchemaVersion,
			ID:            "p1",
			RunID:         run.ID,
			Revision:      1,
			CreatedAt:     now,
			Tasks: []workflow.TaskSpec{
				{ID: "t1", Name: "Mutate", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryTransient, MaxAttempts: 3, ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
			},
		}
		_, _, _ = st.CreateRun(ctx, run, &plan)
		exec, _ := engine.NewExecutor(engine.ExecutorConfig{Store: st, Models: models, Clock: fixedClock{now}})
		finalRun, _ := exec.ExecuteRun(ctx, nil, "proj-1", run.ID)
		if calls != 1 {
			t.Fatalf("unknown_effect must NEVER be retried, got %d calls", calls)
		}
		if finalRun.ErrorCode != workflow.ErrCodeUnknownEffect {
			t.Fatalf("expected unknown_effect error code, got %s", finalRun.ErrorCode)
		}
	})

	t.Run("cancellation_stops_new_tasks_race", func(t *testing.T) {
		st := store.NewMemoryStore()
		cancelCtx, cancel := context.WithCancel(context.Background())
		models := &fakeModelRunner{
			handler: func(ctx context.Context, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
				if req.TaskID == "t1" {
					cancel()
					return workflow.ModelCallResult{}, context.Canceled
				}
				return workflow.ModelCallResult{MediaType: "text/plain", Payload: []byte("should not run")}, nil
			},
		}
		run := newBaseRun("run-cancel", "proj-1", "Cancel test", nil, now)
		plan := workflow.PlanRevision{
			SchemaVersion: workflow.SchemaVersion,
			ID:            "p1",
			RunID:         run.ID,
			Revision:      1,
			CreatedAt:     now,
			Tasks: []workflow.TaskSpec{
				{ID: "t1", Name: "T1", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "o1", MediaType: "text/plain"}},
				{ID: "t2", Name: "T2", Kind: workflow.TaskKindGenerate, Dependencies: []string{"t1"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "o2", MediaType: "text/plain"}},
			},
		}
		_, _, _ = st.CreateRun(ctx, run, &plan)
		exec, _ := engine.NewExecutor(engine.ExecutorConfig{Store: st, Models: models, Clock: fixedClock{now}})
		finalRun, err := exec.ExecuteRun(cancelCtx, nil, "proj-1", run.ID)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if finalRun.Status != workflow.RunStatusCanceled {
			t.Fatalf("expected canceled run status, got %s", finalRun.Status)
		}
		if len(models.order) != 1 || models.order[0] != "t1" {
			t.Fatalf("expected t2 not to run after cancellation, order=%v", models.order)
		}
	})
}

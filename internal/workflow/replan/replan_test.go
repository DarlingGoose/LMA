package replan_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/replan"
	"github.com/DarlingGoose/lma/internal/workflow/store"
)

func setupReplanFixture(t *testing.T) (*store.MemoryStore, *capability.Registry, workflow.Run, workflow.PlanRevision) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 19, 0, 0, 0, time.UTC)
	st := store.NewMemoryStore()
	reg := capability.NewRegistry(capability.RegistryOptions{})
	_ = capability.RegisterPureFunc(reg, capability.NewFilesReadDescriptor("conn-1", "proj-1"), func(_ context.Context, _ map[string]any, _ map[string][]byte) (string, []byte, error) {
		return "text/plain", []byte("extra context"), nil
	})

	pol, _ := reliability.PresetPolicy(reliability.ModeFast)
	deliverables := []workflow.DeliverableSpec{
		{Name: "report.md", Required: true, MediaType: "text/markdown", SourceTaskID: "write_report", OutputName: "doc"},
	}
	run := workflow.Run{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               "run-replan-1",
		Status:           workflow.RunStatusRunning,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		Scope: workflow.Scope{
			ProjectID:     "proj-1",
			PrincipalID:   "user-1",
			PrincipalKind: workflow.PrincipalBrowser,
			StorageMode:   workflow.StorageModeHosted,
		},
		Snapshot: workflow.RunSnapshot{
			Objective:         "Produce report.md from project files",
			Deliverables:      deliverables,
			ReliabilityPolicy: pol,
			Budget:            workflow.DefaultBudget(),
			CreatedAt:         now,
		},
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	plan := workflow.PlanRevision{
		SchemaVersion: workflow.SchemaVersion,
		ID:            "plan-1",
		RunID:         run.ID,
		Revision:      1,
		CreatedAt:     now,
		Deliverables:  deliverables,
		Tasks: []workflow.TaskSpec{
			{ID: "inspect", Name: "Inspect", Kind: workflow.TaskKindTool, Capability: &workflow.CapabilityRequirement{CapabilityID: "lma.files.read.conn-1", EffectClass: workflow.EffectReadOnly, Required: true}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "files", MediaType: "application/json"}},
			{ID: "write_report", Name: "Write report", Kind: workflow.TaskKindGenerate, Dependencies: []string{"inspect"}, RetryClass: workflow.RetryNone, Inputs: []workflow.InputRef{{Name: "files", Kind: workflow.InputRefUpstreamOutput, TaskID: "inspect", OutputName: "files"}}, ExpectedOutput: workflow.OutputBounds{OutputName: "doc", MediaType: "text/markdown"}},
		},
	}
	created, _, err := st.CreateRun(ctx, run, &plan)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return st, reg, created, plan
}

func TestDiscoveredDependencyAddsReadOnlyTaskAndNoProgressStopsDuplicates(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 19, 5, 0, 0, time.UTC)
	st, reg, run, plan := setupReplanFixture(t)
	hist := replan.NewHistory()

	states := map[string]workflow.TaskState{
		"inspect":      {TaskID: "inspect", Status: workflow.TaskStatusAccepted, AcceptedAttemptID: "att-1"},
		"write_report": {TaskID: "write_report", Status: workflow.TaskStatusPending},
	}

	proposal := replan.RevisionProposal{
		BaseRevision: 1,
		Trigger:      replan.TriggerDiscoveredDependency,
		Reason:       "inspect discovered missing schema.json dependency; add read-only fetch before write_report",
		EvidenceRefs: []string{"run-replan-1:inspect:att-1:ev-1"},
		AddTasks: []workflow.TaskSpec{
			{
				ID:           "read_schema",
				Name:         "Read schema.json",
				Kind:         workflow.TaskKindTool,
				Dependencies: []string{"inspect"},
				Capability:   &workflow.CapabilityRequirement{CapabilityID: "lma.files.read.conn-1", EffectClass: workflow.EffectReadOnly, Required: true},
				RetryClass:   workflow.RetryNone,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "schema",
					MediaType:  "application/json",
				},
			},
		},
		ReplacePendingTasks: []workflow.TaskSpec{
			{
				ID:           "write_report",
				Name:         "Write report with schema",
				Kind:         workflow.TaskKindGenerate,
				Dependencies: []string{"inspect", "read_schema"},
				Inputs: []workflow.InputRef{
					{Name: "files", Kind: workflow.InputRefUpstreamOutput, TaskID: "inspect", OutputName: "files"},
					{Name: "schema", Kind: workflow.InputRefUpstreamOutput, TaskID: "read_schema", OutputName: "schema"},
				},
				RetryClass:     workflow.RetryNone,
				ExpectedOutput: workflow.OutputBounds{OutputName: "doc", MediaType: "text/markdown"},
			},
		},
	}

	nextRun, nextPlan, audit, err := replan.ApplyRevision(ctx, nil, st, reg, run, plan, states, proposal, replan.DefaultReplanPolicy(), hist, now)
	if err != nil {
		t.Fatalf("ApplyRevision: %v", err)
	}
	if nextPlan.Revision != 2 || nextRun.ActivePlanRevision != 2 || len(nextPlan.Tasks) != 3 {
		t.Fatalf("expected revision 2 with 3 tasks, got rev=%d active=%d tasks=%d", nextPlan.Revision, nextRun.ActivePlanRevision, len(nextPlan.Tasks))
	}
	if audit.ProposalFingerprint == "" || audit.Reason != proposal.Reason {
		t.Fatalf("unexpected audit entry: %+v", audit)
	}

	// Repeated identical proposal (even with updated BaseRevision=2) stops with no_progress.
	dup := proposal
	dup.BaseRevision = 2
	_, _, _, err = replan.ApplyRevision(ctx, nil, st, reg, nextRun, nextPlan, states, dup, replan.DefaultReplanPolicy(), hist, now.Add(time.Second))
	if workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("expected conflict/no_progress for repeated identical proposal, got %v", err)
	}
}

func TestReplanRejectsImmutableViolationsCyclesScopeDeliverableAndExhaustion(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 19, 5, 0, 0, time.UTC)
	st, reg, run, plan := setupReplanFixture(t)
	states := map[string]workflow.TaskState{
		"inspect":      {TaskID: "inspect", Status: workflow.TaskStatusAccepted},
		"write_report": {TaskID: "write_report", Status: workflow.TaskStatusPending},
	}

	t.Run("rejects_stale_revision", func(t *testing.T) {
		_, _, _, err := replan.ApplyRevision(ctx, nil, st, reg, run, plan, states, replan.RevisionProposal{
			BaseRevision: 99, Trigger: replan.TriggerMissingSource, Reason: "stale",
		}, replan.DefaultReplanPolicy(), replan.NewHistory(), now)
		if workflow.CodeOf(err) != workflow.ErrCodeConflict {
			t.Fatalf("expected conflict, got %v", err)
		}
	})

	t.Run("rejects_edit_of_accepted_node", func(t *testing.T) {
		_, _, _, err := replan.ApplyRevision(ctx, nil, st, reg, run, plan, states, replan.RevisionProposal{
			BaseRevision:        1,
			Trigger:             replan.TriggerFailedValidation,
			Reason:              "try to rewrite accepted inspect",
			ReplacePendingTasks: []workflow.TaskSpec{plan.Tasks[0]},
		}, replan.DefaultReplanPolicy(), replan.NewHistory(), now)
		if workflow.CodeOf(err) != workflow.ErrCodeInvalidTransition {
			t.Fatalf("expected invalid_transition when editing accepted node, got %v", err)
		}
	})

	t.Run("rejects_rerun_of_unknown_effect_node", func(t *testing.T) {
		unkStates := map[string]workflow.TaskState{
			"inspect":      {TaskID: "inspect", Status: workflow.TaskStatusAccepted},
			"write_report": {TaskID: "write_report", Status: workflow.TaskStatusUnknownEffect},
		}
		_, _, _, err := replan.ApplyRevision(ctx, nil, st, reg, run, plan, unkStates, replan.RevisionProposal{
			BaseRevision:        1,
			Trigger:             replan.TriggerFailedValidation,
			Reason:              "try to replace unknown_effect task",
			ReplacePendingTasks: []workflow.TaskSpec{plan.Tasks[1]},
		}, replan.DefaultReplanPolicy(), replan.NewHistory(), now)
		if workflow.CodeOf(err) != workflow.ErrCodeUnknownEffect {
			t.Fatalf("expected unknown_effect rejection, got %v", err)
		}
	})

	t.Run("rejects_cycle", func(t *testing.T) {
		_, _, _, err := replan.ApplyRevision(ctx, nil, st, reg, run, plan, states, replan.RevisionProposal{
			BaseRevision: 1,
			Trigger:      replan.TriggerDiscoveredDependency,
			Reason:       "introduce cycle",
			AddTasks: []workflow.TaskSpec{
				{ID: "loop_a", Name: "A", Kind: workflow.TaskKindGenerate, Dependencies: []string{"loop_b"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "a", MediaType: "text/plain"}},
				{ID: "loop_b", Name: "B", Kind: workflow.TaskKindGenerate, Dependencies: []string{"loop_a"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "b", MediaType: "text/plain"}},
			},
		}, replan.DefaultReplanPolicy(), replan.NewHistory(), now)
		if workflow.CodeOf(err) != workflow.ErrCodeCycleDetected {
			t.Fatalf("expected cycle_detected, got %v", err)
		}
	})

	t.Run("rejects_widening_cross_project_scope", func(t *testing.T) {
		_, _, _, err := replan.ApplyRevision(ctx, nil, st, reg, run, plan, states, replan.RevisionProposal{
			BaseRevision: 1,
			Trigger:      replan.TriggerMissingSource,
			Reason:       "pull from other project",
			AddTasks: []workflow.TaskSpec{
				{
					ID:         "cross_proj",
					Name:       "Cross project",
					Kind:       workflow.TaskKindGenerate,
					RetryClass: workflow.RetryNone,
					Inputs: []workflow.InputRef{
						{Name: "other", Kind: workflow.InputRefExistingResource, ProjectID: "proj-OTHER", ResourceID: "secret-1"},
					},
					ExpectedOutput: workflow.OutputBounds{OutputName: "x", MediaType: "text/plain"},
				},
			},
		}, replan.DefaultReplanPolicy(), replan.NewHistory(), now)
		if workflow.CodeOf(err) != workflow.ErrCodeCrossProjectRef {
			t.Fatalf("expected cross_project_ref, got %v", err)
		}
	})

	t.Run("rejects_changed_or_dropped_required_deliverable", func(t *testing.T) {
		_, _, _, err := replan.ApplyRevision(ctx, nil, st, reg, run, plan, states, replan.RevisionProposal{
			BaseRevision: 1,
			Trigger:      replan.TriggerUnavailableCapability,
			Reason:       "downgrade required deliverable",
			Deliverables: []workflow.DeliverableSpec{
				{Name: "report.md", Required: false, MediaType: "text/markdown", SourceTaskID: "write_report", OutputName: "doc"},
			},
		}, replan.DefaultReplanPolicy(), replan.NewHistory(), now)
		if workflow.CodeOf(err) != workflow.ErrCodePlanInvalid {
			t.Fatalf("expected plan_invalid when downgrading required deliverable, got %v", err)
		}
	})

	t.Run("rejects_permanent_auth_denial_and_revision_budget_exhaustion", func(t *testing.T) {
		_, _, _, err := replan.ApplyRevision(ctx, nil, st, reg, run, plan, states, replan.RevisionProposal{
			BaseRevision:     1,
			Trigger:          replan.TriggerUnavailableCapability,
			TriggerErrorCode: workflow.ErrCodeForbidden,
			Reason:           "retry forbidden resource",
		}, replan.DefaultReplanPolicy(), replan.NewHistory(), now)
		if workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden for permanent auth denial, got %v", err)
		}

		// Exhaust revision budget (plan is already at revision 4 with MaxRevisions=3).
		exhaustedPlan := plan
		exhaustedPlan.Revision = 4
		_, _, _, err = replan.ApplyRevision(ctx, nil, st, reg, run, exhaustedPlan, states, replan.RevisionProposal{
			BaseRevision: 4,
			Trigger:      replan.TriggerMissingSource,
			Reason:       "one too many",
		}, replan.ReplanPolicy{MaxRevisions: 3}, replan.NewHistory(), now)
		if workflow.CodeOf(err) != workflow.ErrCodeBudgetExhausted {
			t.Fatalf("expected budget_exhausted when revision budget exhausted, got %v", err)
		}
	})
}

func TestRecoveryDecisionConditionalPredicatesAndBoundedLoopExpansion(t *testing.T) {
	// 1. DecideRecoveryAction distinguishes targeted repair vs replan vs unknown_effect vs auth denied.
	genTask := workflow.TaskSpec{ID: "g1", Kind: workflow.TaskKindGenerate}
	mutTask := workflow.TaskSpec{ID: "m1", Kind: workflow.TaskKindTool, Capability: &workflow.CapabilityRequirement{CapabilityID: "ext.write", EffectClass: workflow.EffectExternalMutation}}

	if got := replan.DecideRecoveryAction(genTask, workflow.TaskState{Status: workflow.TaskStatusFailed}, workflow.ErrCodeValidationFailed, nil); got != replan.ActionTargetedRepair {
		t.Fatalf("expected targeted_repair for local validation failure, got %s", got)
	}
	if got := replan.DecideRecoveryAction(genTask, workflow.TaskState{Status: workflow.TaskStatusFailed}, workflow.ErrCodeCapabilityNotFound, nil); got != replan.ActionReplan {
		t.Fatalf("expected replan for missing capability, got %s", got)
	}
	if got := replan.DecideRecoveryAction(mutTask, workflow.TaskState{Status: workflow.TaskStatusUnknownEffect}, workflow.ErrCodeUnknownEffect, nil); got != replan.ActionBlockUnknownEffect {
		t.Fatalf("expected block_unknown_effect for uncertain mutation, got %s", got)
	}
	if got := replan.DecideRecoveryAction(genTask, workflow.TaskState{Status: workflow.TaskStatusFailed}, workflow.ErrCodeForbidden, nil); got != replan.ActionStopAuthDenied {
		t.Fatalf("expected stop_auth_denied for forbidden error, got %s", got)
	}

	// 2. Declarative conditional predicates over typed accepted outputs (no eval).
	outputs := map[string][]byte{
		"scan": []byte(`{"risk_score": 8, "tags": ["security", "api"], "status": "needs_review"}`),
	}
	cond := replan.ConditionExpr{
		Op: replan.OpAll,
		Children: []replan.ConditionExpr{
			{Op: replan.OpGt, Input: "scan", Path: "risk_score", Value: json.RawMessage(`5`)},
			{Op: replan.OpContains, Input: "scan", Path: "tags", Value: json.RawMessage(`"security"`)},
			{Op: replan.OpEq, Input: "scan", Path: "status", Value: json.RawMessage(`"needs_review"`)},
		},
	}
	matched, err := replan.EvaluateCondition(cond, outputs)
	if err != nil || !matched {
		t.Fatalf("expected condition to match, got matched=%v err=%v", matched, err)
	}
	if _, err := replan.EvaluateCondition(replan.ConditionExpr{Op: "eval_js"}, outputs); workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
		t.Fatalf("expected unknown operator to fail closed, got %v", err)
	}

	// 3. Bounded loop expansion produces acyclic nodes and enforces maxIterations.
	base := workflow.TaskSpec{ID: "refine", Name: "Refine draft", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "draft", MediaType: "text/markdown"}}
	n1, err := replan.ExpandBoundedLoop(base, 1, 2, "seed")
	if err != nil || n1.ID != "refine_iter_1" {
		t.Fatalf("ExpandBoundedLoop iter 1: %+v, %v", n1, err)
	}
	n2, err := replan.ExpandBoundedLoop(base, 2, 2, n1.ID)
	if err != nil || n2.ID != "refine_iter_2" || len(n2.Dependencies) != 1 || n2.Dependencies[0] != "refine_iter_1" {
		t.Fatalf("ExpandBoundedLoop iter 2: %+v, %v", n2, err)
	}
	if _, err := replan.ExpandBoundedLoop(base, 3, 2, n2.ID); workflow.CodeOf(err) != workflow.ErrCodeBudgetExhausted {
		t.Fatalf("expected budget_exhausted on iteration 3 > max 2, got %v", err)
	}
}

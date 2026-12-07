package wreliability_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workflow/wcontext"
	"github.com/DarlingGoose/lma/internal/workflow/wreliability"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

type fakeAuth struct {
	allowCross bool
}

func (a fakeAuth) ActorID() string        { return "user-1" }
func (a fakeAuth) ScopeID() string        { return "proj-1" }
func (a fakeAuth) AllowCrossDevice() bool { return a.allowCross }
func (a fakeAuth) Opaque() any            { return a }

type countingModelExec struct {
	calls atomic.Int32
	reply string
}

func (c *countingModelExec) Execute(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
	c.calls.Add(1)
	if req.AllowTools {
		return reliability.ModelResponse{}, reliability.NewError(reliability.ErrCodeInvalidConfig, "repair/verifier must not enable tools")
	}
	content := c.reply
	if content == "" {
		content = `{"verdict":"supported","summary":"verified","findings":[]}`
	}
	return reliability.ModelResponse{
		Content:      content,
		Model:        req.Target,
		InputTokens:  120,
		OutputTokens: 60,
	}, nil
}

type fixedResolver struct {
	model       reliability.ModelRef
	independent bool
	err         error
}

func (r fixedResolver) Resolve(_ context.Context, _ reliability.AuthContext, req reliability.ModelResolveRequest) (reliability.ResolvedModel, error) {
	if r.err != nil {
		return reliability.ResolvedModel{}, r.err
	}
	if req.RequireIndependent && !r.independent {
		return reliability.ResolvedModel{}, reliability.NewError(reliability.ErrCodeModelUnavailable, "no independent verifier available")
	}
	return reliability.ResolvedModel{
		Model:       r.model,
		Independent: r.independent,
	}, nil
}

func makeRun(mode reliability.Mode) workflow.Run {
	pol, _ := reliability.PresetPolicy(mode)
	return workflow.Run{
		SchemaVersion: workflow.SchemaVersion,
		ID:            "run-rel-1",
		Scope: workflow.Scope{
			ProjectID:     "proj-1",
			PrincipalID:   "user-1",
			PrincipalKind: workflow.PrincipalBrowser,
			StorageMode:   workflow.StorageModeHosted,
		},
		Snapshot: workflow.RunSnapshot{
			Objective:         "Produce verified JSON summary",
			ReliabilityPolicy: pol,
			Budget:            workflow.DefaultBudget(),
		},
	}
}

func TestModeMatrixOffFastBalancedStrictAndPolicyPrecedence(t *testing.T) {
	ctx := context.Background()
	reg, err := wreliability.NewWorkflowValidatorRegistry()
	if err != nil {
		t.Fatalf("NewWorkflowValidatorRegistry: %v", err)
	}

	t.Run("off_mode_bypasses_without_claiming_verified_and_zero_model_calls", func(t *testing.T) {
		exec := &countingModelExec{}
		eng, _ := reliability.NewEngine(reg, reliability.WithExecutor(exec))
		adapter, _ := wreliability.NewStageReliabilityAdapter(wreliability.StageAdapterConfig{Engine: eng})

		res, err := adapter.ValidateStage(ctx, fakeAuth{}, workflow.StageValidationRequest{
			Run:     makeRun(reliability.ModeOff),
			Task:    workflow.TaskSpec{ID: "t1", ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
			Attempt: workflow.TaskAttempt{ID: "att-1"},
			Payload: []byte("hello"),
		})
		if err != nil {
			t.Fatalf("ValidateStage: %v", err)
		}
		if res.Status != workflow.ValidationStatusBypassed || exec.calls.Load() != 0 {
			t.Fatalf("expected bypassed with 0 model calls, got status=%s calls=%d", res.Status, exec.calls.Load())
		}
	})

	t.Run("fast_mode_zero_model_calls_rejects_bad_schema_and_fabricated_evidence_id", func(t *testing.T) {
		exec := &countingModelExec{}
		eng, _ := reliability.NewEngine(reg, reliability.WithExecutor(exec))
		evStore := wcontext.NewRunEvidenceStore("run-rel-1", "proj-1", reliability.DefaultEvidenceLimits(), nil)
		_, _ = evStore.AddEvidence("t0", "att-0", reliability.EvidenceInput{
			Kind:             reliability.EvidenceKindFile,
			Origin:           reliability.OriginTool,
			SourcePath:       "README.md",
			RetrievedContent: "Actual verified repository content.",
		}, "v1", 0)

		adapter, _ := wreliability.NewStageReliabilityAdapter(wreliability.StageAdapterConfig{
			Engine:        eng,
			EvidenceStore: evStore,
		})

		// 1. Invalid JSON schema rejected with 0 model calls.
		badSchemaRes, err := adapter.ValidateStage(ctx, fakeAuth{}, workflow.StageValidationRequest{
			Run: makeRun(reliability.ModeFast),
			Task: workflow.TaskSpec{
				ID: "t1",
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "data",
					MediaType:  "application/json",
					Schema:     json.RawMessage(`{"type":"object","required":["answer"],"properties":{"answer":{"type":"string"}}}`),
				},
			},
			Attempt: workflow.TaskAttempt{ID: "att-1"},
			Payload: []byte(`{"wrong":123}`),
		})
		if err != nil {
			t.Fatalf("ValidateStage bad schema: %v", err)
		}
		if badSchemaRes.Accepted {
			t.Fatalf("expected bad schema to be rejected in Fast mode")
		}
		if exec.calls.Load() != 0 {
			t.Fatalf("Fast mode must add ZERO model calls, got %d", exec.calls.Load())
		}

		// 2. Fabricated evidence citation [ev-999] rejected with 0 model calls.
		fabRes, err := adapter.ValidateStage(ctx, fakeAuth{}, workflow.StageValidationRequest{
			Run:     makeRun(reliability.ModeFast),
			Task:    workflow.TaskSpec{ID: "t2", ExpectedOutput: workflow.OutputBounds{OutputName: "doc", MediaType: "text/markdown"}},
			Attempt: workflow.TaskAttempt{ID: "att-2"},
			Payload: []byte("According to [ev-999], the build passed."),
		})
		if err != nil {
			t.Fatalf("ValidateStage fabricated ref: %v", err)
		}
		if fabRes.Accepted {
			t.Fatalf("expected fabricated evidence ID [ev-999] to be rejected")
		}
		if exec.calls.Load() != 0 {
			t.Fatalf("Fast mode must add ZERO model calls, got %d", exec.calls.Load())
		}
	})

	t.Run("strict_mode_blocks_when_independent_verifier_missing_and_no_stage_downgrade", func(t *testing.T) {
		exec := &countingModelExec{}
		resolver := fixedResolver{model: reliability.ModelRef{Model: "qwen2.5:7b", ConnectorID: "conn-1"}, independent: false}
		eng, _ := reliability.NewEngine(reg, reliability.WithExecutor(exec), reliability.WithResolver(resolver))
		adapter, _ := wreliability.NewStageReliabilityAdapter(wreliability.StageAdapterConfig{Engine: eng})

		// Stage trying to weaken Strict -> Fast must fail closed.
		fastMode := reliability.ModeFast
		_, err := wreliability.ResolveEffectivePolicy(
			makeRun(reliability.ModeStrict).Snapshot.ReliabilityPolicy,
			workflow.ValidationRequirement{PolicyOverride: &reliability.PolicyOverride{Mode: &fastMode}},
			nil,
			false,
		)
		if workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden when stage attempts to weaken run policy, got %v", err)
		}

		// Strict with unavailable independent verifier must NOT accept.
		res, err := adapter.ValidateStage(ctx, fakeAuth{}, workflow.StageValidationRequest{
			Run:     makeRun(reliability.ModeStrict),
			Task:    workflow.TaskSpec{ID: "t1", ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
			Attempt: workflow.TaskAttempt{ID: "att-1", RouteAudit: &workflow.RouteAudit{Model: "qwen2.5:7b", ConnectorID: "conn-1"}},
			Payload: []byte("Claim without independent verifier."),
		})
		if err != nil {
			t.Fatalf("ValidateStage strict: %v", err)
		}
		if res.Accepted {
			t.Fatalf("Strict mode must NOT accept when independent verifier is unavailable")
		}
	})

	t.Run("shared_budget_exhaustion_blocks_balanced_validator_and_canceled_stage_never_accepted", func(t *testing.T) {
		exec := &countingModelExec{}
		resolver := fixedResolver{model: reliability.ModelRef{Model: "llama3.1:8b", ConnectorID: "conn-1"}, independent: true}
		eng, _ := reliability.NewEngine(reg, reliability.WithExecutor(exec), reliability.WithResolver(resolver))
		budget := wscheduler.NewMemoryBudgetAccountant()
		tight := workflow.DefaultBudget()
		tight.MaxModelCalls = 1
		budget.RegisterRun("run-rel-1", tight)
		// Consume the 1 allowed model call upfront.
		r1, _ := budget.Reserve(ctx, "run-rel-1", "gen", 512, 1, 0)
		_ = budget.Reconcile(ctx, r1, wscheduler.ActualUsage{Tokens: 512, ModelCall: 1})

		adapter, _ := wreliability.NewStageReliabilityAdapter(wreliability.StageAdapterConfig{
			Engine: eng,
			Budget: budget,
		})
		res, err := adapter.ValidateStage(ctx, fakeAuth{}, workflow.StageValidationRequest{
			Run:     makeRun(reliability.ModeBalanced),
			Task:    workflow.TaskSpec{ID: "t1", ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
			Attempt: workflow.TaskAttempt{ID: "att-1"},
			Payload: []byte("candidate"),
		})
		if workflow.CodeOf(err) != workflow.ErrCodeBudgetExhausted || res.Accepted {
			t.Fatalf("expected budget_exhausted and Accepted=false, got err=%v res=%+v", err, res)
		}

		// Canceled context must never verify.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		cres, cerr := adapter.ValidateStage(cctx, fakeAuth{}, workflow.StageValidationRequest{
			Run:     makeRun(reliability.ModeFast),
			Task:    workflow.TaskSpec{ID: "t1", ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
			Attempt: workflow.TaskAttempt{ID: "att-1"},
			Payload: []byte("candidate"),
		})
		if cerr == nil || cres.Accepted {
			t.Fatalf("canceled validation must never accept")
		}
	})
}

func TestFinalDeliverableManifestVerification(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	st := store.NewMemoryStore()

	plan := workflow.PlanRevision{
		SchemaVersion: workflow.SchemaVersion,
		ID:            "p1",
		RunID:         "run-final",
		Revision:      1,
		CreatedAt:     now,
		Tasks: []workflow.TaskSpec{
			{ID: "t1", Name: "Write report", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "doc", MediaType: "text/markdown"}},
		},
		Deliverables: []workflow.DeliverableSpec{
			{Name: "report.md", Required: true, MediaType: "text/markdown", SourceTaskID: "t1", OutputName: "doc"},
		},
	}
	run := makeRun(reliability.ModeFast)
	run.ID = "run-final"
	run.Status = workflow.RunStatusCreated
	run.ValidationStatus = workflow.ValidationStatusNotRun
	run.SourceCoverage = workflow.SourceCoverageUnknown
	run.Version = 1
	run.CreatedAt = now
	run.UpdatedAt = now
	if _, _, err := st.CreateRun(ctx, run, &plan); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	att, err := st.LeaseTaskAttempt(ctx, "proj-1", "run-final", "t1", 1, "w1", "att-1", now)
	if err != nil {
		t.Fatalf("LeaseTaskAttempt: %v", err)
	}
	att, _ = st.UpdateAttemptStatus(ctx, "proj-1", "run-final", att.ID, att.LeaseEpoch, workflow.AttemptStatusRunning, workflow.TaskStatusRunning, "", "", now)
	att, _ = st.UpdateAttemptStatus(ctx, "proj-1", "run-final", att.ID, att.LeaseEpoch, workflow.AttemptStatusValidating, workflow.TaskStatusValidating, "", "", now)

	content := []byte("# Final Report\nVerified content.")
	hash := workflow.ComputeBytesHash(content)
	rec, err := st.StagePayload(ctx, workflow.PayloadRecord{
		PayloadID:   "pay-1",
		RunID:       "run-final",
		ProjectID:   "proj-1",
		TaskID:      "t1",
		AttemptID:   att.ID,
		MediaType:   "text/markdown",
		ContentHash: hash,
		ByteSize:    int64(len(content)),
		CreatedAt:   now,
	}, content)
	if err != nil {
		t.Fatalf("StagePayload: %v", err)
	}
	att.Status = workflow.AttemptStatusAccepted
	att.ValidationStatus = workflow.ValidationStatusPassed
	att.SourceCoverage = workflow.SourceCoverageUnknown
	att.Output = &workflow.OutputRef{
		Name:        "doc",
		TaskID:      "t1",
		AttemptID:   att.ID,
		PayloadID:   rec.PayloadID,
		ContentHash: hash,
		MediaType:   "text/markdown",
		ByteSize:    int64(len(content)),
		Published:   true,
		CommittedAt: now,
	}
	if _, err := st.CommitAttemptAcceptance(ctx, "proj-1", att, nil); err != nil {
		t.Fatalf("CommitAttemptAcceptance: %v", err)
	}

	run.DeliverableOutputs = map[string]workflow.OutputRef{
		"report.md": *att.Output,
	}

	// Exact match passes with disclaimer.
	rep, err := wreliability.ValidateFinalDeliverables(ctx, st, run, plan, now)
	if err != nil {
		t.Fatalf("ValidateFinalDeliverables: %v", err)
	}
	if !rep.Passed || !strings.Contains(rep.Disclaimer, "not factual certainty") {
		t.Fatalf("expected passing final report with disclaimer, got %+v", rep)
	}

	// Tampered hash fails closed.
	run.DeliverableOutputs["report.md"] = workflow.OutputRef{
		Name:        "doc",
		TaskID:      "t1",
		AttemptID:   "att-1",
		PayloadID:   rec.PayloadID,
		ContentHash: "0000000000000000000000000000000000000000000000000000000000000000",
		MediaType:   "text/markdown",
		ByteSize:    int64(len(content)),
		Published:   true,
	}
	badRep, err := wreliability.ValidateFinalDeliverables(ctx, st, run, plan, now)
	if err != nil {
		t.Fatalf("ValidateFinalDeliverables bad hash: %v", err)
	}
	if badRep.Passed || len(badRep.MismatchedHashes) != 1 {
		t.Fatalf("expected tampered deliverable hash to fail, got %+v", badRep)
	}
}

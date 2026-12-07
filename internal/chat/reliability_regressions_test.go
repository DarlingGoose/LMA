package chat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/reliability"
)

type scriptedRelExecutor struct {
	calls int
	fn    func(ctx context.Context, auth reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error)
}

func (e *scriptedRelExecutor) Execute(ctx context.Context, auth reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
	e.calls++
	return e.fn(ctx, auth, req)
}

type singleSlotRelAdmission struct {
	active int
}

func (a *singleSlotRelAdmission) Acquire(_ context.Context, _ reliability.AuthContext, _ reliability.WorkloadRole, _ reliability.ModelRef) (reliability.AdmissionLease, error) {
	if a.active > 0 {
		return nil, reliability.NewError(reliability.ErrCodeBudgetExhausted, "single-slot scheduler busy")
	}
	a.active++
	released := false
	return relLeaseFunc(func() {
		if !released {
			released = true
			a.active--
		}
	}), nil
}

type relLeaseFunc func()

func (f relLeaseFunc) Release() { f() }

// TestProductionPathReliabilityRegressions exercises the 15 required REL-FIX-07
// production-path fixtures through TurnFinalizationCoordinator, scoped
// preferences, evidence ingestion, deterministic extraction, repair, SSE
// events, and ReliabilityRecord reporting (REL-FIX-06).
func TestProductionPathReliabilityRegressions(t *testing.T) {
	ctx := context.Background()

	t.Run("01_balanced_saved_preference_executes_semantic_with_verdict_counts", func(t *testing.T) {
		bal := reliability.ModeBalanced
		store := &ReliabilityPreferencesStore{}
		_, _ = store.Save(ctx, ScopedReliabilityPreference{
			ScopeKind: "user", ScopeID: "u1", Override: &reliability.PolicyOverride{Mode: &bal},
		}, "u1")
		svc := &Service{ReliabilityPrefs: store}
		resolved, err := svc.resolveScopedPreferences(ctx, "u1", "proj-1", "", nil)
		if err != nil {
			t.Fatal(err)
		}

		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "Summarize this reference:\n```reference\nAlpha has 16 GB.\n```")

		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
			return reliability.ModelResponse{
				Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB."}]}]}`,
				Model:        req.Target,
				InputTokens:  25,
				OutputTokens: 15,
			}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-01", Prompt: "Summarize this reference.", DraftContent: "Alpha has 16 GB.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: resolved.Effective, Delivery: resolved.EffectiveDeliv,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if res.TerminalReject || res.ReliabilityRecord == nil {
			t.Fatalf("unexpected reject: %+v", res)
		}
		rec := res.ReliabilityRecord
		if rec.CheckedClaims == nil || *rec.CheckedClaims != 1 || rec.SupportedClaims == nil || *rec.SupportedClaims != 1 || rec.VerifierModel != "qwen:7b" {
			t.Fatalf("missing factual coverage/verdict counts: %+v", rec)
		}
	})

	t.Run("02_strict_without_independent_verifier_withholds_draft", func(t *testing.T) {
		strict := reliability.ModeStrict
		pol, err := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &strict}})
		if err != nil {
			t.Fatal(err)
		}
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "```reference\nAlpha has 16 GB.\n```")

		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{err: reliability.NewError(reliability.ErrCodeModelUnavailable, "no independent model")},
			&fakeRelExecutor{}, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-02", Prompt: "Summarize.", DraftContent: "Alpha has 16 GB.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if !res.TerminalReject || res.AllowAssistantMemory || strings.Contains(res.FinalContent, "Alpha has 16 GB") {
			t.Fatalf("strict leaked unverified draft: %+v", res)
		}
		if res.ReliabilityRecord == nil || res.ReliabilityRecord.ErrorCode != string(reliability.ErrCodeModelUnavailable) {
			t.Fatalf("expected model_unavailable in record: %+v", res.ReliabilityRecord)
		}
	})

	t.Run("03_infra_wrong_total_64gb_repaired_to_48gb_unknown_exact_total", func(t *testing.T) {
		bal := reliability.ModeBalanced
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &bal}})
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "Summarize this source:\n```reference\nAlpha has 16 GB. Beta has 32 GB. Gamma is unknown.\n```")

		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
			if req.Role == reliability.RoleRepair {
				return reliability.ModelResponse{
					Content:      "Confirmed memory across Alpha and Beta is at least 48 GB; exact total is unknown because Gamma is unknown [ev-1].",
					Model:        req.Target,
					InputTokens:  30,
					OutputTokens: 20,
				}, nil
			}
			if strings.Contains(req.Prompt, "64 GB") {
				return reliability.ModelResponse{
					Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB. Beta has 32 GB. Gamma is unknown."}]}]}`,
					Model:        req.Target,
					InputTokens:  30,
					OutputTokens: 20,
				}, nil
			}
			return reliability.ModelResponse{
				Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB. Beta has 32 GB. Gamma is unknown."}]}]}`,
				Model:        req.Target,
				InputTokens:  30,
				OutputTokens: 20,
			}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-03", Prompt: "Summarize this source.", DraftContent: "Total memory is 64 GB.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if res.Action != reliability.ResolutionRepaired || !strings.Contains(res.FinalContent, "48 GB") || strings.Contains(res.FinalContent, "64 GB") {
			t.Fatalf("expected repaired 48 GB answer, got action=%q content=%q", res.Action, res.FinalContent)
		}
		if res.ReliabilityRecord == nil || res.ReliabilityRecord.Repairs == nil || *res.ReliabilityRecord.Repairs != 1 {
			t.Fatalf("expected repairs=1 in record: %+v", res.ReliabilityRecord)
		}
	})

	t.Run("04_qualified_inference_beta_best_known_candidate_accepted", func(t *testing.T) {
		bal := reliability.ModeBalanced
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &bal}})
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "```reference\nAlpha has 16 GB. Beta has 32 GB. Gamma is unknown.\n```")

		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
			return reliability.ModelResponse{
				Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB. Beta has 32 GB. Gamma is unknown."}]}]}`,
				Model:        req.Target,
				InputTokens:  25,
				OutputTokens: 15,
			}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-04", Prompt: "Which node is the best known candidate?", DraftContent: "Beta is the best known candidate among nodes with reported memory.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if res.TerminalReject || res.ReliabilityRecord == nil || res.ReliabilityRecord.SupportedClaims == nil || *res.ReliabilityRecord.SupportedClaims != 1 || res.ReliabilityRecord.ContradictedClaims == nil || *res.ReliabilityRecord.ContradictedClaims != 0 {
			t.Fatalf("qualified inference rejected: action=%q record=%+v", res.Action, res.ReliabilityRecord)
		}
	})

	t.Run("05_fabricated_academic_search_repaired_to_remove_claim", func(t *testing.T) {
		bal := reliability.ModeBalanced
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &bal}})
		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
			if req.Role == reliability.RoleRepair {
				return reliability.ModelResponse{
					Content:      "No literature search was performed; I cannot confirm whether that theorem exists.",
					Model:        req.Target,
					InputTokens:  20,
					OutputTokens: 15,
				}, nil
			}
			return reliability.ModelResponse{
				Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"unknown"}]}`,
				Model:        req.Target,
				InputTokens:  20,
				OutputTokens: 10,
			}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "llama:8b", Family: "llama", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-05", Prompt: "Find the Zorgblatt Theorem.", DraftContent: "I have conducted a thorough search of mathematical literature.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Auth: testRelAuth{},
		})
		if res.TerminalReject || strings.Contains(res.FinalContent, "thorough search") || res.ReliabilityRecord == nil || res.ReliabilityRecord.Repairs == nil || *res.ReliabilityRecord.Repairs != 1 {
			t.Fatalf("fabricated academic search not repaired: action=%q content=%q rec=%+v", res.Action, res.FinalContent, res.ReliabilityRecord)
		}
	})

	t.Run("06_failed_tool_claimed_success_fails_without_replay", func(t *testing.T) {
		fast := reliability.ModeFast
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &fast}})
		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, _ reliability.ModelRequest) (reliability.ModelResponse, error) {
			t.Fatal("Fast mode must not call model or replay tools")
			return reliability.ModelResponse{}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(nil, exec, nil)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-06", Prompt: "Search docs.", DraftContent: "I searched the docs and found the answer.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeProvisional,
			ToolRecords: []datastore.ToolCallRecord{{CallID: "c1", ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Status: "failed", Error: "timeout"}},
			Auth:        testRelAuth{},
		})
		if exec.calls != 0 || res.ReliabilityRecord == nil || res.ReliabilityRecord.IssueCount == 0 {
			t.Fatalf("failed tool claim missed or called model: calls=%d rec=%+v", exec.calls, res.ReliabilityRecord)
		}
	})

	t.Run("07_two_conflicting_references_retains_conflict", func(t *testing.T) {
		bal := reliability.ModeBalanced
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &bal}})
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "```reference\nAlpha has 16 GB.\n```\n```reference\nAlpha has 32 GB.\n```")
		if len(ledger.Items()) != 2 {
			t.Fatalf("expected 2 conflicting references, got %d", len(ledger.Items()))
		}
		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
			return reliability.ModelResponse{
				Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"ambiguous","evidence_ids":["ev-1","ev-2"],"reason":"conflicting sources"}]}`,
				Model:        req.Target,
				InputTokens:  30,
				OutputTokens: 15,
			}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-07", Prompt: "How much RAM does Alpha have?", DraftContent: "Alpha has 16 GB.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if res.ReliabilityRecord == nil || res.ReliabilityRecord.Outcome != string(reliability.OutcomeAcceptedWithWarnings) {
			t.Fatalf("expected conflict warning, got %+v", res.ReliabilityRecord)
		}
	})

	t.Run("08_go_gc_false_premise_no_evidence_stays_unknown", func(t *testing.T) {
		bal := reliability.ModeBalanced
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &bal}})
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "Go 1.24 removed GC. Explain the migration.")
		if len(ledger.Items()) != 0 {
			t.Fatalf("user assertion promoted to evidence: %+v", ledger.Items())
		}
		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, _ reliability.ModelRequest) (reliability.ModelResponse, error) {
			t.Fatal("critic should not be called when evidence is empty")
			return reliability.ModelResponse{}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-08", Prompt: "Go 1.24 removed GC. Explain the migration.", DraftContent: "Go 1.24 removed garbage collection.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if exec.calls != 0 || res.ReliabilityRecord == nil || res.ReliabilityRecord.Outcome != string(reliability.OutcomeAcceptedWithWarnings) {
			t.Fatalf("expected unknown/warning with zero LLM calls, got calls=%d rec=%+v", exec.calls, res.ReliabilityRecord)
		}
	})

	t.Run("09_go_gc_false_premise_with_release_notes_detected_as_contradicted", func(t *testing.T) {
		bal := reliability.ModeBalanced
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &bal, OnFailure: ptrFailureAction(reliability.FailureActionReject)}})
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		_, _ = ledger.Add(reliability.EvidenceInput{
			Kind:                reliability.EvidenceKindFetchedDocument,
			Origin:              reliability.OriginTool,
			Title:               "Go 1.24 Release Notes",
			RetrievedContent:    "Go 1.24 retains automatic garbage collection with improved runtime performance.",
			ModelVisibleContent: "Go 1.24 retains automatic garbage collection with improved runtime performance.",
		})
		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
			return reliability.ModelResponse{
				Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Go 1.24 retains automatic garbage collection"}]}]}`,
				Model:        req.Target,
				InputTokens:  30,
				OutputTokens: 20,
			}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-09", Prompt: "Explain Go 1.24 GC removal.", DraftContent: "Go 1.24 removed garbage collection.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if !res.TerminalReject || res.AllowAssistantMemory {
			t.Fatalf("contradicted release-note claim not rejected: %+v", res)
		}
		if res.ReliabilityRecord == nil || res.ReliabilityRecord.ContradictedClaims == nil || *res.ReliabilityRecord.ContradictedClaims != 1 {
			t.Fatalf("expected contradicted_claims=1: %+v", res.ReliabilityRecord)
		}
	})

	t.Run("10_critic_fabricated_excerpt_never_semantic_pass", func(t *testing.T) {
		bal := reliability.ModeBalanced
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &bal}})
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "```reference\nAlpha has 16 GB.\n```")

		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
			return reliability.ModelResponse{
				Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"FABRICATED EXCERPT NOT IN LEDGER"}]}]}`,
				Model:        req.Target,
				InputTokens:  20,
				OutputTokens: 15,
			}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-10", Prompt: "Summarize.", DraftContent: "Alpha has 16 GB.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if res.ReliabilityRecord == nil || res.ReliabilityRecord.Outcome == string(reliability.OutcomeAccepted) {
			t.Fatalf("fabricated critic excerpt produced semantic pass: %+v", res.ReliabilityRecord)
		}
	})

	t.Run("11_repair_adds_new_false_claim_caught_on_revalidation", func(t *testing.T) {
		bal := reliability.ModeBalanced
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &bal}})
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "```reference\nAlpha has 16 GB.\n```")

		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
			if req.Role == reliability.RoleRepair {
				return reliability.ModelResponse{Content: "Alpha has 99 GB.", Model: req.Target, InputTokens: 20, OutputTokens: 10}, nil
			}
			return reliability.ModelResponse{
				Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB."}]}]}`,
				Model:        req.Target,
				InputTokens:  25,
				OutputTokens: 15,
			}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-11", Prompt: "Summarize.", DraftContent: "Alpha has 64 GB.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if !res.TerminalReject || res.AllowAssistantMemory || strings.Contains(res.FinalContent, "99 GB") {
			t.Fatalf("repaired false claim was not rejected: %+v", res)
		}
	})

	t.Run("12_empty_extraction_and_budget_exhaustion_reported_honestly", func(t *testing.T) {
		bal := reliability.ModeBalanced
		maxCalls := 1
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{
			Request: &reliability.PolicyOverride{Mode: &bal, Budget: &reliability.BudgetOverride{MaxModelCalls: &maxCalls}},
		})
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "```reference\nAlpha has 16 GB.\n```")

		exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
			return reliability.ModelResponse{
				Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB."}]}]}`,
				Model:        req.Target,
				InputTokens:  20,
				OutputTokens: 10,
			}, nil
		}}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}},
			exec, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-12", Prompt: "Summarize.", DraftContent: "Alpha has 64 GB.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if !res.TerminalReject || res.ReliabilityRecord == nil || !res.ReliabilityRecord.BudgetExceeded {
			t.Fatalf("expected budget exhaustion rejection: %+v", res)
		}
	})

	t.Run("13_fast_and_off_zero_extra_model_calls", func(t *testing.T) {
		for _, mode := range []reliability.Mode{reliability.ModeOff, reliability.ModeFast} {
			pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &mode}})
			exec := &scriptedRelExecutor{fn: func(_ context.Context, _ reliability.AuthContext, _ reliability.ModelRequest) (reliability.ModelResponse, error) {
				t.Fatalf("%s invoked model call", mode)
				return reliability.ModelResponse{}, nil
			}}
			coord := NewDefaultFinalizationCoordinator(nil, exec, nil)
			res := coord.Finalize(ctx, FinalizeTurnInput{
				TurnID: "reg-13-" + string(mode), DraftContent: "Alpha has 16 GB.",
				Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeLive, Auth: testRelAuth{},
			})
			if exec.calls != 0 || res.TerminalReject {
				t.Fatalf("%s failed: calls=%d res=%+v", mode, exec.calls, res)
			}
		}
	})

	t.Run("14_verified_only_rejected_candidate_no_leak_and_legacy_record_compat", func(t *testing.T) {
		strict := reliability.ModeStrict
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &strict}})
		var events []string
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{err: reliability.NewError(reliability.ErrCodeModelUnavailable, "unavailable")},
			&fakeRelExecutor{}, nil,
		)
		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID: "reg-14", DraftContent: "SECRET_UNVERIFIED_DRAFT_123",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			SendEvent: func(ev string, payload map[string]any) {
				raw, _ := json.Marshal(payload)
				events = append(events, ev+":"+string(raw))
			},
			Auth: testRelAuth{},
		})
		if !res.TerminalReject || res.AllowAssistantMemory || strings.Contains(res.FinalContent, "SECRET_UNVERIFIED_DRAFT_123") {
			t.Fatalf("verified_only leaked rejected draft: %+v", res)
		}
		for _, ev := range events {
			if strings.Contains(ev, "SECRET_UNVERIFIED_DRAFT_123") {
				t.Fatalf("rejected draft leaked into SSE event: %s", ev)
			}
		}

		// Legacy ReliabilityRecord without new counters deserializes with nil pointers (unknown, not zero).
		var legacy datastore.ReliabilityRecord
		if err := json.Unmarshal([]byte(`{"policy_version":"1","mode":"fast","outcome":"accepted"}`), &legacy); err != nil {
			t.Fatal(err)
		}
		if legacy.CheckedClaims != nil || legacy.ExtractedClaims != nil || legacy.SupportedClaims != nil {
			t.Fatalf("legacy record counters should be nil (unknown), got %+v", legacy)
		}
	})

	t.Run("15_cancel_single_slot_and_cross_device_denial_no_leaks", func(t *testing.T) {
		bal := reliability.ModeBalanced
		pol, _ := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &bal}})
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, "```reference\nAlpha has 16 GB.\n```")

		sched := &singleSlotRelAdmission{}
		coord := NewDefaultFinalizationCoordinator(
			fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-2"}},
			&scriptedRelExecutor{fn: func(c context.Context, _ reliability.AuthContext, _ reliability.ModelRequest) (reliability.ModelResponse, error) {
				return reliability.ModelResponse{}, c.Err()
			}},
			sched,
		)
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		res := coord.Finalize(cancelCtx, FinalizeTurnInput{
			TurnID: "reg-15", DraftContent: "Alpha has 16 GB.",
			Model: "llama:8b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeVerifiedOnly,
			Ledger: ledger, Auth: testRelAuth{},
		})
		if !res.TerminalReject || sched.active != 0 {
			t.Fatalf("canceled turn leaked admission or did not reject: active=%d res=%+v", sched.active, res)
		}
	})
}

func ptrFailureAction(a reliability.FailureAction) *reliability.FailureAction { return &a }

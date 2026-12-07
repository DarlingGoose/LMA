package reliability

import (
	"context"
	"strings"
	"sync"
	"testing"
)

// singleSlotAdmission models a strict 1-slot connector scheduler.
// Acquiring while a slot is already held fails immediately (proving generator
// admission was released before verifier/repair capacity is acquired) and
// tracks leaks via active count.
type singleSlotAdmission struct {
	mu           sync.Mutex
	active       int
	maxActive    int
	totalAcquire int
	totalRelease int
}

type slotLease struct {
	ctrl     *singleSlotAdmission
	released bool
}

func (l *slotLease) Release() {
	l.ctrl.mu.Lock()
	defer l.ctrl.mu.Unlock()
	if l.released {
		return
	}
	l.released = true
	l.ctrl.active--
	l.ctrl.totalRelease++
}

func (s *singleSlotAdmission) Acquire(ctx context.Context, _ AuthContext, _ WorkloadRole, _ ModelRef) (AdmissionLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, wrapContextError(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active >= 1 {
		return nil, NewError(ErrCodeBudgetExhausted, "single-slot scheduler deadlock: previous lease not released")
	}
	s.active++
	s.totalAcquire++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	return &slotLease{ctrl: s}, nil
}

func TestCorrectorRepairSucceedsOnSingleSlotScheduler(t *testing.T) {
	ledger := NewEvidenceLedger("proj-1", DefaultEvidenceLimits())
	_, _ = ledger.Add(EvidenceInput{
		Kind:             EvidenceKindFetchedDocument,
		Origin:           OriginTool,
		SourceURI:        "https://example.com/fact",
		RetrievedContent: "The release date is December 6, 2026.",
	})

	reg := NewRegistry()
	reg.MustRegister(NewCitationValidator())

	sched := &singleSlotAdmission{}
	genLease, err := sched.Acquire(context.Background(), nil, RoleGeneration, ModelRef{Model: "llama3.1:8b"})
	if err != nil {
		t.Fatalf("initial generator acquire failed: %v", err)
	}

	exec := &mockExecutor{
		fn: func(_ context.Context, _ AuthContext, req ModelRequest) (ModelResponse, error) {
			if req.AllowTools {
				t.Errorf("repair must disable tools by default")
			}
			if !strings.Contains(req.Prompt, "bogus_citation") {
				t.Errorf("repair prompt should include precise verification issue code")
			}
			return ModelResponse{
				Content:      `According to "The release date is December 6, 2026." [ev-1].`,
				Model:        req.Target,
				InputTokens:  80,
				OutputTokens: 20,
			}, nil
		},
	}
	res := mockResolver{
		fn: func(_ context.Context, _ AuthContext, _ ModelResolveRequest) (ResolvedModel, error) {
			return ResolvedModel{Model: ModelRef{Model: "llama3.1:8b", ConnectorID: "conn-1"}}, nil
		},
	}

	engine, _ := NewEngine(reg)
	corrector := NewCorrector(engine, res, exec, sched)

	policy, _ := PresetPolicy(ModeBalanced)
	policy.RequiredValidators = []string{ValidatorNameCitation}
	policy.OnFailure = FailureActionRepair
	policy.Budget.MaxRepairs = 2
	policy.Budget.MaxModelCalls = 4

	out, err := corrector.Resolve(context.Background(), CorrectiveRequest{
		Policy:         policy,
		GeneratorLease: genLease,
		Input: Input{
			TurnID:   "corr-1",
			Prompt:   "When is the release date?",
			Response: "The release date is December 6, 2026 [ev-99].", // bogus citation
			Model:    ModelRef{Model: "llama3.1:8b", ConnectorID: "conn-1"},
			Ledger:   ledger,
			Auth:     mockAuth{actorID: "u1", scopeID: "proj-1"},
		},
	})
	if err != nil {
		t.Fatalf("Resolve unexpected error: %v", err)
	}
	if out.Action != ResolutionRepaired {
		t.Fatalf("Action = %q, want repaired", out.Action)
	}
	if !strings.Contains(out.FinalResponse, "[ev-1]") {
		t.Fatalf("expected repaired response, got %q", out.FinalResponse)
	}
	if sched.active != 0 || sched.maxActive != 1 {
		t.Fatalf("scheduler leak or slot overlap: active=%d maxActive=%d acquired=%d released=%d",
			sched.active, sched.maxActive, sched.totalAcquire, sched.totalRelease)
	}
}

func TestCorrectorNewClaimIntroducedAndMaxAttemptsRejected(t *testing.T) {
	ledger := NewEvidenceLedger("proj-1", DefaultEvidenceLimits())
	_, _ = ledger.Add(EvidenceInput{
		Kind:             EvidenceKindFile,
		Origin:           OriginTool,
		RetrievedContent: "Port is 8080.",
	})

	reg := NewRegistry()
	reg.MustRegister(NewCitationValidator())

	// Repair attempt introduces a NEW fabricated quotation; revalidation catches it
	// and hits MaxRepairs=1 -> never silently accepts failed checks!
	exec := &mockExecutor{
		fn: func(_ context.Context, _ AuthContext, req ModelRequest) (ModelResponse, error) {
			return ModelResponse{
				Content: `The config says "Port is 9999." [ev-1].`, // new fabricated quote!
				Model:   req.Target,
			}, nil
		},
	}
	res := mockResolver{
		fn: func(_ context.Context, _ AuthContext, _ ModelResolveRequest) (ResolvedModel, error) {
			return ResolvedModel{Model: ModelRef{Model: "llama3.1:8b"}}, nil
		},
	}

	engine, _ := NewEngine(reg)
	corrector := NewCorrector(engine, res, exec, nil)

	policy, _ := PresetPolicy(ModeBalanced)
	policy.RequiredValidators = []string{ValidatorNameCitation}
	policy.OnFailure = FailureActionRepair
	policy.Budget.MaxRepairs = 1
	policy.Budget.MaxModelCalls = 4

	out, err := corrector.Resolve(context.Background(), CorrectiveRequest{
		Policy: policy,
		Input: Input{
			Prompt:   "What port is used?",
			Response: "Port is 8080 [ev-999].",
			Ledger:   ledger,
			Auth:     mockAuth{actorID: "u1", scopeID: "proj-1"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ResolutionRejected {
		t.Fatalf("Action = %q, want rejected (never silently accept failed repair)", out.Action)
	}
	if !out.FinalReport.BudgetExceeded {
		t.Fatalf("expected BudgetExceeded=true after exhausting MaxRepairs")
	}
	if len(exec.calls) != 1 {
		t.Fatalf("expected exactly 1 repair attempt, got %d", len(exec.calls))
	}
}

func TestCorrectorErrorPathsDisconnectAuthCrossDeviceAndModeOff(t *testing.T) {
	ledger := NewEvidenceLedger("proj-1", DefaultEvidenceLimits())
	_, _ = ledger.Add(EvidenceInput{Kind: EvidenceKindFile, Origin: OriginTool, RetrievedContent: "ok"})

	reg := NewRegistry()
	reg.MustRegister(NewCitationValidator())
	engine, _ := NewEngine(reg)

	basePolicy, _ := PresetPolicy(ModeBalanced)
	basePolicy.RequiredValidators = []string{ValidatorNameCitation}
	basePolicy.OnFailure = FailureActionRepair

	badInput := Input{
		Prompt:   "test",
		Response: "bad [ev-99]",
		Ledger:   ledger,
		Auth:     mockAuth{actorID: "u1", scopeID: "proj-1", allowCrossDevice: false},
	}

	t.Run("mode off uses existing route with zero extra calls", func(t *testing.T) {
		sched := &singleSlotAdmission{}
		genLease, _ := sched.Acquire(context.Background(), nil, RoleGeneration, ModelRef{})
		corrector := NewCorrector(engine, nil, panicExecutor{}, sched)
		out, err := corrector.Resolve(context.Background(), CorrectiveRequest{
			Policy:         DefaultPolicy(),
			Input:          badInput,
			GeneratorLease: genLease,
		})
		if err != nil || out.Action != ResolutionAccepted || sched.active != 0 {
			t.Fatalf("mode off failed: action=%q err=%v active=%d", out.Action, err, sched.active)
		}
	})

	t.Run("verifier/repair unavailable returns defined fallback_unavailable outcome", func(t *testing.T) {
		res := mockResolver{
			fn: func(context.Context, AuthContext, ModelResolveRequest) (ResolvedModel, error) {
				return ResolvedModel{}, NewError(ErrCodeModelUnavailable, "no local model available")
			},
		}
		corrector := NewCorrector(engine, res, panicExecutor{}, nil)
		out, err := corrector.Resolve(context.Background(), CorrectiveRequest{
			Policy: basePolicy,
			Input:  badInput,
		})
		if err != nil || out.Action != ResolutionFallbackUnavailable || !out.FallbackUnavailable {
			t.Fatalf("expected fallback_unavailable, got action=%q flag=%v err=%v", out.Action, out.FallbackUnavailable, err)
		}
	})

	t.Run("cross-device grant revocation fails closed with zero leaks", func(t *testing.T) {
		sched := &singleSlotAdmission{}
		genLease, _ := sched.Acquire(context.Background(), nil, RoleGeneration, ModelRef{})
		res := mockResolver{
			fn: func(context.Context, AuthContext, ModelResolveRequest) (ResolvedModel, error) {
				return ResolvedModel{Model: ModelRef{Model: "remote"}, CrossDevice: true}, nil
			},
		}
		corrector := NewCorrector(engine, res, panicExecutor{}, sched)
		out, err := corrector.Resolve(context.Background(), CorrectiveRequest{
			Policy:         basePolicy,
			Input:          badInput,
			GeneratorLease: genLease,
		})
		if CodeOf(err) != ErrCodeCrossDeviceDenied || out.Action != ResolutionError || sched.active != 0 {
			t.Fatalf("expected cross_device_denied with 0 leaks, got action=%q err=%v active=%d", out.Action, err, sched.active)
		}
	})

	t.Run("auth denied stops immediately with zero leaks", func(t *testing.T) {
		sched := &singleSlotAdmission{}
		res := mockResolver{
			fn: func(context.Context, AuthContext, ModelResolveRequest) (ResolvedModel, error) {
				return ResolvedModel{}, NewError(ErrCodeAuthDenied, "grant revoked")
			},
		}
		corrector := NewCorrector(engine, res, panicExecutor{}, sched)
		out, err := corrector.Resolve(context.Background(), CorrectiveRequest{
			Policy: basePolicy,
			Input:  badInput,
		})
		if CodeOf(err) != ErrCodeAuthDenied || out.Action != ResolutionError || sched.active != 0 {
			t.Fatalf("expected auth_denied with 0 leaks, got action=%q err=%v active=%d", out.Action, err, sched.active)
		}
	})

	t.Run("connector disconnect during repair releases lease cleanly", func(t *testing.T) {
		sched := &singleSlotAdmission{}
		res := mockResolver{
			fn: func(context.Context, AuthContext, ModelResolveRequest) (ResolvedModel, error) {
				return ResolvedModel{Model: ModelRef{Model: "local-1", ConnectorID: "conn-1"}}, nil
			},
		}
		exec := &mockExecutor{
			fn: func(context.Context, AuthContext, ModelRequest) (ModelResponse, error) {
				return ModelResponse{}, NewError(ErrCodeValidatorError, "connector disconnected")
			},
		}
		corrector := NewCorrector(engine, res, exec, sched)
		out, err := corrector.Resolve(context.Background(), CorrectiveRequest{
			Policy: basePolicy,
			Input:  badInput,
		})
		if err == nil || out.Action != ResolutionError || sched.active != 0 {
			t.Fatalf("expected disconnect error with 0 leaks, got action=%q err=%v active=%d", out.Action, err, sched.active)
		}
	})

	t.Run("context cancellation stops immediately with zero leaks", func(t *testing.T) {
		sched := &singleSlotAdmission{}
		genLease, _ := sched.Acquire(context.Background(), nil, RoleGeneration, ModelRef{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		corrector := NewCorrector(engine, nil, panicExecutor{}, sched)
		out, err := corrector.Resolve(ctx, CorrectiveRequest{
			Policy:         basePolicy,
			Input:          badInput,
			GeneratorLease: genLease,
		})
		if CodeOf(err) != ErrCodeCanceled || out.Action != ResolutionError || sched.active != 0 {
			t.Fatalf("expected canceled with 0 leaks, got action=%q err=%v active=%d", out.Action, err, sched.active)
		}
	})
}

func TestCorrectorBalancedOneRepairFitsBudgetAndTighterBudgetExhausts(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterBuiltinDeterministicValidators(SchemaOptions{})
	_ = reg.Register(NewSemanticValidator(NewLLMCriticVerifier(CriticOptions{}), DeterministicClaimExtractor{}, nil))

	ledger := NewEvidenceLedger("proj-1", DefaultEvidenceLimits())
	_, _ = ledger.Add(EvidenceInput{
		Kind:                EvidenceKindUserReference,
		Origin:              OriginCallerReference,
		RetrievedContent:    "Alpha has 16 GB.",
		ModelVisibleContent: "Alpha has 16 GB.",
	})

	t.Run("balanced preset fits verify + repair + revalidate on single-slot scheduler", func(t *testing.T) {
		sched := &singleSlotAdmission{}
		genLease, _ := sched.Acquire(context.Background(), nil, RoleGeneration, ModelRef{Model: "llama:8b"})
		calls := 0
		res := mockResolver{
			fn: func(context.Context, AuthContext, ModelResolveRequest) (ResolvedModel, error) {
				return ResolvedModel{Model: ModelRef{Model: "llama:8b", Family: "llama", ConnectorID: "conn-1"}}, nil
			},
		}
		exec := &mockExecutor{
			fn: func(_ context.Context, _ AuthContext, req ModelRequest) (ModelResponse, error) {
				calls++
				if req.Role == RoleRepair {
					return ModelResponse{Content: "Alpha has 16 GB [ev-1].", Model: req.Target, InputTokens: 20, OutputTokens: 10}, nil
				}
				if strings.Contains(req.Prompt, "64 GB") {
					return ModelResponse{
						Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB."}]}]}`,
						Model:        req.Target,
						InputTokens:  30,
						OutputTokens: 15,
					}, nil
				}
				return ModelResponse{
					Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB."}]}]}`,
					Model:        req.Target,
					InputTokens:  30,
					OutputTokens: 15,
				}, nil
			},
		}
		eng, err := NewEngine(reg, WithResolver(res), WithExecutor(exec))
		if err != nil {
			t.Fatal(err)
		}
		pol, err := ResolvePolicy(PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeBalanced), Profile: ptr(ProfileFactual)}})
		if err != nil {
			t.Fatal(err)
		}
		corrector := NewCorrector(eng, res, exec, sched)
		out, err := corrector.Resolve(context.Background(), CorrectiveRequest{
			Policy:          pol,
			ReextractClaims: DeterministicClaimExtractor{},
			GeneratorLease:  genLease,
			Input: Input{
				TurnID:   "t-bal-repair",
				Prompt:   "Summarize this reference.",
				Response: "Alpha has 64 GB.",
				Model:    ModelRef{Model: "llama:8b", Family: "llama", ConnectorID: "conn-1"},
				Ledger:   ledger,
				Claims:   []Claim{{ID: "cl-1", Text: "Alpha has 64 GB.", Span: &TextSpan{Start: 0, End: 16}}},
			},
		})
		if err != nil || out.Action != ResolutionRepaired || calls != 3 || sched.active != 0 {
			t.Fatalf("balanced repair = action:%q calls:%d active:%d err:%v report:%+v", out.Action, calls, sched.active, err, out.FinalReport)
		}
	})

	t.Run("tighter budget refuses unvalidated repair and reports exhaustion", func(t *testing.T) {
		sched := &singleSlotAdmission{}
		calls := 0
		res := mockResolver{
			fn: func(context.Context, AuthContext, ModelResolveRequest) (ResolvedModel, error) {
				return ResolvedModel{Model: ModelRef{Model: "llama:8b", Family: "llama", ConnectorID: "conn-1"}}, nil
			},
		}
		exec := &mockExecutor{
			fn: func(_ context.Context, _ AuthContext, req ModelRequest) (ModelResponse, error) {
				calls++
				return ModelResponse{
					Content:      `{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB."}]}]}`,
					Model:        req.Target,
					InputTokens:  30,
					OutputTokens: 15,
				}, nil
			},
		}
		eng, err := NewEngine(reg, WithResolver(res), WithExecutor(exec))
		if err != nil {
			t.Fatal(err)
		}
		pol, err := ResolvePolicy(PolicyLayers{Request: &PolicyOverride{
			Mode:    ptr(ModeBalanced),
			Profile: ptr(ProfileFactual),
			Budget:  &BudgetOverride{MaxModelCalls: ptr(2)}, // 1 for initial verify -> only 1 left, not enough for repair+revalidate (2)
		}})
		if err != nil {
			t.Fatal(err)
		}
		corrector := NewCorrector(eng, res, exec, sched)
		out, err := corrector.Resolve(context.Background(), CorrectiveRequest{
			Policy:          pol,
			ReextractClaims: DeterministicClaimExtractor{},
			Input: Input{
				TurnID:   "t-tight-budget",
				Prompt:   "Summarize this reference.",
				Response: "Alpha has 64 GB.",
				Model:    ModelRef{Model: "llama:8b", Family: "llama", ConnectorID: "conn-1"},
				Ledger:   ledger,
				Claims:   []Claim{{ID: "cl-1", Text: "Alpha has 64 GB.", Span: &TextSpan{Start: 0, End: 16}}},
			},
		})
		if err != nil || out.Action != ResolutionRejected || !out.FinalReport.BudgetExceeded || calls != 1 || sched.active != 0 {
			t.Fatalf("tight budget = action:%q exceeded:%v calls:%d active:%d err:%v", out.Action, out.FinalReport.BudgetExceeded, calls, sched.active, err)
		}
		if !containsString(out.FinalReport.UncheckedScope, "repair_revalidation_budget_unavailable") {
			t.Fatalf("expected repair_revalidation_budget_unavailable in UncheckedScope, got %v", out.FinalReport.UncheckedScope)
		}
	})
}

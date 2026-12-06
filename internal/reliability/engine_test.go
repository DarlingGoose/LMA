package reliability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockValidator struct {
	name          string
	deterministic bool
	fn            func(ctx context.Context, vctx ValidatorContext, in Input) (CheckResult, error)
}

func (m *mockValidator) Name() string        { return m.name }
func (m *mockValidator) Deterministic() bool { return m.deterministic }
func (m *mockValidator) Validate(ctx context.Context, vctx ValidatorContext, in Input) (CheckResult, error) {
	return m.fn(ctx, vctx, in)
}

type mockAuth struct {
	actorID          string
	scopeID          string
	allowCrossDevice bool
}

func (a mockAuth) ActorID() string        { return a.actorID }
func (a mockAuth) ScopeID() string        { return a.scopeID }
func (a mockAuth) AllowCrossDevice() bool { return a.allowCrossDevice }
func (a mockAuth) Opaque() any            { return a }

type recordingObserver struct {
	mu        sync.Mutex
	starts    []EventMeta
	checks    []CheckSummary
	completes []ReportSummary
}

func (o *recordingObserver) OnEvaluationStart(_ context.Context, meta EventMeta) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.starts = append(o.starts, meta)
}

func (o *recordingObserver) OnCheckComplete(_ context.Context, _ EventMeta, summary CheckSummary) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.checks = append(o.checks, summary)
}

func (o *recordingObserver) OnEvaluationComplete(_ context.Context, _ EventMeta, summary ReportSummary) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.completes = append(o.completes, summary)
}

func TestEngineModeOffIsNoOp(t *testing.T) {
	reg := NewRegistry()
	called := false
	reg.MustRegister(&mockValidator{
		name:          "schema",
		deterministic: true,
		fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
			called = true
			return CheckResult{Status: StatusPassed}, nil
		},
	})

	obs := &recordingObserver{}
	engine, err := NewEngine(reg, WithObserver(obs))
	if err != nil {
		t.Fatalf("NewEngine error: %v", err)
	}

	policy := DefaultPolicy()
	policy.RequiredValidators = []string{"schema"}

	report, err := engine.Evaluate(context.Background(), policy, Input{
		TurnID:   "turn-off",
		Prompt:   "secret prompt",
		Response: "secret answer",
	})
	if err != nil {
		t.Fatalf("Evaluate error: %v", err)
	}
	if called {
		t.Fatalf("expected zero validators to run in ModeOff")
	}
	if report.Outcome != OutcomeBypassed {
		t.Fatalf("Outcome = %q, want bypassed", report.Outcome)
	}
	if len(report.Checks) != 0 {
		t.Fatalf("expected 0 checks, got %d", len(report.Checks))
	}
	if len(report.UncheckedScope) != 1 || report.UncheckedScope[0] != "reliability_off" {
		t.Fatalf("unexpected UncheckedScope: %v", report.UncheckedScope)
	}
	if len(obs.starts) != 1 || len(obs.completes) != 1 || len(obs.checks) != 0 {
		t.Fatalf("unexpected observer counts: starts=%d checks=%d completes=%d", len(obs.starts), len(obs.checks), len(obs.completes))
	}
}

func TestEngineDeterministicOrderingAndDeduplication(t *testing.T) {
	reg := NewRegistry()
	var order []string
	var mu sync.Mutex

	for _, name := range []string{"alpha", "beta", "gamma"} {
		n := name
		reg.MustRegister(&mockValidator{
			name:          n,
			deterministic: true,
			fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
				mu.Lock()
				order = append(order, n)
				mu.Unlock()
				return CheckResult{
					Status:       StatusPassed,
					CheckedScope: []string{n + ":ok"},
				}, nil
			},
		})
	}

	engine, _ := NewEngine(reg)
	policy, _ := PresetPolicy(ModeFast)
	policy.Budget.MaxConcurrency = 1
	policy.RequiredValidators = []string{"gamma", "alpha"}
	policy.OptionalValidators = []string{"alpha", "beta"} // alpha duplicated as optional; required must win

	report, err := engine.Evaluate(context.Background(), policy, Input{TurnID: "t1"})
	if err != nil {
		t.Fatalf("Evaluate error: %v", err)
	}
	if report.Outcome != OutcomeAccepted {
		t.Fatalf("Outcome = %q, want accepted", report.Outcome)
	}

	wantOrder := []string{"gamma", "alpha", "beta"}
	if len(order) != len(wantOrder) {
		t.Fatalf("execution order = %v, want %v", order, wantOrder)
	}
	for i, w := range wantOrder {
		if order[i] != w {
			t.Fatalf("order[%d] = %q, want %q", i, order[i], w)
		}
		if report.Checks[i].Validator != w {
			t.Fatalf("report.Checks[%d].Validator = %q, want %q", i, report.Checks[i].Validator, w)
		}
	}
	if !report.Checks[1].Required {
		t.Fatalf("expected deduplicated alpha check to remain Required=true")
	}
	if report.Checks[2].Required {
		t.Fatalf("expected beta check to remain Required=false")
	}
}

func TestRegistryUnknownAndDuplicateValidatorsFailClosed(t *testing.T) {
	reg := NewRegistry()
	v := &mockValidator{name: "schema", deterministic: true, fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
		return CheckResult{Status: StatusPassed}, nil
	}}
	if err := reg.Register(v); err != nil {
		t.Fatalf("first Register error: %v", err)
	}
	if err := reg.Register(v); CodeOf(err) != ErrCodeDuplicateValidator {
		t.Fatalf("expected ErrCodeDuplicateValidator, got %v", err)
	}

	engine, _ := NewEngine(reg)
	policy, _ := PresetPolicy(ModeFast)
	policy.RequiredValidators = []string{"does_not_exist"}

	report, err := engine.Evaluate(context.Background(), policy, Input{})
	if CodeOf(err) != ErrCodeUnknownValidator {
		t.Fatalf("expected ErrCodeUnknownValidator, got %v", err)
	}
	if report.Outcome != OutcomeError || report.ErrorCode != ErrCodeUnknownValidator {
		t.Fatalf("unexpected report: outcome=%q code=%q", report.Outcome, report.ErrorCode)
	}
}

func TestEngineStatusesAndPolicyDecisions(t *testing.T) {
	tests := []struct {
		name              string
		policyMod         func(*Policy)
		requiredStatus    CheckStatus
		requiredErr       error
		optionalStatus    CheckStatus
		optionalErr       error
		nonDetRequired    bool
		wantOutcome       Outcome
		wantFailureAction FailureAction
		wantErrCode       ErrorCode
	}{
		{
			name: "required failed with reject policy returns content decision and nil error",
			policyMod: func(p *Policy) {
				p.OnFailure = FailureActionReject
			},
			requiredStatus:    StatusFailed,
			wantOutcome:       OutcomeRejected,
			wantFailureAction: FailureActionReject,
		},
		{
			name: "required failed with repair policy returns needs_repair",
			policyMod: func(p *Policy) {
				p.OnFailure = FailureActionRepair
			},
			requiredStatus:    StatusFailed,
			wantOutcome:       OutcomeNeedsRepair,
			wantFailureAction: FailureActionRepair,
		},
		{
			name: "required unverifiable with abstain policy returns abstained",
			policyMod: func(p *Policy) {
				p.OnUnverifiable = FailureActionAbstain
			},
			requiredStatus:    StatusUnverifiable,
			wantOutcome:       OutcomeAbstained,
			wantFailureAction: FailureActionAbstain,
		},
		{
			name: "required unverifiable with warn policy returns accepted_with_warnings",
			policyMod: func(p *Policy) {
				p.OnUnverifiable = FailureActionWarn
			},
			requiredStatus:    StatusUnverifiable,
			wantOutcome:       OutcomeAcceptedWithWarnings,
			wantFailureAction: FailureActionWarn,
		},
		{
			name:           "required skipped cannot be silently skipped",
			requiredStatus: StatusSkipped,
			wantOutcome:    OutcomeError,
			wantErrCode:    ErrCodeRequiredCheckSkipped,
		},
		{
			name:           "required non-deterministic validator blocked by policy fails closed",
			nonDetRequired: true,
			policyMod: func(p *Policy) {
				p.AllowModelVerification = false
			},
			wantOutcome: OutcomeError,
			wantErrCode: ErrCodeRequiredCheckSkipped,
		},
		{
			name:        "required validator execution error returns OutcomeError",
			requiredErr: errors.New("boom"),
			wantOutcome: OutcomeError,
			wantErrCode: ErrCodeValidatorError,
		},
		{
			name:           "required validator returns invalid status fails closed",
			requiredStatus: CheckStatus("unknown_status"),
			wantOutcome:    OutcomeError,
			wantErrCode:    ErrCodeValidatorError,
		},
		{
			name:           "optional skipped does not fail turn",
			requiredStatus: StatusPassed,
			optionalStatus: StatusSkipped,
			wantOutcome:    OutcomeAccepted,
		},
		{
			name:           "optional failed produces accepted_with_warnings",
			requiredStatus: StatusPassed,
			optionalStatus: StatusFailed,
			wantOutcome:    OutcomeAcceptedWithWarnings,
		},
		{
			name:           "optional unverifiable produces accepted_with_warnings",
			requiredStatus: StatusPassed,
			optionalStatus: StatusUnverifiable,
			wantOutcome:    OutcomeAcceptedWithWarnings,
		},
		{
			name:           "optional execution error produces accepted_with_warnings",
			requiredStatus: StatusPassed,
			optionalErr:    errors.New("optional glitch"),
			wantOutcome:    OutcomeAcceptedWithWarnings,
		},
		{
			name:        "auth denial stops execution with ErrCodeAuthDenied",
			requiredErr: NewError(ErrCodeAuthDenied, "connector grant revoked"),
			wantOutcome: OutcomeError,
			wantErrCode: ErrCodeAuthDenied,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewRegistry()
			reg.MustRegister(&mockValidator{
				name:          "req",
				deterministic: !tc.nonDetRequired,
				fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
					if tc.requiredErr != nil {
						return CheckResult{}, tc.requiredErr
					}
					return CheckResult{
						Status:       tc.requiredStatus,
						CheckedScope: []string{"req"},
						Issues:       []Issue{{Code: "finding", Severity: SeverityWarning, Message: "detail"}},
					}, nil
				},
			})
			reg.MustRegister(&mockValidator{
				name:          "opt",
				deterministic: true,
				fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
					if tc.optionalErr != nil {
						return CheckResult{}, tc.optionalErr
					}
					st := tc.optionalStatus
					if st == "" {
						st = StatusPassed
					}
					return CheckResult{Status: st}, nil
				},
			})

			engine, _ := NewEngine(reg)
			policy, _ := PresetPolicy(ModeFast)
			policy.RequiredValidators = []string{"req"}
			if tc.optionalStatus != "" || tc.optionalErr != nil {
				policy.OptionalValidators = []string{"opt"}
			}
			if tc.policyMod != nil {
				tc.policyMod(&policy)
			}

			report, err := engine.Evaluate(context.Background(), policy, Input{TurnID: "turn-1"})
			if tc.wantErrCode != "" {
				if err == nil {
					t.Fatalf("expected error code %q, got nil", tc.wantErrCode)
				}
				if got := CodeOf(err); got != tc.wantErrCode {
					t.Fatalf("CodeOf(err) = %q, want %q (err=%v)", got, tc.wantErrCode, err)
				}
			} else if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}

			if report.Outcome != tc.wantOutcome {
				t.Fatalf("Outcome = %q, want %q", report.Outcome, tc.wantOutcome)
			}
			if report.FailureAction != tc.wantFailureAction {
				t.Fatalf("FailureAction = %q, want %q", report.FailureAction, tc.wantFailureAction)
			}
		})
	}
}

func TestEngineCancellationAndAuthDenialStopRemainingChecks(t *testing.T) {
	t.Run("pre-canceled context runs zero validators", func(t *testing.T) {
		reg := NewRegistry()
		called := false
		reg.MustRegister(&mockValidator{
			name:          "v1",
			deterministic: true,
			fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
				called = true
				return CheckResult{Status: StatusPassed}, nil
			},
		})
		engine, _ := NewEngine(reg)
		policy, _ := PresetPolicy(ModeFast)
		policy.RequiredValidators = []string{"v1"}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		report, err := engine.Evaluate(ctx, policy, Input{})
		if called {
			t.Fatalf("expected validator not to be called on canceled context")
		}
		if CodeOf(err) != ErrCodeCanceled {
			t.Fatalf("CodeOf(err) = %q, want %q", CodeOf(err), ErrCodeCanceled)
		}
		if IsRetryable(err) {
			t.Fatalf("canceled error must not be retryable")
		}
		if report.Outcome != OutcomeError {
			t.Fatalf("Outcome = %q, want error", report.Outcome)
		}
	})

	t.Run("auth denial prevents subsequent validators from running", func(t *testing.T) {
		reg := NewRegistry()
		secondCalled := false
		reg.MustRegister(&mockValidator{
			name:          "v1",
			deterministic: true,
			fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
				return CheckResult{}, NewError(ErrCodeAuthDenied, "denied")
			},
		})
		reg.MustRegister(&mockValidator{
			name:          "v2",
			deterministic: true,
			fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
				secondCalled = true
				return CheckResult{Status: StatusPassed}, nil
			},
		})

		engine, _ := NewEngine(reg)
		policy, _ := PresetPolicy(ModeFast)
		policy.Budget.MaxConcurrency = 1
		policy.RequiredValidators = []string{"v1", "v2"}

		_, err := engine.Evaluate(context.Background(), policy, Input{})
		if CodeOf(err) != ErrCodeAuthDenied {
			t.Fatalf("CodeOf(err) = %q, want %q", CodeOf(err), ErrCodeAuthDenied)
		}
		if secondCalled {
			t.Fatalf("expected v2 not to run after auth denial")
		}
	})
}

func TestEngineBudgetExhaustion(t *testing.T) {
	t.Run("evidence byte budget exceeded before checks", func(t *testing.T) {
		reg := NewRegistry()
		called := false
		reg.MustRegister(&mockValidator{
			name:          "v1",
			deterministic: true,
			fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
				called = true
				return CheckResult{Status: StatusPassed}, nil
			},
		})
		engine, _ := NewEngine(reg)
		policy, _ := PresetPolicy(ModeFast)
		policy.RequiredValidators = []string{"v1"}
		policy.Budget.MaxEvidenceBytes = 10

		report, err := engine.Evaluate(context.Background(), policy, Input{
			Evidence: []EvidenceItem{{ID: "e1", Content: "0123456789abcdef"}},
		})
		if called {
			t.Fatalf("expected validator not to run when evidence exceeds budget")
		}
		if CodeOf(err) != ErrCodeBudgetExhausted {
			t.Fatalf("CodeOf(err) = %q, want %q", CodeOf(err), ErrCodeBudgetExhausted)
		}
		if !report.BudgetExceeded {
			t.Fatalf("expected report.BudgetExceeded=true")
		}
	})

	t.Run("model call budget exhausted inside validator", func(t *testing.T) {
		reg := NewRegistry()
		reg.MustRegister(&mockValidator{
			name:          "critic",
			deterministic: false,
			fn: func(_ context.Context, vctx ValidatorContext, _ Input) (CheckResult, error) {
				if err := vctx.Budget.ConsumeModelCalls(1); err != nil {
					return CheckResult{}, err
				}
				if err := vctx.Budget.ConsumeModelCalls(1); err != nil {
					return CheckResult{}, err
				}
				return CheckResult{Status: StatusPassed}, nil
			},
		})

		engine, _ := NewEngine(reg)
		policy, _ := PresetPolicy(ModeBalanced)
		policy.RequiredValidators = []string{"critic"}
		policy.Budget.MaxModelCalls = 1

		report, err := engine.Evaluate(context.Background(), policy, Input{})
		if CodeOf(err) != ErrCodeBudgetExhausted {
			t.Fatalf("CodeOf(err) = %q, want %q", CodeOf(err), ErrCodeBudgetExhausted)
		}
		if !report.BudgetExceeded {
			t.Fatalf("expected report.BudgetExceeded=true")
		}
		if report.Usage.ModelCalls != 1 {
			t.Fatalf("Usage.ModelCalls = %d, want 1", report.Usage.ModelCalls)
		}
	})
}

func TestEngineBoundedConcurrencyAndDeterministicResults(t *testing.T) {
	reg := NewRegistry()
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32

	names := []string{"c1", "c2", "c3", "c4", "c5"}
	for _, name := range names {
		n := name
		reg.MustRegister(&mockValidator{
			name:          n,
			deterministic: true,
			fn: func(_ context.Context, _ ValidatorContext, _ Input) (CheckResult, error) {
				cur := inFlight.Add(1)
				for {
					prev := maxInFlight.Load()
					if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(10 * time.Millisecond)
				inFlight.Add(-1)
				return CheckResult{
					Status:       StatusPassed,
					CheckedScope: []string{n},
				}, nil
			},
		})
	}

	engine, _ := NewEngine(reg)
	policy, _ := PresetPolicy(ModeFast)
	policy.Budget.MaxConcurrency = 2
	policy.RequiredValidators = names

	report, err := engine.Evaluate(context.Background(), policy, Input{TurnID: "conc"})
	if err != nil {
		t.Fatalf("Evaluate error: %v", err)
	}
	if report.Outcome != OutcomeAccepted {
		t.Fatalf("Outcome = %q, want accepted", report.Outcome)
	}
	if got := maxInFlight.Load(); got > 2 {
		t.Fatalf("max concurrent validators = %d, want <= 2", got)
	}
	if len(report.Checks) != len(names) {
		t.Fatalf("len(Checks) = %d, want %d", len(report.Checks), len(names))
	}
	for i, want := range names {
		if report.Checks[i].Validator != want {
			t.Fatalf("Checks[%d].Validator = %q, want %q", i, report.Checks[i].Validator, want)
		}
	}
}

func TestEngineConcurrentIndependentTurnsRace(t *testing.T) {
	reg := NewRegistry()
	reg.MustRegister(&mockValidator{
		name:          "v1",
		deterministic: true,
		fn: func(_ context.Context, vctx ValidatorContext, in Input) (CheckResult, error) {
			if err := vctx.Budget.ConsumeTokens(10); err != nil {
				return CheckResult{}, err
			}
			return CheckResult{
				Status:       StatusPassed,
				CheckedScope: []string{"v1:" + in.TurnID},
			}, nil
		},
	})
	reg.MustRegister(&mockValidator{
		name:          "v2",
		deterministic: true,
		fn: func(_ context.Context, vctx ValidatorContext, in Input) (CheckResult, error) {
			if err := vctx.Budget.ConsumeTokens(15); err != nil {
				return CheckResult{}, err
			}
			return CheckResult{
				Status:       StatusPassed,
				CheckedScope: []string{"v2:" + in.TurnID},
			}, nil
		},
	})

	obs := &recordingObserver{}
	engine, _ := NewEngine(reg, WithObserver(obs))
	policy, _ := PresetPolicy(ModeBalanced)
	policy.RequiredValidators = []string{"v1", "v2"}

	const turns = 20
	var wg sync.WaitGroup
	errs := make(chan error, turns)
	for i := range turns {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			turnID := fmt.Sprintf("turn-%d", idx)
			rep, err := engine.Evaluate(context.Background(), policy, Input{
				TurnID: turnID,
				Auth:   mockAuth{actorID: fmt.Sprintf("user-%d", idx), scopeID: "proj-1"},
			})
			if err != nil {
				errs <- fmt.Errorf("%s: %w", turnID, err)
				return
			}
			if rep.Outcome != OutcomeAccepted {
				errs <- fmt.Errorf("%s: outcome=%q", turnID, rep.Outcome)
				return
			}
			if rep.Usage.Tokens != 25 {
				errs <- fmt.Errorf("%s: tokens=%d want 25", turnID, rep.Usage.Tokens)
				return
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestReportJSONSerialization(t *testing.T) {
	reg := NewRegistry()
	reg.MustRegister(&mockValidator{
		name:          "schema",
		deterministic: true,
		fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
			return CheckResult{
				Status:       StatusPassed,
				CheckedScope: []string{"json_schema"},
			}, nil
		},
	})

	fixed := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	engine, _ := NewEngine(reg, WithClock(func() time.Time { return fixed }))
	policy, _ := PresetPolicy(ModeFast)
	policy.RequiredValidators = []string{"schema"}

	report, err := engine.Evaluate(context.Background(), policy, Input{TurnID: "ser-1"})
	if err != nil {
		t.Fatalf("Evaluate error: %v", err)
	}

	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("json.Marshal(report) error: %v", err)
	}

	var decoded Report
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(report) error: %v", err)
	}
	if decoded.PolicyVersion != PolicyVersion {
		t.Fatalf("PolicyVersion = %q, want %q", decoded.PolicyVersion, PolicyVersion)
	}
	if decoded.Outcome != OutcomeAccepted {
		t.Fatalf("Outcome = %q, want accepted", decoded.Outcome)
	}
	if len(decoded.Checks) != 1 || decoded.Checks[0].Validator != "schema" {
		t.Fatalf("unexpected decoded checks: %+v", decoded.Checks)
	}
}

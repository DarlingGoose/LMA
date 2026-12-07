package reliability

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Option configures an Engine instance.
type Option func(*Engine)

// WithExecutor injects the authorized ModelExecutor used by model-assisted validators.
func WithExecutor(exec ModelExecutor) Option {
	return func(e *Engine) {
		e.executor = exec
	}
}

// WithResolver injects the authorized ModelResolver used for workload routing.
func WithResolver(resolver ModelResolver) Option {
	return func(e *Engine) {
		e.resolver = resolver
	}
}

// WithObserver injects an Observer for privacy-safe operational lifecycle hooks.
func WithObserver(obs Observer) Option {
	return func(e *Engine) {
		if obs != nil {
			e.observer = obs
		}
	}
}

// WithClock overrides the clock used for timestamps and duration accounting.
func WithClock(clock func() time.Time) Option {
	return func(e *Engine) {
		if clock != nil {
			e.clock = clock
		}
	}
}

// Engine evaluates candidate turn outputs against a resolved Policy using
// registered validators and shared per-turn budgets.
// Engine is safe for concurrent use across independent turns.
type Engine struct {
	registry *Registry
	executor ModelExecutor
	resolver ModelResolver
	observer Observer
	clock    func() time.Time
}

// NewEngine constructs an Engine backed by registry and optional dependencies.
func NewEngine(registry *Registry, opts ...Option) (*Engine, error) {
	if registry == nil {
		registry = NewRegistry()
	}
	e := &Engine{
		registry: registry,
		observer: NopObserver{},
		clock:    time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	return e, nil
}

// Evaluate runs reliability validation for a single turn under policy.
//
// Execution errors (invalid policy, unknown validators, cancellation, auth/privacy
// denials, exhausted budgets, required validator execution errors, or skipped
// required checks) return both a populated Report (with OutcomeError) and a
// non-nil *Error.
//
// Completed evaluations with content findings (passed, failed, unverifiable)
// return a populated Report reflecting the policy decision and a nil error.
func (e *Engine) Evaluate(ctx context.Context, policy Policy, in Input) (Report, error) {
	startedAt := e.clock().UTC()
	report := Report{
		PolicyVersion: PolicyVersion,
		Mode:          policy.Mode,
		Profile:       policy.Profile,
		Delivery:      policy.Delivery,
		StartedAt:     startedAt,
		Checks:        []CheckResult{},
	}

	if err := policy.Validate(); err != nil {
		return e.finishError(ctx, report, EventMeta{
			TurnID:        in.TurnID,
			PolicyVersion: PolicyVersion,
			Mode:          policy.Mode,
			Profile:       policy.Profile,
		}, nil, err)
	}
	if in.Profile != "" && !in.Profile.Valid() {
		err := NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid input profile %q", in.Profile))
		return e.finishError(ctx, report, EventMeta{
			TurnID:        in.TurnID,
			PolicyVersion: PolicyVersion,
			Mode:          policy.Mode,
			Profile:       policy.Profile,
		}, nil, err)
	}
	if in.Profile == "" {
		in.Profile = policy.Profile
	} else {
		report.Profile = in.Profile
	}

	meta := EventMeta{
		TurnID:        in.TurnID,
		PolicyVersion: PolicyVersion,
		Mode:          policy.Mode,
		Profile:       report.Profile,
	}
	e.observer.OnEvaluationStart(ctx, meta)

	// Off mode performs no extra checks or model inference while leaving
	// existing security/authorization checks untouched.
	if policy.Mode == ModeOff {
		report.Outcome = OutcomeBypassed
		report.UncheckedScope = []string{"reliability_off"}
		return e.finishReport(ctx, report, meta, nil), nil
	}

	plan, err := e.registry.Plan(policy.RequiredValidators, policy.OptionalValidators)
	if err != nil {
		return e.finishError(ctx, report, meta, nil, err)
	}
	for _, check := range plan {
		report.PlannedChecks = append(report.PlannedChecks, check.Name)
	}
	claimCount := len(in.Claims)
	report.ExtractedClaims = &claimCount
	if containsString(policy.RequiredValidators, ValidatorNameToolReceipts) || containsString(policy.OptionalValidators, ValidatorNameToolReceipts) {
		actions, receipts := len(extractActionClaims(in)), len(extractToolReceipts(in))
		report.ActionClaims, report.ToolReceipts = &actions, &receipts
	}

	tracker := NewBudgetTracker(policy.Budget, e.clock)
	evalCtx, cancel := tracker.WithDeadline(ctx)
	defer cancel()

	if err := ctx.Err(); err != nil {
		return e.finishError(ctx, report, meta, tracker, wrapContextError(err))
	}

	if evBytes := in.TotalEvidenceBytes(); evBytes > 0 {
		if err := tracker.ConsumeEvidenceBytes(evBytes); err != nil {
			report.BudgetExceeded = true
			return e.finishError(ctx, report, meta, tracker, err)
		}
	}

	vctx := ValidatorContext{
		Policy:   policy,
		Budget:   tracker,
		Executor: e.executor,
		Resolver: e.resolver,
		Auth:     in.Auth,
	}

	results := e.executePlan(evalCtx, ctx, vctx, plan, in)
	for _, res := range results {
		e.observer.OnCheckComplete(ctx, meta, CheckSummary{
			Validator:  res.Validator,
			Required:   res.Required,
			Status:     res.Status,
			IssueCount: len(res.Issues),
			DurationMS: res.DurationMS,
			ErrorCode:  res.ErrorCode,
			Usage:      res.Usage,
		})
	}

	report.Checks = results
	for _, result := range results {
		if result.Status == StatusSkipped {
			report.SkippedChecks = append(report.SkippedChecks, result.Validator)
		} else {
			report.ExecutedChecks = append(report.ExecutedChecks, result.Validator)
		}
	}
	report.Usage = tracker.Usage()
	report.BudgetExceeded = tracker.Exceeded()

	checkedScope, uncheckedScope, issues := aggregateChecks(results)
	report.CheckedScope = checkedScope
	report.UncheckedScope = uncheckedScope
	report.Issues = issues
	if (policy.Mode == ModeBalanced || policy.Mode == ModeStrict) && !semanticApplicable(policy.Profile) {
		report.UncheckedScope = appendUniqueString(report.UncheckedScope, "semantic_not_applicable_profile:"+string(policy.Profile))
	}
	for _, lim := range in.ClaimCoverageLimitations {
		report.UncheckedScope = appendUniqueString(report.UncheckedScope, lim)
	}

	outcome, failureAction, evalErr := decideOutcome(ctx, policy, results, tracker)
	report.Outcome = outcome
	report.FailureAction = failureAction

	if evalErr != nil {
		code := CodeOf(evalErr)
		report.ErrorCode = code
		report.ErrorMessage = evalErr.Error()
		if code == ErrCodeBudgetExhausted {
			report.BudgetExceeded = true
		}
		if code == ErrCodeRequiredCheckSkipped {
			report.Issues = append(report.Issues, Issue{
				Code:     string(ErrCodeRequiredCheckSkipped),
				Severity: SeverityError,
				Message:  evalErr.Error(),
			})
		}
		return e.finishReport(ctx, report, meta, tracker), evalErr
	}

	return e.finishReport(ctx, report, meta, tracker), nil
}

func (e *Engine) executePlan(
	evalCtx context.Context,
	parentCtx context.Context,
	vctx ValidatorContext,
	plan []PlannedCheck,
	in Input,
) []CheckResult {
	if len(plan) == 0 {
		return []CheckResult{}
	}

	concurrency := vctx.Policy.Budget.EffectiveConcurrency()
	if concurrency <= 1 || len(plan) == 1 {
		return e.executeSequential(evalCtx, parentCtx, vctx, plan, in)
	}
	return e.executeConcurrent(evalCtx, parentCtx, vctx, plan, in, concurrency)
}

func (e *Engine) executeSequential(
	evalCtx context.Context,
	parentCtx context.Context,
	vctx ValidatorContext,
	plan []PlannedCheck,
	in Input,
) []CheckResult {
	results := make([]CheckResult, 0, len(plan))
	for _, planned := range plan {
		res, stop := e.runSingleCheck(evalCtx, parentCtx, vctx, planned, in)
		results = append(results, res)
		if stop {
			break
		}
	}
	return results
}

func (e *Engine) executeConcurrent(
	evalCtx context.Context,
	parentCtx context.Context,
	vctx ValidatorContext,
	plan []PlannedCheck,
	in Input,
	concurrency int,
) []CheckResult {
	runCtx, runCancel := context.WithCancel(evalCtx)
	defer runCancel()

	results := make([]CheckResult, len(plan))
	ran := make([]bool, len(plan))
	sem := make(chan struct{}, concurrency)

	var wg sync.WaitGroup
loop:
	for idx, planned := range plan {
		if runCtx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-runCtx.Done():
			break loop
		}
		if runCtx.Err() != nil {
			<-sem
			break
		}

		wg.Add(1)
		go func(i int, p PlannedCheck) {
			defer wg.Done()
			defer func() { <-sem }()
			res, stop := e.runSingleCheck(runCtx, parentCtx, vctx, p, in)
			results[i] = res
			ran[i] = true
			if stop {
				runCancel()
			}
		}(idx, planned)
	}
	wg.Wait()

	compact := make([]CheckResult, 0, len(plan))
	for i := range results {
		if ran[i] {
			compact = append(compact, results[i])
		}
	}
	return compact
}

func (e *Engine) runSingleCheck(
	evalCtx context.Context,
	parentCtx context.Context,
	vctx ValidatorContext,
	planned PlannedCheck,
	in Input,
) (CheckResult, bool) {
	if !planned.Validator.Deterministic() && !vctx.Policy.AllowModelVerification {
		return CheckResult{
			Validator:      planned.Name,
			Required:       planned.Required,
			Status:         StatusSkipped,
			Summary:        "model verification disabled by policy",
			UncheckedScope: []string{planned.Name + ":model_verification_disabled"},
		}, false
	}

	if err := parentCtx.Err(); err != nil {
		werr := wrapContextError(err)
		return CheckResult{
			Validator:    planned.Name,
			Required:     planned.Required,
			Status:       StatusError,
			ErrorCode:    CodeOf(werr),
			ErrorMessage: werr.Error(),
		}, true
	}

	if err := vctx.Budget.CheckDuration(); err != nil {
		return CheckResult{
			Validator:    planned.Name,
			Required:     planned.Required,
			Status:       StatusError,
			ErrorCode:    CodeOf(err),
			ErrorMessage: err.Error(),
		}, true
	}

	if err := evalCtx.Err(); err != nil {
		werr := classifyEvalContextErr(evalCtx, parentCtx, vctx.Budget)
		return CheckResult{
			Validator:    planned.Name,
			Required:     planned.Required,
			Status:       StatusError,
			ErrorCode:    CodeOf(werr),
			ErrorMessage: werr.Error(),
		}, true
	}

	checkStart := e.clock().UTC()
	res, err := planned.Validator.Validate(evalCtx, vctx, in)
	dur := e.clock().UTC().Sub(checkStart)
	if dur < 0 {
		dur = 0
	}

	res.Validator = planned.Name
	res.Required = planned.Required
	res.DurationMS = dur.Milliseconds()

	if err != nil {
		code := CodeOf(err)
		if errors.Is(err, context.DeadlineExceeded) && parentCtx.Err() == nil && vctx.Policy.Budget.MaxDuration > 0 {
			code = ErrCodeBudgetExhausted
		}
		res.Status = StatusError
		res.ErrorCode = code
		res.ErrorMessage = err.Error()
		return res, isFatalExecutionCode(code)
	}

	if !res.Status.Valid() {
		invalidStatus := res.Status
		res.Status = StatusError
		res.ErrorCode = ErrCodeValidatorError
		res.ErrorMessage = fmt.Sprintf("validator %q returned invalid status %q", planned.Name, invalidStatus)
	}

	for i := range res.Issues {
		if res.Issues[i].Validator == "" {
			res.Issues[i].Validator = planned.Name
		}
	}

	if res.Status == StatusSkipped && len(res.UncheckedScope) == 0 {
		res.UncheckedScope = []string{planned.Name + ":skipped"}
	}

	return res, false
}

func decideOutcome(
	parentCtx context.Context,
	policy Policy,
	results []CheckResult,
	tracker *BudgetTracker,
) (Outcome, FailureAction, error) {
	if err := parentCtx.Err(); err != nil {
		return OutcomeError, "", wrapContextError(err)
	}

	for _, res := range results {
		if res.Status != StatusError {
			continue
		}
		switch res.ErrorCode {
		case ErrCodeCanceled, ErrCodeDeadlineExceeded,
			ErrCodeAuthDenied, ErrCodeCrossDeviceDenied, ErrCodePrivacyDenied,
			ErrCodeBudgetExhausted:
			return OutcomeError, "", &Error{
				Code:      res.ErrorCode,
				Validator: res.Validator,
				Message:   res.ErrorMessage,
			}
		}
	}

	if tracker != nil && tracker.Exceeded() {
		return OutcomeError, "", NewError(ErrCodeBudgetExhausted, "turn reliability budget exhausted")
	}

	// Required check execution errors.
	for _, res := range results {
		if res.Required && res.Status == StatusError {
			code := res.ErrorCode
			if code == "" {
				code = ErrCodeValidatorError
			}
			return OutcomeError, "", &Error{
				Code:      code,
				Validator: res.Validator,
				Message:   res.ErrorMessage,
			}
		}
	}

	// Required checks cannot be silently skipped.
	for _, res := range results {
		if res.Required && res.Status == StatusSkipped {
			return OutcomeError, "", &Error{
				Code:      ErrCodeRequiredCheckSkipped,
				Validator: res.Validator,
				Message:   fmt.Sprintf("required validator %q was skipped", res.Validator),
			}
		}
	}

	// Required check content findings: failure takes precedence over unverifiable.
	for _, res := range results {
		if res.Required && res.Status == StatusFailed {
			return actionToOutcome(policy.OnFailure), policy.OnFailure, nil
		}
	}
	for _, res := range results {
		if res.Required && res.Status == StatusUnverifiable {
			return actionToOutcome(policy.OnUnverifiable), policy.OnUnverifiable, nil
		}
	}

	// Optional check findings surface as warnings without failing the turn.
	for _, res := range results {
		if !res.Required && (res.Status == StatusFailed || res.Status == StatusUnverifiable || res.Status == StatusError) {
			return OutcomeAcceptedWithWarnings, "", nil
		}
	}

	return OutcomeAccepted, "", nil
}

func actionToOutcome(action FailureAction) Outcome {
	switch action {
	case FailureActionAccept:
		return OutcomeAccepted
	case FailureActionWarn:
		return OutcomeAcceptedWithWarnings
	case FailureActionRepair:
		return OutcomeNeedsRepair
	case FailureActionAbstain:
		return OutcomeAbstained
	case FailureActionReject:
		return OutcomeRejected
	default:
		return OutcomeError
	}
}

func aggregateChecks(results []CheckResult) (checked, unchecked []string, issues []Issue) {
	checkedSeen := make(map[string]struct{})
	uncheckedSeen := make(map[string]struct{})

	for _, res := range results {
		for _, scope := range res.CheckedScope {
			if scope == "" {
				continue
			}
			if _, ok := checkedSeen[scope]; !ok {
				checkedSeen[scope] = struct{}{}
				checked = append(checked, scope)
			}
		}
		for _, scope := range res.UncheckedScope {
			if scope == "" {
				continue
			}
			if _, ok := uncheckedSeen[scope]; !ok {
				uncheckedSeen[scope] = struct{}{}
				unchecked = append(unchecked, scope)
			}
		}
		if res.Status == StatusError {
			scope := res.Validator + ":error"
			if _, ok := uncheckedSeen[scope]; !ok {
				uncheckedSeen[scope] = struct{}{}
				unchecked = append(unchecked, scope)
			}
		}
		issues = append(issues, res.Issues...)
	}
	return checked, unchecked, issues
}

func (e *Engine) finishError(
	ctx context.Context,
	report Report,
	meta EventMeta,
	tracker *BudgetTracker,
	err error,
) (Report, error) {
	code := CodeOf(err)
	report.Outcome = OutcomeError
	report.ErrorCode = code
	report.ErrorMessage = err.Error()
	if code == ErrCodeBudgetExhausted {
		report.BudgetExceeded = true
	}
	return e.finishReport(ctx, report, meta, tracker), err
}

func (e *Engine) finishReport(
	ctx context.Context,
	report Report,
	meta EventMeta,
	tracker *BudgetTracker,
) Report {
	completedAt := e.clock().UTC()
	report.CompletedAt = completedAt
	dur := completedAt.Sub(report.StartedAt)
	if dur < 0 {
		dur = 0
	}
	report.DurationMS = dur.Milliseconds()
	if tracker != nil {
		report.Usage = tracker.Usage()
		report.BudgetExceeded = report.BudgetExceeded || tracker.Exceeded()
	}

	e.observer.OnEvaluationComplete(ctx, meta, ReportSummary{
		Outcome:        report.Outcome,
		FailureAction:  report.FailureAction,
		CheckCount:     len(report.Checks),
		IssueCount:     len(report.Issues),
		DurationMS:     report.DurationMS,
		BudgetExceeded: report.BudgetExceeded,
		ErrorCode:      report.ErrorCode,
		Usage:          report.Usage,
	})
	return report
}

func wrapContextError(err error) *Error {
	if errors.Is(err, context.Canceled) {
		return WrapError(ErrCodeCanceled, "reliability evaluation canceled", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return WrapError(ErrCodeDeadlineExceeded, "reliability evaluation deadline exceeded", err)
	}
	return WrapError(ErrCodeValidatorError, "context error", err)
}

func classifyEvalContextErr(evalCtx, parentCtx context.Context, tracker *BudgetTracker) *Error {
	if parentErr := parentCtx.Err(); parentErr != nil {
		return wrapContextError(parentErr)
	}
	if errors.Is(evalCtx.Err(), context.DeadlineExceeded) && tracker != nil && tracker.Limits().MaxDuration > 0 {
		return WrapError(ErrCodeBudgetExhausted, "duration budget exceeded", evalCtx.Err())
	}
	return wrapContextError(evalCtx.Err())
}

func isFatalExecutionCode(code ErrorCode) bool {
	switch code {
	case ErrCodeCanceled,
		ErrCodeDeadlineExceeded,
		ErrCodeAuthDenied,
		ErrCodeCrossDeviceDenied,
		ErrCodePrivacyDenied,
		ErrCodeBudgetExhausted:
		return true
	default:
		return false
	}
}

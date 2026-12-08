package reliability

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Budget defines hard resource ceilings for a reliability evaluation turn.
// Zero values for countable resources (MaxModelCalls, MaxRepairs, MaxTokens,
// MaxEvidenceBytes) mean zero allowance for that resource.
// MaxDuration == 0 means no engine-imposed duration ceiling beyond ctx.
// MaxConcurrency <= 0 defaults to 1 (sequential deterministic execution).
type Budget struct {
	MaxModelCalls             int           `json:"max_model_calls"`
	MaxRepairs                int           `json:"max_repairs"`
	MaxTokens                 int           `json:"max_tokens"`
	MaxEvidenceBytes          int           `json:"max_evidence_bytes"`
	MaxDuration               time.Duration `json:"max_duration"`
	MaxConcurrency            int           `json:"max_concurrency"`
	MaxRetrievalRounds        int           `json:"max_retrieval_rounds,omitempty"`
	MaxRetrievalToolCalls     int           `json:"max_retrieval_tool_calls,omitempty"`
	MaxRetrievalEvidenceBytes int           `json:"max_retrieval_evidence_bytes,omitempty"`
}

// Validate checks that all budget limits are non-negative.
func (b Budget) Validate() error {
	if b.MaxModelCalls < 0 {
		return NewError(ErrCodeInvalidConfig, "budget max_model_calls cannot be negative")
	}
	if b.MaxRepairs < 0 {
		return NewError(ErrCodeInvalidConfig, "budget max_repairs cannot be negative")
	}
	if b.MaxTokens < 0 {
		return NewError(ErrCodeInvalidConfig, "budget max_tokens cannot be negative")
	}
	if b.MaxEvidenceBytes < 0 {
		return NewError(ErrCodeInvalidConfig, "budget max_evidence_bytes cannot be negative")
	}
	if b.MaxDuration < 0 {
		return NewError(ErrCodeInvalidConfig, "budget max_duration cannot be negative")
	}
	if b.MaxConcurrency < 0 {
		return NewError(ErrCodeInvalidConfig, "budget max_concurrency cannot be negative")
	}
	if b.MaxRetrievalRounds < 0 {
		return NewError(ErrCodeInvalidConfig, "budget max_retrieval_rounds cannot be negative")
	}
	if b.MaxRetrievalToolCalls < 0 {
		return NewError(ErrCodeInvalidConfig, "budget max_retrieval_tool_calls cannot be negative")
	}
	if b.MaxRetrievalEvidenceBytes < 0 {
		return NewError(ErrCodeInvalidConfig, "budget max_retrieval_evidence_bytes cannot be negative")
	}
	return nil
}

// EffectiveConcurrency returns the bounded concurrency limit (>= 1).
func (b Budget) EffectiveConcurrency() int {
	if b.MaxConcurrency <= 0 {
		return 1
	}
	return b.MaxConcurrency
}

// BudgetOverride carries optional pointer fields so callers can distinguish
// omitted values (nil) from explicit zero limits.
type BudgetOverride struct {
	MaxModelCalls             *int           `json:"max_model_calls,omitempty"`
	MaxRepairs                *int           `json:"max_repairs,omitempty"`
	MaxTokens                 *int           `json:"max_tokens,omitempty"`
	MaxEvidenceBytes          *int           `json:"max_evidence_bytes,omitempty"`
	MaxDuration               *time.Duration `json:"max_duration,omitempty"`
	MaxConcurrency            *int           `json:"max_concurrency,omitempty"`
	MaxRetrievalRounds        *int           `json:"max_retrieval_rounds,omitempty"`
	MaxRetrievalToolCalls     *int           `json:"max_retrieval_tool_calls,omitempty"`
	MaxRetrievalEvidenceBytes *int           `json:"max_retrieval_evidence_bytes,omitempty"`
}

// Validate ensures no explicit override value is negative.
func (o *BudgetOverride) Validate() error {
	if o == nil {
		return nil
	}
	if o.MaxModelCalls != nil && *o.MaxModelCalls < 0 {
		return NewError(ErrCodeInvalidConfig, "budget override max_model_calls cannot be negative")
	}
	if o.MaxRepairs != nil && *o.MaxRepairs < 0 {
		return NewError(ErrCodeInvalidConfig, "budget override max_repairs cannot be negative")
	}
	if o.MaxTokens != nil && *o.MaxTokens < 0 {
		return NewError(ErrCodeInvalidConfig, "budget override max_tokens cannot be negative")
	}
	if o.MaxEvidenceBytes != nil && *o.MaxEvidenceBytes < 0 {
		return NewError(ErrCodeInvalidConfig, "budget override max_evidence_bytes cannot be negative")
	}
	if o.MaxDuration != nil && *o.MaxDuration < 0 {
		return NewError(ErrCodeInvalidConfig, "budget override max_duration cannot be negative")
	}
	if o.MaxConcurrency != nil && *o.MaxConcurrency < 0 {
		return NewError(ErrCodeInvalidConfig, "budget override max_concurrency cannot be negative")
	}
	if o.MaxRetrievalRounds != nil && *o.MaxRetrievalRounds < 0 {
		return NewError(ErrCodeInvalidConfig, "budget override max_retrieval_rounds cannot be negative")
	}
	if o.MaxRetrievalToolCalls != nil && *o.MaxRetrievalToolCalls < 0 {
		return NewError(ErrCodeInvalidConfig, "budget override max_retrieval_tool_calls cannot be negative")
	}
	if o.MaxRetrievalEvidenceBytes != nil && *o.MaxRetrievalEvidenceBytes < 0 {
		return NewError(ErrCodeInvalidConfig, "budget override max_retrieval_evidence_bytes cannot be negative")
	}
	return nil
}

// BudgetTracker provides concurrency-safe shared accounting for a single turn.
type BudgetTracker struct {
	mu        sync.Mutex
	limits    Budget
	usage     Usage
	startedAt time.Time
	clock     func() time.Time
	exceeded  bool
}

// NewBudgetTracker creates a new tracker for the given limits.
func NewBudgetTracker(limits Budget, clock func() time.Time) *BudgetTracker {
	if clock == nil {
		clock = time.Now
	}
	return &BudgetTracker{
		limits:    limits,
		startedAt: clock().UTC(),
		clock:     clock,
	}
}

// Limits returns the configured budget ceilings.
func (t *BudgetTracker) Limits() Budget {
	return t.limits
}

// WithDeadline derives a bounded context using the remaining duration budget.
// If MaxDuration == 0, it returns ctx and a no-op cancel func.
func (t *BudgetTracker) WithDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if t.limits.MaxDuration <= 0 {
		return ctx, func() {}
	}
	t.mu.Lock()
	remaining := t.startedAt.Add(t.limits.MaxDuration).Sub(t.clock().UTC())
	t.mu.Unlock()
	if remaining < 0 {
		remaining = 0
	}
	return context.WithTimeout(ctx, remaining)
}

// CheckDuration verifies that elapsed turn time has not exceeded MaxDuration.
func (t *BudgetTracker) CheckDuration() error {
	if t.limits.MaxDuration <= 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	elapsed := t.clock().UTC().Sub(t.startedAt)
	if elapsed > t.limits.MaxDuration {
		t.exceeded = true
		return NewError(ErrCodeBudgetExhausted, fmt.Sprintf("duration budget exceeded (%s > %s)", elapsed, t.limits.MaxDuration))
	}
	return nil
}

// ConsumeModelCalls reserves n model calls against MaxModelCalls.
func (t *BudgetTracker) ConsumeModelCalls(n int) error {
	if n < 0 {
		return NewError(ErrCodeInvalidConfig, "cannot consume negative model calls")
	}
	if n == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.usage.ModelCalls+n > t.limits.MaxModelCalls {
		t.exceeded = true
		return NewError(ErrCodeBudgetExhausted, fmt.Sprintf("model call budget exhausted (%d + %d > %d)", t.usage.ModelCalls, n, t.limits.MaxModelCalls))
	}
	t.usage.ModelCalls += n
	return nil
}

// ConsumeRepairs reserves n repair attempts against MaxRepairs.
func (t *BudgetTracker) ConsumeRepairs(n int) error {
	if n < 0 {
		return NewError(ErrCodeInvalidConfig, "cannot consume negative repairs")
	}
	if n == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.usage.Repairs+n > t.limits.MaxRepairs {
		t.exceeded = true
		return NewError(ErrCodeBudgetExhausted, fmt.Sprintf("repair budget exhausted (%d + %d > %d)", t.usage.Repairs, n, t.limits.MaxRepairs))
	}
	t.usage.Repairs += n
	return nil
}

// ConsumeTokens accounts for n tokens against MaxTokens.
func (t *BudgetTracker) ConsumeTokens(n int) error {
	if n < 0 {
		return NewError(ErrCodeInvalidConfig, "cannot consume negative tokens")
	}
	if n == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.usage.Tokens+n > t.limits.MaxTokens {
		t.exceeded = true
		return NewError(ErrCodeBudgetExhausted, fmt.Sprintf("token budget exhausted (%d + %d > %d)", t.usage.Tokens, n, t.limits.MaxTokens))
	}
	t.usage.Tokens += n
	return nil
}

// ConsumeEvidenceBytes accounts for n evidence bytes against MaxEvidenceBytes.
func (t *BudgetTracker) ConsumeEvidenceBytes(n int) error {
	if n < 0 {
		return NewError(ErrCodeInvalidConfig, "cannot consume negative evidence bytes")
	}
	if n == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.usage.EvidenceBytes+n > t.limits.MaxEvidenceBytes {
		t.exceeded = true
		return NewError(ErrCodeBudgetExhausted, fmt.Sprintf("evidence byte budget exhausted (%d + %d > %d)", t.usage.EvidenceBytes, n, t.limits.MaxEvidenceBytes))
	}
	t.usage.EvidenceBytes += n
	return nil
}

// Usage returns a snapshot of cumulative resource consumption.
func (t *BudgetTracker) Usage() Usage {
	t.mu.Lock()
	defer t.mu.Unlock()
	u := t.usage
	elapsed := t.clock().UTC().Sub(t.startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	u.DurationMS = elapsed.Milliseconds()
	return u
}

// ConsumeRetrievalRounds reserves n retrieval rounds against MaxRetrievalRounds.
func (t *BudgetTracker) ConsumeRetrievalRounds(n int) error {
	if n < 0 {
		return NewError(ErrCodeInvalidConfig, "cannot consume negative retrieval rounds")
	}
	if n == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.usage.RetrievalRounds+n > t.limits.MaxRetrievalRounds {
		t.exceeded = true
		return NewError(ErrCodeBudgetExhausted, fmt.Sprintf("retrieval round budget exhausted (%d + %d > %d)", t.usage.RetrievalRounds, n, t.limits.MaxRetrievalRounds))
	}
	t.usage.RetrievalRounds += n
	return nil
}

// ConsumeRetrievalToolCalls reserves n retrieval tool calls against MaxRetrievalToolCalls.
func (t *BudgetTracker) ConsumeRetrievalToolCalls(n int) error {
	if n < 0 {
		return NewError(ErrCodeInvalidConfig, "cannot consume negative retrieval tool calls")
	}
	if n == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.usage.RetrievalToolCalls+n > t.limits.MaxRetrievalToolCalls {
		t.exceeded = true
		return NewError(ErrCodeBudgetExhausted, fmt.Sprintf("retrieval tool call budget exhausted (%d + %d > %d)", t.usage.RetrievalToolCalls, n, t.limits.MaxRetrievalToolCalls))
	}
	t.usage.RetrievalToolCalls += n
	return nil
}

// ConsumeRetrievalBytes accounts for n newly retrieved bytes against MaxRetrievalEvidenceBytes.
func (t *BudgetTracker) ConsumeRetrievalBytes(n int) error {
	if n < 0 {
		return NewError(ErrCodeInvalidConfig, "cannot consume negative retrieval bytes")
	}
	if n == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.usage.RetrievalBytes+n > t.limits.MaxRetrievalEvidenceBytes {
		t.exceeded = true
		return NewError(ErrCodeBudgetExhausted, fmt.Sprintf("retrieval evidence byte budget exhausted (%d + %d > %d)", t.usage.RetrievalBytes, n, t.limits.MaxRetrievalEvidenceBytes))
	}
	t.usage.RetrievalBytes += n
	return nil
}

// Remaining returns the remaining headroom for each budgeted resource.
func (t *BudgetTracker) Remaining() Budget {
	t.mu.Lock()
	defer t.mu.Unlock()
	rem := Budget{
		MaxModelCalls:             max(0, t.limits.MaxModelCalls-t.usage.ModelCalls),
		MaxRepairs:                max(0, t.limits.MaxRepairs-t.usage.Repairs),
		MaxTokens:                 max(0, t.limits.MaxTokens-t.usage.Tokens),
		MaxEvidenceBytes:          max(0, t.limits.MaxEvidenceBytes-t.usage.EvidenceBytes),
		MaxConcurrency:            t.limits.EffectiveConcurrency(),
		MaxRetrievalRounds:        max(0, t.limits.MaxRetrievalRounds-t.usage.RetrievalRounds),
		MaxRetrievalToolCalls:     max(0, t.limits.MaxRetrievalToolCalls-t.usage.RetrievalToolCalls),
		MaxRetrievalEvidenceBytes: max(0, t.limits.MaxRetrievalEvidenceBytes-t.usage.RetrievalBytes),
	}
	if t.limits.MaxDuration > 0 {
		elapsed := t.clock().UTC().Sub(t.startedAt)
		if elapsed < t.limits.MaxDuration {
			rem.MaxDuration = t.limits.MaxDuration - elapsed
		}
	}
	return rem
}

// Exceeded reports whether any budget limit was exceeded during the turn.
func (t *BudgetTracker) Exceeded() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.exceeded
}

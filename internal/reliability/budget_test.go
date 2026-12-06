package reliability

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBudgetTrackerLimitsAndAccounting(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	tracker := NewBudgetTracker(Budget{
		MaxModelCalls:    2,
		MaxRepairs:       1,
		MaxTokens:        100,
		MaxEvidenceBytes: 512,
		MaxDuration:      5 * time.Second,
		MaxConcurrency:   2,
	}, clock)

	if err := tracker.ConsumeModelCalls(1); err != nil {
		t.Fatalf("ConsumeModelCalls(1) unexpected error: %v", err)
	}
	if err := tracker.ConsumeModelCalls(1); err != nil {
		t.Fatalf("ConsumeModelCalls(1) second call unexpected error: %v", err)
	}
	if err := tracker.ConsumeModelCalls(1); CodeOf(err) != ErrCodeBudgetExhausted {
		t.Fatalf("expected ErrCodeBudgetExhausted, got %v", err)
	}
	if !tracker.Exceeded() {
		t.Fatalf("expected Exceeded()=true after exhaustion")
	}

	if err := tracker.ConsumeRepairs(1); err != nil {
		t.Fatalf("ConsumeRepairs(1) unexpected error: %v", err)
	}
	if err := tracker.ConsumeRepairs(1); CodeOf(err) != ErrCodeBudgetExhausted {
		t.Fatalf("expected ErrCodeBudgetExhausted for repairs, got %v", err)
	}

	if err := tracker.ConsumeTokens(60); err != nil {
		t.Fatalf("ConsumeTokens(60) unexpected error: %v", err)
	}
	if err := tracker.ConsumeTokens(41); CodeOf(err) != ErrCodeBudgetExhausted {
		t.Fatalf("expected ErrCodeBudgetExhausted for tokens, got %v", err)
	}

	if err := tracker.ConsumeEvidenceBytes(512); err != nil {
		t.Fatalf("ConsumeEvidenceBytes(512) unexpected error: %v", err)
	}
	if err := tracker.ConsumeEvidenceBytes(1); CodeOf(err) != ErrCodeBudgetExhausted {
		t.Fatalf("expected ErrCodeBudgetExhausted for evidence bytes, got %v", err)
	}

	if err := tracker.ConsumeTokens(-1); CodeOf(err) != ErrCodeInvalidConfig {
		t.Fatalf("expected ErrCodeInvalidConfig for negative tokens, got %v", err)
	}

	now = now.Add(3 * time.Second)
	if err := tracker.CheckDuration(); err != nil {
		t.Fatalf("CheckDuration at 3s unexpected error: %v", err)
	}
	rem := tracker.Remaining()
	if rem.MaxDuration != 2*time.Second {
		t.Fatalf("remaining duration = %s, want 2s", rem.MaxDuration)
	}
	if rem.MaxTokens != 40 {
		t.Fatalf("remaining tokens = %d, want 40", rem.MaxTokens)
	}

	now = now.Add(3 * time.Second)
	if err := tracker.CheckDuration(); CodeOf(err) != ErrCodeBudgetExhausted {
		t.Fatalf("expected ErrCodeBudgetExhausted at 6s, got %v", err)
	}

	usage := tracker.Usage()
	if usage.ModelCalls != 2 || usage.Repairs != 1 || usage.Tokens != 60 || usage.EvidenceBytes != 512 || usage.DurationMS != 6000 {
		t.Fatalf("unexpected usage snapshot: %+v", usage)
	}
}

func TestBudgetTrackerZeroAllowanceRejectsConsumption(t *testing.T) {
	tracker := NewBudgetTracker(Budget{MaxModelCalls: 0}, time.Now)
	if err := tracker.ConsumeModelCalls(1); CodeOf(err) != ErrCodeBudgetExhausted {
		t.Fatalf("expected ErrCodeBudgetExhausted for zero allowance, got %v", err)
	}
}

func TestBudgetTrackerConcurrentAccounting(t *testing.T) {
	tracker := NewBudgetTracker(Budget{
		MaxModelCalls: 10,
		MaxTokens:     1000,
	}, time.Now)

	var succeeded atomic.Int32
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := tracker.ConsumeModelCalls(1); err == nil {
				succeeded.Add(1)
			}
			_ = tracker.ConsumeTokens(100)
		}()
	}
	wg.Wait()

	if got := succeeded.Load(); got != 10 {
		t.Fatalf("expected exactly 10 model call reservations, got %d", got)
	}
	u := tracker.Usage()
	if u.ModelCalls != 10 {
		t.Fatalf("Usage.ModelCalls = %d, want 10", u.ModelCalls)
	}
	if u.Tokens != 1000 {
		t.Fatalf("Usage.Tokens = %d, want 1000", u.Tokens)
	}
}

func TestIsRetryablePolicy(t *testing.T) {
	nonRetryable := []error{
		context.Canceled,
		context.DeadlineExceeded,
		NewError(ErrCodeCanceled, "canceled"),
		NewError(ErrCodeDeadlineExceeded, "deadline"),
		NewError(ErrCodeAuthDenied, "denied"),
		NewError(ErrCodeCrossDeviceDenied, "cross-device denied"),
		NewError(ErrCodePrivacyDenied, "privacy denied"),
		NewError(ErrCodeBudgetExhausted, "budget"),
		NewError(ErrCodeInvalidConfig, "bad config"),
		NewError(ErrCodeUnknownValidator, "unknown"),
		NewError(ErrCodeRequiredCheckSkipped, "skipped"),
	}
	for _, err := range nonRetryable {
		if IsRetryable(err) {
			t.Errorf("expected IsRetryable(%v) = false", err)
		}
	}

	if !IsRetryable(NewError(ErrCodeModelUnavailable, "transient")) {
		t.Errorf("expected ErrCodeModelUnavailable to be retryable")
	}
}

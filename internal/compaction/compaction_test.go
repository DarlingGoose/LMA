package compaction

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

type fixedCounter int

func (f fixedCounter) Count(s string) int { return len(s) / int(f) }

func TestBudgetsAcrossSmallAndLargeWindows(t *testing.T) {
	for _, window := range []int{1024, 2048, 4096, 8192, 131072, 262144} {
		b, err := Calculate("local-model", Policy{EffectiveWindow: window, AdvertisedWindow: window}, Parts{
			ProtectedInstructions: []string{"trusted system instructions"},
			ToolDefinitions:       []map[string]any{{"name": "search", "parameters": map[string]any{"query": "string"}}},
			CurrentRequest:        []string{"current user request"},
			History:               []string{"old answer"},
		}, nil)
		if err != nil {
			t.Fatalf("window %d: %v", window, err)
		}
		if b.Window != window || b.HistoryCapacity <= 0 || b.TriggerTokens <= b.TargetTokens {
			t.Fatalf("bad budget for %d: %+v", window, b)
		}
		if b.ProtectedTokens+b.ToolTokens+b.RequestTokens+b.OutputReservation+b.SafetyTokens+b.HistoryCapacity != window {
			t.Fatalf("budget does not sum to window %d: %+v", window, b)
		}
	}
}

func TestImpossibleBudgetAndEffectiveWindow(t *testing.T) {
	_, err := Calculate("model", Policy{EffectiveWindow: 1024, AdvertisedWindow: 128000, OutputReservation: 256}, Parts{ProtectedInstructions: []string{strings.Repeat("essential ", 2000)}}, nil)
	if !errors.Is(err, ErrImpossibleBudget) {
		t.Fatalf("protected content should fail explicitly: %v", err)
	}
	_, err = Calculate("model", Policy{EffectiveWindow: 4096, AdvertisedWindow: 2048}, Parts{}, nil)
	if !errors.Is(err, ErrImpossibleBudget) {
		t.Fatalf("invalid effective window should fail: %v", err)
	}
}

func TestCounterRegistryAndStrategyValidation(t *testing.T) {
	r := NewCounterRegistry()
	if err := r.RegisterPrefix("qwen", fixedCounter(2)); err != nil {
		t.Fatal(err)
	}
	if err := r.Register("qwen:small", fixedCounter(1)); err != nil {
		t.Fatal(err)
	}
	if got := r.ForModel("qwen:small").Count("abcd"); got != 4 {
		t.Fatalf("exact counter: %d", got)
	}
	if got := r.ForModel("qwen:large").Count("abcd"); got != 2 {
		t.Fatalf("prefix counter: %d", got)
	}
	in := Input{Items: []Item{
		{ID: "old-user", Role: "user", Class: Historical, Content: "old request", GroupID: "turn-1"},
		{ID: "old-answer", Role: "assistant", Class: Historical, Content: "old answer", GroupID: "turn-1"},
		{ID: "recent", Role: "user", Class: Recent, Content: "current request"},
	}, TargetTokens: 100, Counter: ConservativeCounter{}}
	strategy, ok := DefaultStrategies.Get("extractive_v1")
	if !ok {
		t.Fatal("missing default strategy")
	}
	out, err := strategy.Compact(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateResult(in, out); err != nil {
		t.Fatal(err)
	}
	out.CoveredIDs = []string{"old-user"}
	out.Retained = []Item{in.Items[1], in.Items[2]}
	if err := ValidateResult(in, out); err == nil {
		t.Fatal("split tool/turn group accepted")
	}
	out.CoveredIDs = []string{"old-answer"}
	out.Retained = []Item{in.Items[0], in.Items[2]}
	if err := ValidateResult(in, out); err == nil {
		t.Fatal("non-prefix compaction accepted")
	}
}

func TestRegistryConcurrentReadAndRegistration(t *testing.T) {
	r := NewRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = r.Get("extractive_v1"); _ = r.Register(ExtractiveStrategy{}) }()
	}
	wg.Wait()
	if _, ok := r.Get("extractive_v1"); !ok {
		t.Fatal("strategy lost under concurrency")
	}
}

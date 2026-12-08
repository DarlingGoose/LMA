package compaction

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSlidingWindowKeepsNewestCompleteGroups(t *testing.T) {
	items := []Item{
		{ID: "old-call", Role: "assistant", Class: Historical, GroupID: "turn-1", Content: strings.Repeat("call ", 80)},
		{ID: "old-result", Role: "tool", Class: Historical, GroupID: "turn-1", Content: strings.Repeat("result ", 80)},
		{ID: "middle", Role: "user", Class: Historical, GroupID: "turn-2", Content: "remember this fact"},
		{ID: "recent", Role: "assistant", Class: Recent, GroupID: "turn-3", Content: "active state"},
	}
	for _, target := range []int{90, 130, 220, 450, 900} {
		in := Input{Items: items, TargetTokens: target, Counter: ConservativeCounter{}}
		out, err := (SlidingWindowStrategy{}).Compact(context.Background(), in)
		if err != nil {
			t.Fatalf("target %d: %v", target, err)
		}
		if err := ValidateResult(in, out); err != nil {
			t.Fatalf("target %d: %v", target, err)
		}
		if out.Retained[len(out.Retained)-1].ID != "recent" {
			t.Fatal("recent state lost")
		}
		if len(out.CoveredIDs) == 1 || (len(out.CoveredIDs) > 0 && out.CoveredIDs[0] != "old-call") {
			t.Fatalf("split or reordered tool group: %+v", out.CoveredIDs)
		}
	}
}

func TestExtractiveUsesVerbatimSourcesAndScoring(t *testing.T) {
	items := []Item{
		{ID: "a", Role: "user", Class: Historical, Content: strings.Repeat("irrelevant weather forecast ", 18)},
		{ID: "b", Role: "tool", Class: Historical, Content: strings.Repeat("database migration rollback verified ", 12), Importance: 2},
		{ID: "c", Role: "assistant", Class: Historical, Content: strings.Repeat("database migration rollback verified ", 12)},
		{ID: "current", Role: "user", Class: Recent, Content: "How was the database migration rollback verified?"},
	}
	options := []ExtractiveOptions{
		{BM25Weight: 1, MMRLambda: 1},
		{TFIDFWeight: 1, MMRLambda: 1},
		{TextRankWeight: 1, MMRLambda: 1},
		{RecencyWeight: 1, MMRLambda: 1},
		{ImportanceWeight: 1, MMRLambda: 1},
		{BM25Weight: 1, MMRLambda: .5},
	}
	for _, opts := range options {
		in := Input{Items: items, Query: "database migration rollback", TargetTokens: 175, Counter: ConservativeCounter{}, Extractive: opts}
		out, err := (RankedExtractiveStrategy{}).Compact(context.Background(), in)
		if err != nil {
			t.Fatalf("options %+v: %v", opts, err)
		}
		if err := ValidateResult(in, out); err != nil {
			t.Fatal(err)
		}
		for _, id := range SortedSelectedIDs(out.Summary, items) {
			var original string
			for _, item := range items {
				if item.ID == id {
					original = item.Content
				}
			}
			if !strings.Contains(out.Summary, original) {
				t.Fatalf("source %s was paraphrased: %q", id, out.Summary)
			}
		}
		if strings.Contains(out.Summary, "new factual assertion") {
			t.Fatal("fabricated text")
		}
	}
}

func TestStructuredStateSurvivesCompactionCycles(t *testing.T) {
	state := &StructuredState{
		Goals: []string{"ship context compaction"}, Requirements: []string{"preserve source IDs"},
		ActiveConstraints: []string{"no generative calls"},
		Decisions:         []Decision{{ID: "d1", Text: "use summary", SupersededBy: "d2"}, {ID: "d2", Text: "use runtime state"}},
		CompletedTasks:    []string{"budgeting"}, PendingTasks: []string{"artifact recovery"},
		FailedAttempts: []string{"oversized prompt"},
		ToolReceipts:   []ToolReceipt{{CallID: "call-1", Tool: "tests", Status: "failed", Error: "exit 1"}},
		ModifiedFiles:  []string{"internal/compaction/strategy.go"}, ArtifactRefs: []string{"artifact-1"},
		UnresolvedQuestions: []string{"provider tokenization"},
	}
	items := []Item{{ID: "old", Role: "user", Class: Historical, Content: strings.Repeat("old text ", 100)}, {ID: "recent", Role: "user", Class: Recent, Content: "active request"}}
	for cycle := 0; cycle < 2; cycle++ {
		in := Input{Items: items, State: state, TargetTokens: 300, Counter: ConservativeCounter{}}
		out, err := (StructuredStrategy{}).Compact(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateResult(in, out); err != nil {
			t.Fatal(err)
		}
		var restored StructuredState
		if err := json.Unmarshal([]byte(strings.SplitN(out.Summary, "\n", 2)[1]), &restored); err != nil {
			t.Fatal(err)
		}
		if len(restored.PendingTasks) != 1 || restored.PendingTasks[0] != "artifact recovery" || restored.Decisions[0].SupersededBy != "d2" {
			t.Fatalf("state changed: %+v", restored)
		}
		items = []Item{{ID: "new-old", Role: "assistant", Class: Historical, Content: "next cycle"}, {ID: "new-recent", Role: "user", Class: Recent, Content: "continue"}}
	}
	_, err := (StructuredStrategy{}).Compact(context.Background(), Input{Items: items, State: state, TargetTokens: 10})
	if err == nil {
		t.Fatal("oversized mandatory state was silently dropped")
	}
}

func TestStrategiesRegisteredIndependently(t *testing.T) {
	for _, name := range []string{"sliding_window", "extractive", "structured"} {
		if strategy, ok := DefaultStrategies.Get(name); !ok || strategy.Name() != name {
			t.Fatalf("missing strategy %s", name)
		}
	}
}

func TestExtractiveScorersChooseExpectedSources(t *testing.T) {
	cases := []struct {
		name    string
		items   []Item
		query   string
		options ExtractiveOptions
		want    string
	}{
		{"bm25", []Item{{ID: "a", Role: "user", Class: Historical, Content: "red apple"}, {ID: "b", Role: "user", Class: Historical, Content: "blue ocean"}}, "blue ocean", ExtractiveOptions{BM25Weight: 1, MMRLambda: 1}, "b"},
		{"tfidf", []Item{{ID: "a", Role: "user", Class: Historical, Content: "red apple"}, {ID: "b", Role: "user", Class: Historical, Content: "blue ocean"}}, "blue ocean", ExtractiveOptions{TFIDFWeight: 1, MMRLambda: 1}, "b"},
		{"textrank", []Item{{ID: "a", Role: "user", Class: Historical, Content: "apple banana"}, {ID: "b", Role: "user", Class: Historical, Content: "apple banana orange pear"}, {ID: "c", Role: "user", Class: Historical, Content: "orange pear"}}, "", ExtractiveOptions{TextRankWeight: 1, MMRLambda: 1}, "b"},
		{"recency", []Item{{ID: "a", Role: "user", Class: Historical, Content: "same words"}, {ID: "b", Role: "user", Class: Historical, Content: "same words"}}, "", ExtractiveOptions{RecencyWeight: 1, MMRLambda: 1}, "b"},
		{"importance", []Item{{ID: "a", Role: "user", Class: Historical, Content: "same words", Importance: 5}, {ID: "b", Role: "user", Class: Historical, Content: "same words"}}, "", ExtractiveOptions{ImportanceWeight: 1, MMRLambda: 1}, "a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := 95
			if tc.name == "textrank" {
				target = 105
			}
			out, err := (RankedExtractiveStrategy{}).Compact(context.Background(), Input{Items: tc.items, Query: tc.query, TargetTokens: target, Counter: fixedCounter(1), Extractive: tc.options})
			if err != nil {
				t.Fatal(err)
			}
			ids := SortedSelectedIDs(out.Summary, tc.items)
			if len(ids) != 1 || ids[0] != tc.want {
				t.Fatalf("selected %v, want %s: %q", ids, tc.want, out.Summary)
			}
		})
	}
}

func TestExtractiveMMRReducesDuplicatePassages(t *testing.T) {
	items := []Item{{ID: "a", Role: "user", Class: Historical, Content: "alpha alpha"}, {ID: "b", Role: "user", Class: Historical, Content: "alpha alpha"}, {ID: "c", Role: "user", Class: Historical, Content: "beta beta"}}
	out, err := (RankedExtractiveStrategy{}).Compact(context.Background(), Input{Items: items, Query: "alpha", TargetTokens: 120, Counter: fixedCounter(1), Extractive: ExtractiveOptions{BM25Weight: 1, MMRLambda: .1}})
	if err != nil {
		t.Fatal(err)
	}
	ids := SortedSelectedIDs(out.Summary, items)
	if len(ids) != 2 || ids[0] != "b" || ids[1] != "c" {
		t.Fatalf("MMR selected duplicates: %v %q", ids, out.Summary)
	}
}

func TestDeterministicStrategiesAcrossContextWindows(t *testing.T) {
	for _, window := range []int{1024, 2048, 4096, 8192, 131072} {
		budget, err := Calculate("local", Policy{EffectiveWindow: window}, Parts{ProtectedInstructions: []string{"trusted instructions"}, CurrentRequest: []string{"current request"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		items := []Item{{ID: "old", Role: "user", Class: Historical, Content: strings.Repeat("old historical text ", window/16)}, {ID: "recent", Role: "user", Class: Recent, Content: "current task state"}}
		for _, strategy := range []CompactionStrategy{SlidingWindowStrategy{}, RankedExtractiveStrategy{}, StructuredStrategy{}} {
			in := Input{Items: items, TargetTokens: budget.TargetTokens, Counter: ConservativeCounter{}, State: &StructuredState{Goals: []string{"finish active task"}}}
			out, err := strategy.Compact(context.Background(), in)
			if err != nil {
				t.Fatalf("%s window=%d: %v", strategy.Name(), window, err)
			}
			if err := ValidateResult(in, out); err != nil {
				t.Fatalf("%s window=%d: %v", strategy.Name(), window, err)
			}
		}
	}
}

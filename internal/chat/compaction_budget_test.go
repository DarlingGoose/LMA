package chat

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestCompactPromptToSmallEffectiveWindow(t *testing.T) {
	svc := &Service{KeepRecentMessages: 2}
	msgs := []map[string]any{
		{"role": "system", "content": "trusted instructions"},
		{"role": "user", "content": strings.Repeat("old question ", 200)},
		{"role": "assistant", "content": strings.Repeat("old answer ", 200)},
		{"role": "user", "content": "recent question"},
		{"role": "assistant", "content": "recent answer"},
		{"role": "user", "content": "current request"},
	}
	updated, count, cp, b, err := svc.compactPromptToBudget(context.Background(), "tiny", 1024, 128000, nil, msgs, nil, 4, nil, nil, nil, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if cp != nil {
		t.Fatal("ephemeral prompt should not write a checkpoint")
	}
	if count >= 4 || len(updated) >= len(msgs) || !strings.Contains(updated[0]["content"].(string), "trusted instructions") {
		t.Fatalf("prompt was not compacted safely: count=%d messages=%+v", count, updated)
	}
	if b.Window != 1024 {
		t.Fatalf("effective window ignored: %+v", b)
	}
}

func TestModelSwitchRebuildsOversizedCheckpointFromRawHistory(t *testing.T) {
	svc := &Service{}
	cp := &datastore.CompactionCheckpoint{ID: "old-snapshot", CoveredUntilMessageID: "old", Summary: strings.Repeat("large summary ", 300)}
	history := []datastore.Message{{ID: "old", Role: "user", Content: "short earlier request"}, {ID: "now", Role: "user", Content: "current request"}}
	msgs := []map[string]any{{"role": "system", "content": "trusted"}, {"role": "assistant", "content": compactionSummaryPrefix + cp.Summary}, {"role": "user", "content": "current request"}}
	rebuilt, count, active, _, err := svc.compactPromptToBudget(context.Background(), "tiny", 1024, 128000, nil, msgs, nil, 0, history, cp, nil, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if active != nil || count != 1 || !strings.Contains(rebuilt[1]["content"].(string), "short earlier request") {
		t.Fatalf("model switch did not rebuild raw history: %+v count=%d active=%+v", rebuilt, count, active)
	}
}

func TestCompactPromptRejectsOversizedProtectedInstructions(t *testing.T) {
	svc := &Service{}
	msgs := []map[string]any{{"role": "system", "content": strings.Repeat("protected ", 1000)}, {"role": "user", "content": "hello"}}
	_, _, _, _, err := svc.compactPromptToBudget(context.Background(), "tiny", 1024, 128000, nil, msgs, nil, 0, nil, nil, nil, "", "", true)
	if !errors.Is(err, compaction.ErrImpossibleBudget) {
		t.Fatalf("expected explicit budget error, got %v", err)
	}
}

func TestConfiguredDeterministicStrategiesInChat(t *testing.T) {
	for _, name := range []string{"sliding_window", "extractive", "structured", "rolling_summary", "retrieval", "adaptive"} {
		t.Run(name, func(t *testing.T) {
			svc := &Service{KeepRecentMessages: 1}
			svc.CompactionStateProvider = func(context.Context, string, string) (*compaction.StructuredState, error) {
				return &compaction.StructuredState{Goals: []string{"finish migration"}, PendingTasks: []string{"verify rollback"}}, nil
			}
			msgs := []map[string]any{
				{"role": "system", "content": "trusted rules"},
				{"role": "user", "content": strings.Repeat("database migration rollback evidence ", 20)},
				{"role": "assistant", "content": strings.Repeat("observed result ", 140)},
				{"role": "user", "content": "recent detail"},
				{"role": "user", "content": "current request"},
			}
			policy := &compaction.Policy{StrategyName: name}
			updated, count, _, _, err := svc.compactPromptToBudget(context.Background(), "tiny", 1024, 1024, policy, msgs, nil, 3, nil, nil, nil, "project", "conversation", true)
			if err != nil {
				t.Fatal(err)
			}
			if count != 1 || len(updated) != 4 {
				t.Fatalf("strategy did not compact prior history: count=%d updated=%+v", count, updated)
			}
			summary := updated[1]["content"].(string)
			if (name == "structured" || name == "adaptive") && (!strings.Contains(summary, "finish migration") || !strings.Contains(summary, "verify rollback")) {
				t.Fatalf("runtime state lost: %s", summary)
			}
			if name == "extractive" && !strings.Contains(summary, "[source=") {
				t.Fatalf("source references lost: %s", summary)
			}
		})
	}
}

func TestStructuredStateCannotBeSilentlyDropped(t *testing.T) {
	svc := &Service{KeepRecentMessages: 1, CompactionStateProvider: func(context.Context, string, string) (*compaction.StructuredState, error) {
		return &compaction.StructuredState{ActiveConstraints: []string{strings.Repeat("must preserve this active constraint ", 300)}}, nil
	}}
	msgs := []map[string]any{{"role": "system", "content": "trusted"}, {"role": "user", "content": strings.Repeat("old history ", 400)}, {"role": "user", "content": "current"}}
	_, _, _, _, err := svc.compactPromptToBudget(context.Background(), "tiny", 1024, 1024, &compaction.Policy{StrategyName: "structured"}, msgs, nil, 1, nil, nil, nil, "project", "conv", true)
	if !errors.Is(err, compaction.ErrImpossibleBudget) {
		t.Fatalf("oversized active state was dropped: %v", err)
	}
}

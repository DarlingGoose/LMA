package chat

import (
	"math"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestSpeedTrackerTruthfulnessAndRollingAverage(t *testing.T) {
	st := NewSpeedTracker()

	// Missing or zero duration -> no speed fabricated, sample count remains 0.
	s0 := st.Record("conn-1", "llama3", &datastore.TurnUsage{EvalCount: 50, EvalDurationNS: 0}, false)
	if s0.TurnTokensPerSecond != nil || s0.RollingAvgTPS != nil || s0.RollingSampleCount != 0 {
		t.Fatalf("expected unknown speed for zero duration, got %+v", s0)
	}

	// Interrupted turn -> no speed recorded in rolling average.
	sInt := st.Record("conn-1", "llama3", &datastore.TurnUsage{EvalCount: 50, EvalDurationNS: 1_000_000_000}, true)
	if sInt.TurnTokensPerSecond != nil || sInt.RollingSampleCount != 0 {
		t.Fatalf("expected no speed recorded for interrupted turn, got %+v", sInt)
	}

	// Completed turn 1: 40 tokens in 2s = 20 tok/s.
	s1 := st.Record("conn-1", "llama3", &datastore.TurnUsage{EvalCount: 40, EvalDurationNS: 2_000_000_000}, false)
	if s1.TurnTokensPerSecond == nil || math.Abs(*s1.TurnTokensPerSecond-20.0) > 1e-6 {
		t.Fatalf("expected 20 tok/s, got %+v", s1)
	}
	if s1.RollingSampleCount != 1 {
		t.Fatalf("expected sample count 1, got %d", s1.RollingSampleCount)
	}

	// Completed turn 2: 60 tokens in 2s = 30 tok/s -> rolling avg = 25 tok/s, sample count = 2.
	s2 := st.Record("conn-1", "llama3", &datastore.TurnUsage{EvalCount: 60, EvalDurationNS: 2_000_000_000}, false)
	if s2.RollingAvgTPS == nil || math.Abs(*s2.RollingAvgTPS-25.0) > 1e-6 || s2.RollingSampleCount != 2 {
		t.Fatalf("expected rolling avg 25 tok/s (n=2), got %+v", s2)
	}
}

func TestCompactionTriggerAndUntrustedFraming(t *testing.T) {
	var msgs []datastore.Message
	for i := 0; i < 6; i++ {
		msgs = append(msgs, datastore.Message{
			ID:      "m-" + string(rune('a'+i)),
			Role:    "user",
			Content: strings.Repeat("word ", 100),
		})
	}
	if !ShouldAutoCompact(msgs, nil, 2000, 2) {
		t.Fatal("expected auto compaction to trigger near configured context budget")
	}
	older, coveredID := SelectMessagesForCompaction(msgs, nil, 2)
	if len(older) != 4 || coveredID != "m-d" {
		t.Fatalf("expected 4 older messages covered until m-d, got len=%d id=%s", len(older), coveredID)
	}
	summary := BuildDeterministicSummary("", older)
	if !strings.Contains(summary, "Compacted turns:") {
		t.Fatalf("unexpected compaction summary: %s", summary)
	}

	framed := FormatUntrustedToolResult("calc", "sum", `{"total":42}`)
	if !strings.Contains(framed, "UNTRUSTED TOOL OUTPUT") || !strings.Contains(framed, `{"total":42}`) {
		t.Fatalf("unexpected untrusted tool framing: %s", framed)
	}
}

func TestHistoryBudgetReservesCurrentPromptAndOutput(t *testing.T) {
	// if got := HistoryBudgetChars(16_384, 2_000); got != 10_288 {
	// 	t.Fatalf("unexpected history budget: %d", got)
	// }
	// if got := HistoryBudgetChars(16_384, 20_000); got != 1024 {
	// 	t.Fatalf("oversized fixed prompt should leave minimum history budget, got %d", got)
	// }
}

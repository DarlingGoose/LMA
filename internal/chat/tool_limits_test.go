package chat

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestAutomaticToolLimitsScale(t *testing.T) {
	for _, tc := range []struct{ context, rounds, calls, inline int }{
		{4096, 3, 12, 512}, {8192, 6, 24, 1024},
		{16384, 12, 36, 4096}, {32768, 15, 48, 8192},
		{65536, 18, 60, 16384}, {131072, 21, 72, 16384},
		{262144, 24, 84, 16384}, {524288, 27, 96, 16384},
		{1048576, 27, 108, 16384},
	} {
		got := ToolLimitsForContext(tc.context)
		if got.MaxRounds != tc.rounds || got.MaxCalls != tc.calls || got.MaxInlineTokens != tc.inline {
			t.Fatalf("context %d: %+v", tc.context, got)
		}
	}
}

func TestToolLedgerBatchExhaustionAndResize(t *testing.T) {
	l := newToolExecutionLedger(ToolLimitsForContext(4096))
	if n := l.reserveBatch(10); n != 10 {
		t.Fatalf("reserved %d", n)
	}
	l.recordResult("result", "result", true, 10*time.Millisecond, "")
	if l.FailedCalls != 1 || l.Calls != 10 {
		t.Fatalf("failed call accounting: %+v", l.ToolExecutionStats)
	}
	l.resize(ToolLimitsForContext(8192))
	if l.Calls != 10 || l.Rounds != 1 || l.FailedCalls != 1 {
		t.Fatalf("resize reset usage: %+v", l.ToolExecutionStats)
	}
	if n := l.reserveBatch(20); n != 14 {
		t.Fatalf("batch bypassed remaining calls: %d", n)
	}
	if l.canRound() || !l.Exhausted {
		t.Fatalf("exhaustion not enforced: %+v", l.ToolExecutionStats)
	}
	l.resize(ToolLimitsForContext(16384))
	if !l.canRound() || l.Calls != 24 || l.Rounds != 2 || l.FailedCalls != 1 {
		t.Fatalf("larger allocation did not retain usage and restore remaining capacity: %+v", l.ToolExecutionStats)
	}
}

func TestToolBudgetConfigLayersAndCaps(t *testing.T) {
	conservative := &ToolBudgetConfig{Mode: "conservative"}
	custom := &ToolBudgetConfig{Mode: "custom", Limits: &ToolExecutionLimits{MaxRounds: 7, MaxCalls: 14, MaxParallelCalls: 2, MaxInlineTokens: 700, MaxTransportBytes: 7000}}
	got := resolveToolLimits(8192, conservative, custom)
	if got != *custom.Limits {
		t.Fatalf("custom conversation override lost: %+v", got)
	}
	if err := validateToolBudgetConfig(custom); err != nil {
		t.Fatal(err)
	}
	if err := validateToolBudgetConfig(&ToolBudgetConfig{Mode: "custom"}); err == nil {
		t.Fatal("missing custom limits accepted")
	}
}

func TestConfiguredToolCeilingsApplyToTurn(t *testing.T) {
	svc := &Service{ToolBudgetCaps: ToolExecutionLimits{MaxRounds: 9, MaxCalls: 20, MaxParallelCalls: 2, MaxInlineTokens: 2048, MaxTransportBytes: 1048576}}
	limits := resolveToolLimitsWithCaps(65536, svc.effectiveToolBudgetCaps(), &ToolBudgetConfig{Mode: "extended"})
	if limits.MaxRounds != 9 || limits.MaxCalls != 20 || limits.MaxParallelCalls != 2 || limits.MaxInlineTokens != 2048 || limits.MaxTransportBytes != 1048576 {
		t.Fatalf("configured ceilings not enforced: %+v", limits)
	}
}

func TestMemoryRecallLimitOverridesContextDefault(t *testing.T) {
	svc := &Service{}
	if got := svc.memoryRecallLimitForContext(4096, nil); got != SmallContextMemoryRecallLimit {
		t.Fatalf("small context recall: %d", got)
	}
	if got := svc.memoryRecallLimitForContext(65536, nil); got != DefaultMemoryRecallLimit {
		t.Fatalf("large context recall: %d", got)
	}
	svc.MemoryRecallLimit = 9
	if got := svc.memoryRecallLimitForContext(4096, nil); got != 9 {
		t.Fatalf("server recall override: %d", got)
	}
	requested := 12
	if got := svc.memoryRecallLimitForContext(4096, &requested); got != 12 {
		t.Fatalf("turn recall override: %d", got)
	}
}

func TestConcurrentToolReservationsStayWithinCallLimit(t *testing.T) {
	l := newToolExecutionLedger(ToolLimitsForContext(4096))
	var wg sync.WaitGroup
	var accepted [20]int
	for i := range accepted {
		wg.Add(1)
		go func(i int) { defer wg.Done(); accepted[i] = l.reserveBatch(1) }(i)
	}
	wg.Wait()
	total := 0
	for _, n := range accepted {
		total += n
	}
	if total != 3 || l.Calls != 3 || l.Rounds != 3 {
		t.Fatalf("parallel reservation exceeded round cap: %+v", l.ToolExecutionStats)
	}
	limits := ToolLimitsForContext(4096)
	limits.MaxRounds = 20
	l = newToolExecutionLedger(limits)
	for i := range accepted {
		wg.Add(1)
		go func(i int) { defer wg.Done(); accepted[i] = l.reserveBatch(1) }(i)
	}
	wg.Wait()
	total = 0
	for _, n := range accepted {
		total += n
	}
	if total != 12 || l.Calls != 12 {
		t.Fatalf("parallel reservation exceeded call cap: %+v", l.ToolExecutionStats)
	}
}

func TestToolLedgerContextAndHardCaps(t *testing.T) {
	cfg := &ToolBudgetConfig{Mode: "custom", Limits: &ToolExecutionLimits{MaxRounds: 1000, MaxCalls: 1000, MaxParallelCalls: 1000, MaxInlineTokens: 100000, MaxTransportBytes: 1 << 30}}
	limits := resolveToolLimits(4096, cfg)
	if limits != serverToolLimits {
		t.Fatalf("hard caps lost: %+v", limits)
	}
	l := newToolExecutionLedger(ToolLimitsForContext(4096))
	msgs := []map[string]any{{"role": "system", "content": strings.Repeat("instruction ", 3000)}}
	if n := l.availableInline(4096, "", msgs, nil, nil); n != 0 {
		t.Fatalf("context overcommit: %d", n)
	}
	if got := fitToolText(strings.Repeat("evidence ", 1000), 10, ""); len(got) >= 9000 {
		t.Fatal("inline output was not bounded")
	}
}

func TestMessageCompactionTextKeepsReceipts(t *testing.T) {
	m := datastore.Message{Content: "partial finding", ToolCalls: []datastore.ToolCallRecord{{CallID: "call-1", ServerID: "shell", ToolName: "run", Status: "failed", Error: "timeout", Summary: "tool-output-artifact:abc"}}}
	got := messageCompactionText(m)
	for _, want := range []string{"partial finding", "call-1", "failed", "timeout", "tool-output-artifact:abc"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}

func TestMultipleResultReceiptsFitSmallContexts(t *testing.T) {
	const artifactID = "00000000-0000-0000-0000-000000000001"
	for _, window := range []int{4096, 8192, 16384} {
		ledger := newToolExecutionLedger(ToolLimitsForContext(window))
		messages := []map[string]any{{"role": "system", "content": strings.Repeat("instruction ", 80)}}
		for i := 0; i < 3; i++ {
			available := ledger.availableInline(window, "", messages, nil, nil)
			visible := fitVisibleToolResult("cider", "search_songs", strings.Repeat("long result ", 1000), artifactID, min(available, 96), "")
			if visible == "" || !strings.Contains(visible, artifactID) {
				t.Fatalf("%d token context lost receipt %d: %q", window, i, visible)
			}
			ledger.recordResult("", visible, false, 0, "")
			messages = append(messages, map[string]any{"role": "tool", "content": visible})
		}
		used := 0
		for _, message := range messages {
			used += compaction.DefaultCounters.ForModel("").Count(promptItemText(message)) + 4
		}
		if used >= window {
			t.Fatalf("%d token context overcommitted: %d", window, used)
		}
	}
}

package chat

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/datastore"
)

// ToolExecutionLimits are server-bounded limits for one chat turn.
type ToolExecutionLimits = datastore.ToolExecutionLimits
type ToolBudgetConfig = datastore.ToolBudgetConfig

func validateToolBudgetConfig(cfg *ToolBudgetConfig) error {
	if cfg == nil {
		return nil
	}
	switch cfg.Mode {
	case "", "automatic", "conservative", "extended":
		if cfg.Limits != nil {
			return fmt.Errorf("limits require custom mode")
		}
	case "custom":
		if cfg.Limits == nil || cfg.Limits.MaxRounds <= 0 || cfg.Limits.MaxCalls <= 0 || cfg.Limits.MaxParallelCalls <= 0 || cfg.Limits.MaxInlineTokens <= 0 || cfg.Limits.MaxTransportBytes <= 0 {
			return fmt.Errorf("custom limits must all be positive")
		}
	default:
		return fmt.Errorf("unknown tool budget mode %q", cfg.Mode)
	}
	return nil
}

const (
	defaultToolContextTokens        = 8192
	toolContextStepTokens           = 4096
	maxToolContextSteps             = 8
	baseToolRounds                  = 3
	toolRoundsPerStep               = 3
	baseToolCalls                   = 12
	toolCallsPerStep                = 12
	baseToolInlineTokens            = 512
	largeContextStep                = 2
	defaultToolParallelCalls        = 4
	baseToolTransportBytes          = 256 << 10
	defaultMaxToolRounds            = 27
	defaultMaxToolCalls             = 108
	defaultMaxToolInlineTokens      = 16384
	defaultMaxToolTransportBytes    = 16 << 20
	toolBudgetScaleFactor           = 2
	minimumToolBudget               = 1
	minimumConservativeInlineTokens = 128
)

var serverToolLimits = ToolExecutionLimits{MaxRounds: defaultMaxToolRounds, MaxCalls: defaultMaxToolCalls, MaxParallelCalls: defaultToolParallelCalls, MaxInlineTokens: defaultMaxToolInlineTokens, MaxTransportBytes: defaultMaxToolTransportBytes}

const (
	DefaultMemoryRecallLimit       = 5
	SmallContextMemoryRecallLimit  = 2
	MediumContextMemoryRecallLimit = 3
	SmallMemoryContextTokens       = 4096
	MediumMemoryContextTokens      = 8192
	MaxMemoryRecallLimit           = 32
)

func (s *Service) effectiveToolBudgetCaps() ToolExecutionLimits {
	caps := s.ToolBudgetCaps
	if caps.MaxRounds <= 0 {
		caps.MaxRounds = serverToolLimits.MaxRounds
	}
	if caps.MaxCalls <= 0 {
		caps.MaxCalls = serverToolLimits.MaxCalls
	}
	if caps.MaxParallelCalls <= 0 {
		caps.MaxParallelCalls = serverToolLimits.MaxParallelCalls
	}
	if caps.MaxInlineTokens <= 0 {
		caps.MaxInlineTokens = serverToolLimits.MaxInlineTokens
	}
	if caps.MaxTransportBytes <= 0 {
		caps.MaxTransportBytes = serverToolLimits.MaxTransportBytes
	}
	return caps
}

func (s *Service) memoryRecallLimitForContext(contextTokens int, requested *int) int {
	if requested != nil {
		return *requested
	}
	if s.MemoryRecallLimit > 0 {
		return s.MemoryRecallLimit
	}
	if contextTokens <= SmallMemoryContextTokens {
		return SmallContextMemoryRecallLimit
	}
	if contextTokens <= MediumMemoryContextTokens {
		return MediumContextMemoryRecallLimit
	}
	return DefaultMemoryRecallLimit
}

// ToolLimitsForContext scales by three rounds and twelve calls per doubling.
func ToolLimitsForContext(contextTokens int) ToolExecutionLimits {
	if contextTokens <= 0 {
		contextTokens = defaultToolContextTokens
	}
	steps := int(math.Floor(math.Log2(float64(max(toolContextStepTokens, contextTokens)) / toolContextStepTokens)))
	steps = min(maxToolContextSteps, max(0, steps))
	inlineTokens := baseToolInlineTokens << steps
	extraRounds := 0
	if steps >= largeContextStep {
		// Larger contexts can support more sequential artifact/history reads.
		inlineTokens *= toolBudgetScaleFactor
		extraRounds = toolRoundsPerStep
	}
	return ToolExecutionLimits{
		MaxRounds: min(serverToolLimits.MaxRounds, baseToolRounds+toolRoundsPerStep*steps+extraRounds), MaxCalls: baseToolCalls + toolCallsPerStep*steps,
		MaxParallelCalls: defaultToolParallelCalls, MaxInlineTokens: min(defaultMaxToolInlineTokens, inlineTokens),
		MaxTransportBytes: min(int64(defaultMaxToolTransportBytes), int64(baseToolTransportBytes)<<steps),
	}
}

func resolveToolLimits(contextTokens int, configs ...*ToolBudgetConfig) ToolExecutionLimits {
	return resolveToolLimitsWithCaps(contextTokens, serverToolLimits, configs...)
}

func resolveToolLimitsWithCaps(contextTokens int, caps ToolExecutionLimits, configs ...*ToolBudgetConfig) ToolExecutionLimits {
	auto := ToolLimitsForContext(contextTokens)
	limits := auto
	for _, cfg := range configs {
		if cfg == nil {
			continue
		}
		switch cfg.Mode {
		case "conservative":
			limits.MaxRounds = max(minimumToolBudget, auto.MaxRounds/toolBudgetScaleFactor)
			limits.MaxCalls = max(minimumToolBudget, auto.MaxCalls/toolBudgetScaleFactor)
			limits.MaxParallelCalls = minimumToolBudget
			limits.MaxInlineTokens = max(minimumConservativeInlineTokens, auto.MaxInlineTokens/toolBudgetScaleFactor)
			limits.MaxTransportBytes = auto.MaxTransportBytes / toolBudgetScaleFactor
		case "extended":
			limits.MaxRounds = auto.MaxRounds * toolBudgetScaleFactor
			limits.MaxCalls = auto.MaxCalls * toolBudgetScaleFactor
			limits.MaxParallelCalls = defaultToolParallelCalls
			limits.MaxInlineTokens = auto.MaxInlineTokens * toolBudgetScaleFactor
			limits.MaxTransportBytes = auto.MaxTransportBytes * toolBudgetScaleFactor
		case "custom":
			if cfg.Limits != nil {
				limits = *cfg.Limits
			}
		default:
			limits = auto
		}
	}
	limits.MaxRounds = min(caps.MaxRounds, max(minimumToolBudget, limits.MaxRounds))
	limits.MaxCalls = min(caps.MaxCalls, max(minimumToolBudget, limits.MaxCalls))
	limits.MaxParallelCalls = min(caps.MaxParallelCalls, max(minimumToolBudget, limits.MaxParallelCalls))
	limits.MaxInlineTokens = min(caps.MaxInlineTokens, max(minimumToolBudget, limits.MaxInlineTokens))
	limits.MaxTransportBytes = min(caps.MaxTransportBytes, max(minimumToolBudget, limits.MaxTransportBytes))
	return limits
}

type ToolExecutionStats = datastore.ToolExecutionStats

type toolExecutionLedger struct {
	ToolExecutionStats
	mu sync.Mutex
}

func newToolExecutionLedger(limits ToolExecutionLimits) *toolExecutionLedger {
	return &toolExecutionLedger{ToolExecutionStats: ToolExecutionStats{Limits: limits}}
}

const maxRecordedToolSearchSelections = 32

func toolSearchRecordSummary(selectedCount int) string {
	if selectedCount == 0 {
		return "No additional authorized tools matched"
	}
	return fmt.Sprintf("Selected %d authorized tool(s)", selectedCount)
}

func (l *toolExecutionLedger) recordToolSearch(selected []LazyToolEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ToolSearch == nil {
		l.ToolSearch = &datastore.ToolSearchStats{}
	}
	l.ToolSearch.Searches++
	if len(selected) == 0 {
		l.ToolSearch.Misses++
	}
	l.ToolSearch.SelectedCount += len(selected)
	for _, entry := range selected {
		if len(l.ToolSearch.Selections) >= maxRecordedToolSearchSelections {
			break
		}
		l.ToolSearch.Selections = append(l.ToolSearch.Selections, datastore.ToolSearchSelection{Alias: entry.Alias, Outcome: "unused"})
	}
}

func (l *toolExecutionLedger) markSelectedToolAttempt(alias string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ToolSearch == nil {
		return
	}
	for i := range l.ToolSearch.Selections {
		selection := &l.ToolSearch.Selections[i]
		if selection.Alias == alias && selection.Outcome == "unused" {
			selection.Outcome = "attempted"
		}
	}
}

func (l *toolExecutionLedger) finalizeSelectedToolOutcomes(records []datastore.ToolCallRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ToolSearch == nil {
		return
	}
	for _, rec := range records {
		alias := rec.ServerID + "__" + rec.ToolName
		for i := range l.ToolSearch.Selections {
			selection := &l.ToolSearch.Selections[i]
			if selection.Alias != alias {
				continue
			}
			switch rec.Status {
			case "finished", "partial":
				selection.Outcome = "succeeded"
			case "failed":
				if selection.Outcome != "succeeded" {
					selection.Outcome = "failed"
				}
			}
		}
	}
}

func (l *toolExecutionLedger) resize(limits ToolExecutionLimits) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Limits = limits
	l.Exhausted = l.Rounds >= limits.MaxRounds || l.Calls >= limits.MaxCalls || l.RetrievedBytes >= limits.MaxTransportBytes || l.InlineTokens >= limits.MaxInlineTokens
}

func (l *toolExecutionLedger) remainingCalls() int { return max(0, l.Limits.MaxCalls-l.Calls) }

func (l *toolExecutionLedger) canRound() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.canRoundLocked()
}

func (l *toolExecutionLedger) canRoundLocked() bool {
	return !l.Exhausted && l.Rounds < l.Limits.MaxRounds && l.remainingCalls() > 0 && l.RetrievedBytes < l.Limits.MaxTransportBytes
}

// reserveBatch runs before any prefetch or other dispatch. Rejected calls are
// never dispatched, including in concurrent read-only batches.
func (l *toolExecutionLedger) reserveBatch(requested int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if requested <= 0 || !l.canRoundLocked() {
		l.Exhausted = true
		return 0
	}
	n := min(requested, l.remainingCalls())
	l.Rounds++
	l.Calls += n
	if requested > n {
		l.Exhausted = true
	}
	return n
}

func (l *toolExecutionLedger) recordResult(raw, visible string, failed bool, duration time.Duration, model string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.RetrievedBytes += int64(len(raw))
	l.InlineTokens += compaction.DefaultCounters.ForModel(model).Count(visible)
	if failed {
		l.FailedCalls++
	}
	l.DurationMS += duration.Milliseconds()
	if l.RetrievedBytes >= l.Limits.MaxTransportBytes {
		l.Exhausted = true
	}
}

// availableInline counts the complete current prompt, including instructions,
// schemas, history, working state and prior tool results, then reserves output.
func (l *toolExecutionLedger) availableInline(window int, model string, messages, tools []map[string]any, budget *compaction.Budget) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if window <= 0 {
		window = 8192
	}
	counter := compaction.DefaultCounters.ForModel(model)
	used := 0
	for _, msg := range messages {
		used += counter.Count(promptItemText(msg)) + 4
	}
	if raw, err := json.Marshal(tools); err == nil {
		used += counter.Count(string(raw))
	}
	reserve := min(2048, max(512, window/8))
	safety := max(128, window/20)
	if budget != nil {
		reserve = max(reserve, budget.OutputReservation)
		safety = max(safety, budget.SafetyTokens)
	}
	l.ContextUsedTokens, l.ContextLimitTokens = used, window
	return max(0, min(l.Limits.MaxInlineTokens-l.InlineTokens, window-used-reserve-safety))
}

func fitToolText(raw string, tokens int, model string) string {
	if tokens <= 0 {
		return ""
	}
	counter := compaction.DefaultCounters.ForModel(model)
	if counter.Count(raw) <= tokens {
		return raw
	}
	const marker = "\n...[truncated to fit context budget]"
	if counter.Count(marker) >= tokens {
		return ""
	}
	runes := []rune(raw)
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if counter.Count(string(runes[:mid])) <= max(0, tokens-16) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return strings.TrimSpace(string(runes[:lo])) + marker
}

// Keep a usable artifact ID whenever a preview must be dropped to fit the
// remaining context. A partial UUID is worse than no preview.
func fitArtifactReceipt(receipt, artifactID string, tokens int, model string) string {
	counter := compaction.DefaultCounters.ForModel(model)
	if counter.Count(receipt) <= tokens {
		return receipt
	}
	base := "Tool output stored as artifact " + artifactID + ". Read with lma_chat__read_tool_result using artifact_id=" + artifactID + "."
	minimal := "Artifact " + artifactID + "; use lma_chat__read_tool_result."
	if counter.Count(base) > tokens {
		if counter.Count(minimal) <= tokens {
			return minimal
		}
		return ""
	}
	if idx := strings.Index(receipt, " Preview: "); idx >= 0 {
		withoutPreview := receipt[:idx]
		if counter.Count(withoutPreview) <= tokens {
			return withoutPreview
		}
	}
	return base
}

// fitVisibleToolResult accounts for the full provider-visible wrapper. An
// artifact receipt is never shortened through its ID or retrieval tool name.
func fitVisibleToolResult(serverID, toolName, result, artifactID string, tokens int, model string) string {
	if tokens <= 0 {
		return ""
	}
	counter := compaction.DefaultCounters.ForModel(model)
	wrap := func(body string) string { return FormatUntrustedToolResult(serverID, toolName, body) }
	if counter.Count(wrap(result)) <= tokens {
		return wrap(result)
	}
	overhead := counter.Count(wrap(""))
	if artifactID != "" {
		if receipt := fitArtifactReceipt(result, artifactID, max(0, tokens-overhead), model); receipt != "" && counter.Count(wrap(receipt)) <= tokens {
			return wrap(receipt)
		}
		return ""
	}
	// Without a stored artifact, a cut JSON object would look like a valid
	// success while losing its identifiers. State the delivery failure instead.
	fallback := "Tool result could not fit the context budget; full output is unavailable."
	if counter.Count(wrap(fallback)) <= tokens {
		return wrap(fallback)
	}
	return ""
}

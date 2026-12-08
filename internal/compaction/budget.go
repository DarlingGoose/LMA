// Package compaction provides provider-neutral context budgeting and compaction.
package compaction

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

var ErrImpossibleBudget = errors.New("context budget cannot fit protected content and reservations")

// TokenCounter can be backed by a provider tokenizer. Estimates should be
// conservative; the safety margin absorbs ordinary tokenizer differences.
type TokenCounter interface {
	Count(string) int
}

// ConservativeCounter is the fallback for models without a tokenizer. It
// charges approximately four ASCII bytes per token, one per non-ASCII rune,
// and two for supplementary-plane runes. Provider tokenizers can replace it.
type ConservativeCounter struct{}

func (ConservativeCounter) Count(s string) int {
	if s == "" {
		return 0
	}
	ascii, other := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else if r > 0xFFFF {
			other += 2
		} else {
			other++
		}
	}
	return (ascii+3)/4 + other
}

// CounterRegistry resolves model-specific counters by exact model name or
// prefix. The last registered matching prefix wins; exact names win over all
// prefixes. It is safe to update while requests are running.
type CounterRegistry struct {
	mu       sync.RWMutex
	exact    map[string]TokenCounter
	prefix   []counterEntry
	fallback TokenCounter
}

type counterEntry struct {
	prefix  string
	counter TokenCounter
}

func NewCounterRegistry() *CounterRegistry {
	return &CounterRegistry{exact: make(map[string]TokenCounter), fallback: ConservativeCounter{}}
}

func (r *CounterRegistry) Register(model string, counter TokenCounter) error {
	if r == nil || strings.TrimSpace(model) == "" || counter == nil {
		return errors.New("model and counter are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.exact[strings.ToLower(strings.TrimSpace(model))] = counter
	return nil
}

func (r *CounterRegistry) RegisterPrefix(prefix string, counter TokenCounter) error {
	if r == nil || strings.TrimSpace(prefix) == "" || counter == nil {
		return errors.New("prefix and counter are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prefix = append(r.prefix, counterEntry{strings.ToLower(strings.TrimSpace(prefix)), counter})
	return nil
}

func (r *CounterRegistry) ForModel(model string) TokenCounter {
	if r == nil {
		return ConservativeCounter{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	name := strings.ToLower(strings.TrimSpace(model))
	if c := r.exact[name]; c != nil {
		return c
	}
	for i := len(r.prefix) - 1; i >= 0; i-- {
		if strings.HasPrefix(name, r.prefix[i].prefix) {
			return r.prefix[i].counter
		}
	}
	return r.fallback
}

var DefaultCounters = NewCounterRegistry()

// Policy uses percentages of the available history budget, after fixed costs.
// An effective window may be smaller than the model's advertised capacity.
type Policy struct {
	StrategyName             string            `json:"strategy,omitempty"`
	Extractive               ExtractiveOptions `json:"extractive,omitempty"`
	Summary                  SummaryOptions    `json:"summary,omitempty"`
	Retrieval                RetrievalOptions  `json:"retrieval,omitempty"`
	Adaptive                 AdaptiveOptions   `json:"adaptive,omitempty"`
	AllowAdditionalInference *bool             `json:"allow_additional_inference,omitempty"`
	EffectiveWindow          int               `json:"effective_window,omitempty"`
	AdvertisedWindow         int               `json:"advertised_window,omitempty"`
	AllocatedWindow          int               `json:"allocated_window,omitempty"`
	HighWatermark            float64           `json:"high_watermark,omitempty"`
	LowWatermark             float64           `json:"low_watermark,omitempty"`
	SafetyMargin             float64           `json:"safety_margin,omitempty"`
	OutputReservation        int               `json:"output_reservation,omitempty"`
	MessageOverhead          int               `json:"message_overhead,omitempty"`
}

type Parts struct {
	ProtectedInstructions   []string
	ToolDefinitions         any
	MessageFormattingTokens int
	CurrentRequest          []string
	WorkingState            []string
	HistoricalMemory        []string
	ToolArtifacts           []string
	History                 []string
}

type Budget struct {
	Window            int
	ProtectedTokens   int
	ToolTokens        int
	FormattingTokens  int
	RequestTokens     int
	WorkingTokens     int
	MemoryTokens      int
	ArtifactTokens    int
	HistoryTokens     int
	OutputReservation int
	SafetyTokens      int
	HistoryCapacity   int
	TriggerTokens     int
	TargetTokens      int
}

func CountMessages(counter TokenCounter, texts []string, overhead int) int {
	if counter == nil {
		counter = ConservativeCounter{}
	}
	if overhead <= 0 {
		overhead = 4
	}
	total := 0
	for _, s := range texts {
		total += counter.Count(s) + overhead
	}
	return total
}

func Calculate(model string, policy Policy, parts Parts, counters *CounterRegistry) (Budget, error) {
	window := policy.EffectiveWindow
	if window <= 0 {
		window = policy.AllocatedWindow
	}
	if window <= 0 {
		window = policy.AdvertisedWindow
	}
	if window <= 0 {
		return Budget{}, fmt.Errorf("%w: no effective context window", ErrImpossibleBudget)
	}
	if policy.AdvertisedWindow > 0 && window > policy.AdvertisedWindow {
		return Budget{}, fmt.Errorf("%w: effective window %d exceeds model capacity %d", ErrImpossibleBudget, window, policy.AdvertisedWindow)
	}
	if policy.AllocatedWindow > 0 && window > policy.AllocatedWindow {
		return Budget{}, fmt.Errorf("%w: effective window %d exceeds allocated context %d", ErrImpossibleBudget, window, policy.AllocatedWindow)
	}
	high, low, margin := policy.HighWatermark, policy.LowWatermark, policy.SafetyMargin
	if high == 0 {
		high = .80
	}
	if low == 0 {
		low = .55
	}
	if margin == 0 {
		margin = .05
	}
	if low <= 0 || high <= 0 || low >= high || high > 1 || margin < 0 || margin >= 1 {
		return Budget{}, errors.New("invalid context watermarks or safety margin")
	}
	output := policy.OutputReservation
	if output == 0 {
		output = window / 8
		if output < 128 {
			output = 128
		}
		if output > 2048 {
			output = 2048
		}
	}
	if output < 0 {
		return Budget{}, errors.New("negative output reservation")
	}
	counter := counters.ForModel(model)
	count := func(texts []string) int { return CountMessages(counter, texts, policy.MessageOverhead) }
	b := Budget{Window: window, OutputReservation: output, SafetyTokens: int(float64(window)*margin + .999999), ProtectedTokens: count(parts.ProtectedInstructions), RequestTokens: count(parts.CurrentRequest), WorkingTokens: count(parts.WorkingState), MemoryTokens: count(parts.HistoricalMemory), ArtifactTokens: count(parts.ToolArtifacts), HistoryTokens: count(parts.History), FormattingTokens: parts.MessageFormattingTokens}
	if parts.ToolDefinitions != nil {
		raw, err := json.Marshal(parts.ToolDefinitions)
		if err != nil {
			return Budget{}, fmt.Errorf("encode tool definitions: %w", err)
		}
		b.ToolTokens = counter.Count(string(raw))
	}
	b.HistoryCapacity = window - b.ProtectedTokens - b.ToolTokens - b.FormattingTokens - b.RequestTokens - b.WorkingTokens - b.MemoryTokens - b.ArtifactTokens - b.OutputReservation - b.SafetyTokens
	if b.HistoryCapacity < 0 {
		return b, fmt.Errorf("%w: fixed input and reserves require %d tokens, window has %d", ErrImpossibleBudget, window-b.HistoryCapacity, window)
	}
	b.TriggerTokens = int(float64(b.HistoryCapacity) * high)
	b.TargetTokens = int(float64(b.HistoryCapacity) * low)
	return b, nil
}

func (b Budget) ShouldCompact() bool { return b.HistoryTokens > b.TriggerTokens }

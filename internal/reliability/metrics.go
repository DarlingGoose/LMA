package reliability

import (
	"context"
	"sync"
)

// MetricsSnapshot holds bounded-label operational counters and latency buckets.
// No private prompts, responses, user IDs, or evidence text are ever recorded.
type MetricsSnapshot struct {
	EvaluationsByModeOutcome map[string]int64 `json:"evaluations_by_mode_outcome"`
	ChecksByValidatorStatus  map[string]int64 `json:"checks_by_validator_status"`
	ErrorsByCode             map[string]int64 `json:"errors_by_code"`
	BudgetExceededTotal      int64            `json:"budget_exceeded_total"`
	LatencyBucketsMS         map[string]int64 `json:"latency_buckets_ms"`
	RetrievalByReason        map[string]int64 `json:"retrieval_by_reason,omitempty"`
	RetrievalToolCallsTotal  int64            `json:"retrieval_tool_calls_total,omitempty"`
	RetrievalFailuresTotal   int64            `json:"retrieval_failures_total,omitempty"`
	ToolAvailabilityByReason map[string]int64 `json:"tool_availability_by_reason,omitempty"`
}

// MetricsObserver implements Observer with privacy-safe, bounded-label operational metrics.
type MetricsObserver struct {
	mu                       sync.Mutex
	evaluationsByModeOutcome map[string]int64
	checksByValidatorStatus  map[string]int64
	errorsByCode             map[string]int64
	budgetExceededTotal      int64
	latencyBucketsMS         map[string]int64
	retrievalByReason        map[string]int64
	retrievalToolCallsTotal  int64
	retrievalFailuresTotal   int64
	toolAvailabilityByReason map[string]int64
}

// NewMetricsObserver creates a concurrency-safe MetricsObserver.
func NewMetricsObserver() *MetricsObserver {
	return &MetricsObserver{
		evaluationsByModeOutcome: make(map[string]int64),
		checksByValidatorStatus:  make(map[string]int64),
		errorsByCode:             make(map[string]int64),
		retrievalByReason:        make(map[string]int64),
		toolAvailabilityByReason: make(map[string]int64),
		latencyBucketsMS: map[string]int64{
			"le_50":   0,
			"le_250":  0,
			"le_1000": 0,
			"le_5000": 0,
			"gt_5000": 0,
		},
	}
}

func (m *MetricsObserver) OnEvaluationStart(context.Context, EventMeta) {}

func (m *MetricsObserver) OnCheckComplete(_ context.Context, _ EventMeta, summary CheckSummary) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Bound validator label to known core names or "custom".
	valLabel := boundedValidatorLabel(summary.Validator)
	key := valLabel + ":" + string(summary.Status)
	m.checksByValidatorStatus[key]++
	if summary.ErrorCode != "" {
		m.errorsByCode[string(summary.ErrorCode)]++
	}
}

func (m *MetricsObserver) OnEvaluationComplete(_ context.Context, meta EventMeta, summary ReportSummary) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := string(meta.Mode) + ":" + string(summary.Outcome)
	m.evaluationsByModeOutcome[key]++
	if summary.BudgetExceeded {
		m.budgetExceededTotal++
	}
	if summary.ErrorCode != "" {
		m.errorsByCode[string(summary.ErrorCode)]++
	}
	switch {
	case summary.DurationMS <= 50:
		m.latencyBucketsMS["le_50"]++
	case summary.DurationMS <= 250:
		m.latencyBucketsMS["le_250"]++
	case summary.DurationMS <= 1000:
		m.latencyBucketsMS["le_1000"]++
	case summary.DurationMS <= 5000:
		m.latencyBucketsMS["le_5000"]++
	default:
		m.latencyBucketsMS["gt_5000"]++
	}
}

// RecordRetrieval records privacy-safe bounded-label retrieval counters.
func (m *MetricsObserver) RecordRetrieval(summary *RetrievalSummary) {
	if m == nil || summary == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.retrievalByReason[boundedRetrievalReason(summary.Reason)]++
	m.retrievalToolCallsTotal += int64(summary.ToolCalls)
	m.retrievalFailuresTotal += int64(summary.Failures)
}

// RecordToolAvailability records privacy-safe bounded-label tool availability counters.
func (m *MetricsObserver) RecordToolAvailability(summary *ToolAvailabilitySummary) {
	if m == nil || summary == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.toolAvailabilityByReason[boundedToolAvailabilityReason(summary.Reason)]++
}

// Snapshot returns an isolated copy of current operational counters.
func (m *MetricsObserver) Snapshot() MetricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return MetricsSnapshot{
		EvaluationsByModeOutcome: cloneMap(m.evaluationsByModeOutcome),
		ChecksByValidatorStatus:  cloneMap(m.checksByValidatorStatus),
		ErrorsByCode:             cloneMap(m.errorsByCode),
		BudgetExceededTotal:      m.budgetExceededTotal,
		LatencyBucketsMS:         cloneMap(m.latencyBucketsMS),
		RetrievalByReason:        cloneMap(m.retrievalByReason),
		RetrievalToolCallsTotal:  m.retrievalToolCallsTotal,
		RetrievalFailuresTotal:   m.retrievalFailuresTotal,
		ToolAvailabilityByReason: cloneMap(m.toolAvailabilityByReason),
	}
}

func boundedRetrievalReason(reason string) string {
	switch reason {
	case "acquired", "closed_source", "retrieval_disabled", "retrieval_denied", "no_eligible_tool",
		"empty_results", "budget_exhausted", "retrieval_error", "unavailable_offline",
		"no_evidence_gaps", "non_factual_profile", "canceled":
		return reason
	default:
		return "other"
	}
}

func boundedToolAvailabilityReason(reason string) string {
	switch reason {
	case "not_requested", "disabled", "unauthorized", "unavailable_offline",
		"model_lacks_tool_calling", "exposed_not_invoked", "invocation_attempted_failed", "success":
		return reason
	default:
		return "other"
	}
}

func boundedValidatorLabel(name string) string {
	switch name {
	case ValidatorNameSchema, ValidatorNameCitation, ValidatorNameToolReceipts, ValidatorNameSemantic:
		return name
	default:
		return "custom"
	}
}

func cloneMap(in map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

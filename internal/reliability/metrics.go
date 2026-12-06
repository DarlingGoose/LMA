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
}

// MetricsObserver implements Observer with privacy-safe, bounded-label operational metrics.
type MetricsObserver struct {
	mu                       sync.Mutex
	evaluationsByModeOutcome map[string]int64
	checksByValidatorStatus  map[string]int64
	errorsByCode             map[string]int64
	budgetExceededTotal      int64
	latencyBucketsMS         map[string]int64
}

// NewMetricsObserver creates a concurrency-safe MetricsObserver.
func NewMetricsObserver() *MetricsObserver {
	return &MetricsObserver{
		evaluationsByModeOutcome: make(map[string]int64),
		checksByValidatorStatus:  make(map[string]int64),
		errorsByCode:             make(map[string]int64),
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

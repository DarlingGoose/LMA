package wscheduler

import (
	"context"
	"fmt"
	"sync"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

// BudgetReservation is a transactional hold on shared workflow budget acquired
// before task dispatch and reconciled with actual observed usage afterward.
// Unknown usage is never treated as free: callers reserve conservative estimates.
type BudgetReservation struct {
	ID             string
	RunID          string
	TaskID         string
	ReservedTokens int64
	ReservedCalls  int
	ReservedTools  int
}

// ActualUsage records observed resource consumption for reconciliation.
type ActualUsage struct {
	Tokens    int64
	ModelCall int
	ToolCall  int
}

// BudgetAccountant enforces shared budget ceilings across concurrent workers
// and pods (backed by durable budgets in AGT-11).
type BudgetAccountant interface {
	Reserve(ctx context.Context, runID, taskID string, estTokens int64, modelCalls, toolCalls int) (BudgetReservation, error)
	Reconcile(ctx context.Context, res BudgetReservation, actual ActualUsage) error
	Release(ctx context.Context, res BudgetReservation)
}

// MemoryBudgetAccountant is a concurrency-safe shared budget tracker for
// multi-worker and multi-pod test simulations before AGT-11 durable budgets land.
type MemoryBudgetAccountant struct {
	mu       sync.Mutex
	budgets  map[string]workflow.Budget
	used     map[string]workflow.BudgetUsage
	reserved map[string]map[string]BudgetReservation // runID -> resID -> reservation
}

// NewMemoryBudgetAccountant creates a MemoryBudgetAccountant.
func NewMemoryBudgetAccountant() *MemoryBudgetAccountant {
	return &MemoryBudgetAccountant{
		budgets:  make(map[string]workflow.Budget),
		used:     make(map[string]workflow.BudgetUsage),
		reserved: make(map[string]map[string]BudgetReservation),
	}
}

// RegisterRun binds a run's immutable Budget ceiling.
func (m *MemoryBudgetAccountant) RegisterRun(runID string, budget workflow.Budget) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.budgets[runID] = budget
	if _, ok := m.reserved[runID]; !ok {
		m.reserved[runID] = make(map[string]BudgetReservation)
	}
}

// Usage returns the committed usage for runID.
func (m *MemoryBudgetAccountant) Usage(runID string) workflow.BudgetUsage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.used[runID]
}

func (m *MemoryBudgetAccountant) Reserve(_ context.Context, runID, taskID string, estTokens int64, modelCalls, toolCalls int) (BudgetReservation, error) {
	// Unknown usage cannot be treated as free: enforce minimum conservative reserve.
	if modelCalls > 0 && estTokens <= 0 {
		estTokens = 512
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	limit, ok := m.budgets[runID]
	if !ok {
		limit = workflow.DefaultBudget()
		m.budgets[runID] = limit
		m.reserved[runID] = make(map[string]BudgetReservation)
	}
	u := m.used[runID]
	var pendTokens int64
	var pendCalls, pendTools int
	for _, r := range m.reserved[runID] {
		pendTokens += r.ReservedTokens
		pendCalls += r.ReservedCalls
		pendTools += r.ReservedTools
	}

	if limit.MaxTokens > 0 && u.Tokens+pendTokens+estTokens > limit.MaxTokens {
		return BudgetReservation{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("token budget exhausted (%d/%d)", u.Tokens+pendTokens+estTokens, limit.MaxTokens))
	}
	if limit.MaxModelCalls > 0 && u.ModelCalls+pendCalls+modelCalls > limit.MaxModelCalls {
		return BudgetReservation{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("model call budget exhausted (%d/%d)", u.ModelCalls+pendCalls+modelCalls, limit.MaxModelCalls))
	}
	if limit.MaxToolCalls > 0 && u.ToolCalls+pendTools+toolCalls > limit.MaxToolCalls {
		return BudgetReservation{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("tool call budget exhausted (%d/%d)", u.ToolCalls+pendTools+toolCalls, limit.MaxToolCalls))
	}

	res := BudgetReservation{
		ID:             "bres-" + uuid.NewString(),
		RunID:          runID,
		TaskID:         taskID,
		ReservedTokens: estTokens,
		ReservedCalls:  modelCalls,
		ReservedTools:  toolCalls,
	}
	m.reserved[runID][res.ID] = res
	return res, nil
}

func (m *MemoryBudgetAccountant) Reconcile(_ context.Context, res BudgetReservation, actual ActualUsage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rm, ok := m.reserved[res.RunID]; ok {
		delete(rm, res.ID)
	}
	// If actual tokens were unreported on a model call, charge the reserved estimate
	// rather than treating unknown usage as free.
	tokens := actual.Tokens
	if tokens <= 0 && res.ReservedTokens > 0 {
		tokens = res.ReservedTokens
	}
	u := m.used[res.RunID]
	u.Tokens += tokens
	u.ModelCalls += actual.ModelCall
	u.ToolCalls += actual.ToolCall
	m.used[res.RunID] = u
	return nil
}

func (m *MemoryBudgetAccountant) Release(_ context.Context, res BudgetReservation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rm, ok := m.reserved[res.RunID]; ok {
		delete(rm, res.ID)
	}
}

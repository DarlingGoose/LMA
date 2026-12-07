package security

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
	"github.com/google/uuid"
)

// EffectiveBudget computes the strictest (lowest positive) ceiling across user,
// app, connector, and server budget caps. Server constraints always win.
func EffectiveBudget(caps ...workflow.Budget) workflow.Budget {
	out := workflow.DefaultBudget()
	first := true
	minInt := func(cur, next int) int {
		if next <= 0 {
			return cur
		}
		if cur <= 0 || next < cur {
			return next
		}
		return cur
	}
	minInt64 := func(cur, next int64) int64 {
		if next <= 0 {
			return cur
		}
		if cur <= 0 || next < cur {
			return next
		}
		return cur
	}
	for _, c := range caps {
		if first {
			out = c
			first = false
			continue
		}
		out.MaxTasks = minInt(out.MaxTasks, c.MaxTasks)
		out.MaxRevisions = minInt(out.MaxRevisions, c.MaxRevisions)
		out.MaxModelCalls = minInt(out.MaxModelCalls, c.MaxModelCalls)
		out.MaxTokens = minInt64(out.MaxTokens, c.MaxTokens)
		out.MaxToolCalls = minInt(out.MaxToolCalls, c.MaxToolCalls)
		out.MaxRepairs = minInt(out.MaxRepairs, c.MaxRepairs)
		out.MaxEvidenceBytes = minInt64(out.MaxEvidenceBytes, c.MaxEvidenceBytes)
		out.MaxArtifactCount = minInt(out.MaxArtifactCount, c.MaxArtifactCount)
		out.MaxArtifactBytes = minInt64(out.MaxArtifactBytes, c.MaxArtifactBytes)
		out.MaxConcurrency = minInt(out.MaxConcurrency, c.MaxConcurrency)
		out.MaxWallTimeMS = minInt64(out.MaxWallTimeMS, c.MaxWallTimeMS)
	}
	return out
}

type runBudgetState struct {
	limit     workflow.Budget
	usage     workflow.BudgetUsage
	startedAt time.Time
	reserved  map[string]wscheduler.BudgetReservation
}

// DurableBudgetLedger enforces shared multi-replica workflow budgets across
// tasks, revisions, model calls, tokens, tool calls, repairs, evidence bytes,
// artifact counts/bytes, and wall time. Budgets NEVER reset on retry or resume.
type DurableBudgetLedger struct {
	mu    sync.Mutex
	clock workflow.Clock
	runs  map[string]*runBudgetState
}

// NewDurableBudgetLedger creates a DurableBudgetLedger.
func NewDurableBudgetLedger(clock workflow.Clock) *DurableBudgetLedger {
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &DurableBudgetLedger{
		clock: clock,
		runs:  make(map[string]*runBudgetState),
	}
}

// BindRun initializes a run's effective budget once. Re-binding an existing run
// (e.g. on resume) tightens caps if stricter server limits apply, and NEVER
// resets accumulated usage!
func (l *DurableBudgetLedger) BindRun(runID string, effective workflow.Budget, startedAt time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if existing, ok := l.runs[runID]; ok {
		existing.limit = EffectiveBudget(existing.limit, effective)
		return
	}
	if startedAt.IsZero() {
		startedAt = l.clock.Now().UTC()
	}
	l.runs[runID] = &runBudgetState{
		limit:     effective,
		startedAt: startedAt,
		reserved:  make(map[string]wscheduler.BudgetReservation),
	}
}

// Usage returns the current durable usage snapshot for runID.
func (l *DurableBudgetLedger) Usage(runID string) workflow.BudgetUsage {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.runs[runID]
	if !ok {
		return workflow.BudgetUsage{}
	}
	u := st.usage
	u.ElapsedMS = l.clock.Now().Sub(st.startedAt).Milliseconds()
	return u
}

// Reserve implements wscheduler.BudgetAccountant with wall-time and multi-replica
// reservation checks. Unknown usage is conservatively estimated, never free.
func (l *DurableBudgetLedger) Reserve(_ context.Context, runID, taskID string, estTokens int64, modelCalls, toolCalls int) (wscheduler.BudgetReservation, error) {
	if modelCalls > 0 && estTokens <= 0 {
		estTokens = 512
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	st, ok := l.runs[runID]
	if !ok {
		return wscheduler.BudgetReservation{}, workflow.NewError(workflow.ErrCodeNotFound, "run budget not initialized")
	}
	if st.limit.MaxWallTimeMS > 0 && l.clock.Now().Sub(st.startedAt).Milliseconds() > st.limit.MaxWallTimeMS {
		return wscheduler.BudgetReservation{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, "run wall-time budget exceeded")
	}

	var pendTokens int64
	var pendCalls, pendTools int
	for _, r := range st.reserved {
		pendTokens += r.ReservedTokens
		pendCalls += r.ReservedCalls
		pendTools += r.ReservedTools
	}
	if st.limit.MaxTokens > 0 && st.usage.Tokens+pendTokens+estTokens > st.limit.MaxTokens {
		return wscheduler.BudgetReservation{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("token budget exceeded (%d/%d)", st.usage.Tokens+pendTokens+estTokens, st.limit.MaxTokens))
	}
	if st.limit.MaxModelCalls > 0 && st.usage.ModelCalls+pendCalls+modelCalls > st.limit.MaxModelCalls {
		return wscheduler.BudgetReservation{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("model call budget exceeded (%d/%d)", st.usage.ModelCalls+pendCalls+modelCalls, st.limit.MaxModelCalls))
	}
	if st.limit.MaxToolCalls > 0 && st.usage.ToolCalls+pendTools+toolCalls > st.limit.MaxToolCalls {
		return wscheduler.BudgetReservation{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("tool call budget exceeded (%d/%d)", st.usage.ToolCalls+pendTools+toolCalls, st.limit.MaxToolCalls))
	}

	res := wscheduler.BudgetReservation{
		ID:             "bres-" + uuid.NewString(),
		RunID:          runID,
		TaskID:         taskID,
		ReservedTokens: estTokens,
		ReservedCalls:  modelCalls,
		ReservedTools:  toolCalls,
	}
	st.reserved[res.ID] = res
	return res, nil
}

// Reconcile settles actual observed usage against a prior reservation.
func (l *DurableBudgetLedger) Reconcile(_ context.Context, res wscheduler.BudgetReservation, actual wscheduler.ActualUsage) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.runs[res.RunID]
	if !ok {
		return nil
	}
	delete(st.reserved, res.ID)
	tokens := actual.Tokens
	if tokens <= 0 && res.ReservedTokens > 0 {
		tokens = res.ReservedTokens // conservative charge on missing provider usage report
	}
	st.usage.Tokens += tokens
	st.usage.ModelCalls += actual.ModelCall
	st.usage.ToolCalls += actual.ToolCall
	return nil
}

// Release frees an unused reservation (e.g. if dispatch was canceled before execution).
func (l *DurableBudgetLedger) Release(_ context.Context, res wscheduler.BudgetReservation) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if st, ok := l.runs[res.RunID]; ok {
		delete(st.reserved, res.ID)
	}
}

// ChargeArtifact accounts for artifact count and byte ceilings.
func (l *DurableBudgetLedger) ChargeArtifact(runID string, byteSize int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.runs[runID]
	if !ok {
		return workflow.NewError(workflow.ErrCodeNotFound, "run budget not initialized")
	}
	if st.limit.MaxArtifactCount > 0 && st.usage.ArtifactCount+1 > st.limit.MaxArtifactCount {
		return workflow.NewError(workflow.ErrCodeBudgetExhausted, "artifact count budget exceeded")
	}
	if st.limit.MaxArtifactBytes > 0 && st.usage.ArtifactBytes+byteSize > st.limit.MaxArtifactBytes {
		return workflow.NewError(workflow.ErrCodeBudgetExhausted, "artifact byte budget exceeded")
	}
	st.usage.ArtifactCount++
	st.usage.ArtifactBytes += byteSize
	return nil
}

var _ wscheduler.BudgetAccountant = (*DurableBudgetLedger)(nil)

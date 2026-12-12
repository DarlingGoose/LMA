package security

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

// MutationStatus explicitly separates approval, dispatch, and external outcome.
type MutationStatus string

const (
	MutationApprovalGranted    MutationStatus = "approval_granted"
	MutationDispatched         MutationStatus = "dispatched"
	MutationConfirmedSucceeded MutationStatus = "confirmed_succeeded"
	MutationConfirmedFailed    MutationStatus = "confirmed_failed"
	MutationUnknownEffect      MutationStatus = "unknown_effect"
)

// MutationRecord tracks a durable external mutation operation with an opaque
// operation ID and canonical request fingerprint to prevent blind replay.
type MutationRecord struct {
	OpID               string         `json:"op_id"`
	RunID              string         `json:"run_id"`
	TaskID             string         `json:"task_id"`
	AttemptID          string         `json:"attempt_id"`
	CapabilityID       string         `json:"capability_id"`
	ApprovalID         string         `json:"approval_id"`
	IdempotencyKey     string         `json:"idempotency_key"`
	RequestFingerprint string         `json:"request_fingerprint"`
	Status             MutationStatus `json:"status"`
	ProviderReceiptID  string         `json:"provider_receipt_id,omitempty"`
	ResolutionNote     string         `json:"resolution_note,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

// MutationLedger records external mutation dispatches and blocks automatic
// replay whenever an operation is in MutationUnknownEffect.
type MutationLedger struct {
	mu      sync.Mutex
	clock   workflow.Clock
	records map[string]MutationRecord // key: OpID
	byTask  map[string]string         // key: runID:taskID -> latest OpID
	db      *sql.DB
}

// NewMutationLedger creates a MutationLedger.
func NewMutationLedger(clock workflow.Clock) *MutationLedger {
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &MutationLedger{
		clock:   clock,
		records: make(map[string]MutationRecord),
		byTask:  make(map[string]string),
	}
}

func NewSQLMutationLedger(db *sql.DB, clock workflow.Clock) *MutationLedger {
	m := NewMutationLedger(clock)
	m.db = db
	return m
}

// BeginDispatch registers a mutation dispatch after approval has been consumed.
// If the task already has an unresolved unknown_effect mutation, BeginDispatch
// fails closed to prevent duplicate external side effects.
func (m *MutationLedger) BeginDispatch(runID, taskID, attemptID, capabilityID, approvalID, fingerprint string) (MutationRecord, error) {
	if m.db != nil {
		return m.beginSQL(runID, taskID, attemptID, capabilityID, approvalID, fingerprint)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	taskKey := runID + ":" + taskID
	if prevID, ok := m.byTask[taskKey]; ok {
		prev := m.records[prevID]
		if prev.Status == MutationUnknownEffect {
			return MutationRecord{}, workflow.NewError(
				workflow.ErrCodeUnknownEffect,
				fmt.Sprintf("task %q has unresolved unknown_effect mutation %q; explicit human resolution required before any replay", taskID, prev.OpID),
			)
		}
		if prev.Status == MutationDispatched {
			return MutationRecord{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("mutation %q is already in-flight", prev.OpID))
		}
	}

	now := m.clock.Now().UTC()
	opID := "mut-" + uuid.NewString()
	rec := MutationRecord{
		OpID:               opID,
		RunID:              runID,
		TaskID:             taskID,
		AttemptID:          attemptID,
		CapabilityID:       capabilityID,
		ApprovalID:         approvalID,
		IdempotencyKey:     opID,
		RequestFingerprint: fingerprint,
		Status:             MutationDispatched,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	m.records[opID] = rec
	m.byTask[taskKey] = opID
	return rec, nil
}

// RecordOutcome transitions a dispatched mutation to confirmed_succeeded,
// confirmed_failed, or unknown_effect (e.g. on network timeout/worker crash).
func (m *MutationLedger) RecordOutcome(opID string, status MutationStatus, receiptID, note string) (MutationRecord, error) {
	if m.db != nil {
		return m.recordOutcomeSQL(opID, status, receiptID, note)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[opID]
	if !ok {
		return MutationRecord{}, workflow.NewError(workflow.ErrCodeNotFound, "mutation record not found")
	}
	if status != MutationConfirmedSucceeded && status != MutationConfirmedFailed && status != MutationUnknownEffect {
		return MutationRecord{}, workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("invalid mutation outcome %q", status))
	}
	rec.Status = status
	rec.ProviderReceiptID = receiptID
	rec.ResolutionNote = note
	rec.UpdatedAt = m.clock.Now().UTC()
	m.records[opID] = rec
	return rec, nil
}

// ResolveUnknownEffect records an explicit human reconciliation decision for an
// unknown_effect mutation so the run can proceed truthfully.
func (m *MutationLedger) ResolveUnknownEffect(opID string, confirmedSucceeded bool, note string) (MutationRecord, error) {
	if m.db != nil {
		return m.resolveUnknownSQL(opID, confirmedSucceeded, note)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[opID]
	if !ok {
		return MutationRecord{}, workflow.NewError(workflow.ErrCodeNotFound, "mutation record not found")
	}
	if rec.Status != MutationUnknownEffect {
		return MutationRecord{}, workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("mutation %q is not in unknown_effect state", opID))
	}
	if confirmedSucceeded {
		rec.Status = MutationConfirmedSucceeded
	} else {
		rec.Status = MutationConfirmedFailed
	}
	rec.ResolutionNote = note
	rec.UpdatedAt = m.clock.Now().UTC()
	m.records[opID] = rec
	return rec, nil
}

// Get returns a copy of a MutationRecord.
func (m *MutationLedger) Get(opID string) (MutationRecord, bool) {
	if m.db != nil {
		rec, ok, _ := m.getSQL(opID)
		return rec, ok
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[opID]
	return rec, ok
}

// ListForRun returns durable operation outcomes for a scoped run.
func (m *MutationLedger) ListForRun(ctx context.Context, runID string) ([]MutationRecord, error) {
	if m.db != nil {
		return m.listForRunSQL(ctx, runID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]MutationRecord, 0)
	for _, rec := range m.records {
		if rec.RunID == runID {
			out = append(out, rec)
		}
	}
	return out, nil
}

package security

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

func MigrateSQLMutations(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_workflow_mutations (
		op_id VARCHAR(128) PRIMARY KEY,
		run_id VARCHAR(128) NOT NULL,
		task_id VARCHAR(128) NOT NULL,
		approval_id VARCHAR(128) NOT NULL,
		status VARCHAR(32) NOT NULL,
		record_json MEDIUMTEXT NOT NULL,
		UNIQUE KEY one_effect_per_task (run_id,task_id),
		UNIQUE KEY one_effect_per_approval (approval_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	return err
}

func (m *MutationLedger) beginSQL(runID, taskID, attemptID, capabilityID, approvalID, fingerprint string) (MutationRecord, error) {
	now := m.clock.Now().UTC()
	opID := "mut-" + uuid.NewString()
	rec := MutationRecord{OpID: opID, RunID: runID, TaskID: taskID, AttemptID: attemptID, CapabilityID: capabilityID, ApprovalID: approvalID, IdempotencyKey: opID, RequestFingerprint: fingerprint, Status: MutationDispatched, CreatedAt: now, UpdatedAt: now}
	raw, _ := json.Marshal(rec)
	_, err := m.db.ExecContext(context.Background(), `INSERT INTO lma_workflow_mutations (op_id,run_id,task_id,approval_id,status,record_json) VALUES (?,?,?,?,?,?)`, opID, runID, taskID, approvalID, string(rec.Status), string(raw))
	if err != nil {
		return MutationRecord{}, workflow.NewError(workflow.ErrCodeUnknownEffect, "mutation may already have been dispatched; reconcile before retry")
	}
	return rec, nil
}

func (m *MutationLedger) mutateSQL(opID string, fn func(*MutationRecord) error) (MutationRecord, error) {
	ctx := context.Background()
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return MutationRecord{}, err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT record_json FROM lma_workflow_mutations WHERE op_id=? FOR UPDATE`, opID).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MutationRecord{}, workflow.NewError(workflow.ErrCodeNotFound, "mutation record not found")
		}
		return MutationRecord{}, err
	}
	var rec MutationRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return MutationRecord{}, err
	}
	if err := fn(&rec); err != nil {
		return MutationRecord{}, err
	}
	b, _ := json.Marshal(rec)
	if _, err := tx.ExecContext(ctx, `UPDATE lma_workflow_mutations SET status=?,record_json=? WHERE op_id=?`, string(rec.Status), string(b), opID); err != nil {
		return MutationRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return MutationRecord{}, err
	}
	return rec, nil
}

func (m *MutationLedger) recordOutcomeSQL(opID string, status MutationStatus, receiptID, note string) (MutationRecord, error) {
	return m.mutateSQL(opID, func(rec *MutationRecord) error {
		if status != MutationConfirmedSucceeded && status != MutationConfirmedFailed && status != MutationUnknownEffect {
			return workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("invalid mutation outcome %q", status))
		}
		if rec.Status != MutationDispatched {
			return workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("mutation is %q", rec.Status))
		}
		rec.Status = status
		rec.ProviderReceiptID = receiptID
		rec.ResolutionNote = note
		rec.UpdatedAt = m.clock.Now().UTC()
		return nil
	})
}

func (m *MutationLedger) resolveUnknownSQL(opID string, succeeded bool, note string) (MutationRecord, error) {
	return m.mutateSQL(opID, func(rec *MutationRecord) error {
		if rec.Status != MutationUnknownEffect {
			return workflow.NewError(workflow.ErrCodeInvalidTransition, "mutation is not in unknown_effect state")
		}
		if succeeded {
			rec.Status = MutationConfirmedSucceeded
		} else {
			rec.Status = MutationConfirmedFailed
		}
		rec.ResolutionNote = note
		rec.UpdatedAt = m.clock.Now().UTC()
		return nil
	})
}

func (m *MutationLedger) getSQL(opID string) (MutationRecord, bool, error) {
	var raw string
	err := m.db.QueryRowContext(context.Background(), `SELECT record_json FROM lma_workflow_mutations WHERE op_id=?`, opID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return MutationRecord{}, false, nil
	}
	if err != nil {
		return MutationRecord{}, false, err
	}
	var rec MutationRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return MutationRecord{}, false, err
	}
	return rec, true, nil
}

func (m *MutationLedger) listForRunSQL(ctx context.Context, runID string) ([]MutationRecord, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT record_json FROM lma_workflow_mutations WHERE run_id=? ORDER BY op_id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MutationRecord{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec MutationRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// MarkRunDispatchedUnknown closes operation records left by a crashed worker.
// The caller must own the run's execution lock before invoking this method.
func (m *MutationLedger) MarkRunDispatchedUnknown(ctx context.Context, runID string, olderThan time.Time) (int, error) {
	if m == nil || m.db == nil {
		return 0, workflow.NewError(workflow.ErrCodeInternal, "durable mutation ledger unavailable")
	}
	rows, err := m.db.QueryContext(ctx, `SELECT op_id,record_json FROM lma_workflow_mutations WHERE run_id=? AND status=?`, runID, string(MutationDispatched))
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return 0, err
		}
		var rec MutationRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			rows.Close()
			return 0, err
		}
		if !rec.UpdatedAt.After(olderThan) {
			ids = append(ids, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	count := 0
	for _, id := range ids {
		_, err := m.mutateSQL(id, func(rec *MutationRecord) error {
			if rec.Status != MutationDispatched || rec.UpdatedAt.After(olderThan) {
				return nil
			}
			rec.Status = MutationUnknownEffect
			rec.ResolutionNote = "worker lease expired before external outcome was confirmed"
			rec.UpdatedAt = m.clock.Now().UTC()
			count++
			return nil
		})
		if err != nil {
			return count, err
		}
	}
	return count, nil
}

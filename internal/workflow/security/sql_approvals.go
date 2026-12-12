package security

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

func MigrateSQLApprovals(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_workflow_approvals (
		id VARCHAR(128) PRIMARY KEY,
		binding_hash CHAR(64) NOT NULL UNIQUE,
		project_id VARCHAR(128) NOT NULL,
		run_id VARCHAR(128) NOT NULL,
		task_id VARCHAR(128) NOT NULL,
		principal_id VARCHAR(128) NOT NULL,
		state VARCHAR(32) NOT NULL,
		created_at DATETIME(6) NOT NULL,
		expires_at DATETIME(6) NOT NULL,
		record_json MEDIUMTEXT NOT NULL,
		INDEX pending_scope (project_id,run_id,principal_id,state)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	return err
}

func approvalHash(binding ApprovalBinding) string {
	b, _ := json.Marshal(binding)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *ApprovalStore) requestSQL(ctx context.Context, binding ApprovalBinding, reason string, ttl time.Duration) (ApprovalRecord, error) {
	if binding.PrincipalID == "" || binding.ProjectID == "" || binding.RunID == "" || binding.TaskID == "" || binding.CapabilityID == "" {
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeInvalidContract, "approval binding missing required fields")
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	now := s.clock.Now().UTC()
	rec := ApprovalRecord{ID: "apr-" + uuid.NewString(), Binding: binding, Reason: reason, State: ApprovalPending, CreatedAt: now, ExpiresAt: now.Add(ttl)}
	raw, _ := json.Marshal(rec)
	hash := approvalHash(binding)
	if _, err := s.db.ExecContext(ctx, `INSERT IGNORE INTO lma_workflow_approvals (id,binding_hash,project_id,run_id,task_id,principal_id,state,created_at,expires_at,record_json) VALUES (?,?,?,?,?,?,?,?,?,?)`, rec.ID, hash, binding.ProjectID, binding.RunID, binding.TaskID, binding.PrincipalID, string(rec.State), rec.CreatedAt, rec.ExpiresAt, string(raw)); err != nil {
		return ApprovalRecord{}, err
	}
	var saved string
	if err := s.db.QueryRowContext(ctx, `SELECT record_json FROM lma_workflow_approvals WHERE binding_hash=?`, hash).Scan(&saved); err != nil {
		return ApprovalRecord{}, err
	}
	if err := json.Unmarshal([]byte(saved), &rec); err != nil {
		return ApprovalRecord{}, err
	}
	return rec, nil
}

func (s *ApprovalStore) listPendingSQL(ctx context.Context, projectID, runID, principalID string) ([]ApprovalRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT record_json FROM lma_workflow_approvals WHERE project_id=? AND run_id=? AND principal_id=? AND state=? AND expires_at>? ORDER BY id`, projectID, runID, principalID, string(ApprovalPending), s.clock.Now().UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ApprovalRecord{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec ApprovalRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *ApprovalStore) listForRunSQL(ctx context.Context, projectID, runID, principalID string) ([]ApprovalRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT record_json FROM lma_workflow_approvals WHERE project_id=? AND run_id=? AND principal_id=? ORDER BY created_at,id`, projectID, runID, principalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ApprovalRecord{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec ApprovalRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *ApprovalStore) approvalByTaskSQL(ctx context.Context, projectID, runID, taskID string) (ApprovalRecord, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT record_json FROM lma_workflow_approvals WHERE project_id=? AND run_id=? AND task_id=? ORDER BY created_at DESC,id DESC LIMIT 1`, projectID, runID, taskID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ApprovalRecord{}, false, nil
	}
	if err != nil {
		return ApprovalRecord{}, false, err
	}
	var rec ApprovalRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return ApprovalRecord{}, false, err
	}
	return rec, true, nil
}

func (s *ApprovalStore) approvalForRunSQL(ctx context.Context, projectID, runID, principalID, approvalID string) (ApprovalRecord, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT record_json FROM lma_workflow_approvals WHERE project_id=? AND run_id=? AND principal_id=? AND id=?`, projectID, runID, principalID, approvalID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ApprovalRecord{}, false, nil
	}
	if err != nil {
		return ApprovalRecord{}, false, err
	}
	var rec ApprovalRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return ApprovalRecord{}, false, err
	}
	return rec, true, nil
}

func (s *ApprovalStore) mutateSQL(ctx context.Context, id string, fn func(*ApprovalRecord) error) (ApprovalRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ApprovalRecord{}, err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT record_json FROM lma_workflow_approvals WHERE id=? FOR UPDATE`, id).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeNotFound, "approval record not found")
		}
		return ApprovalRecord{}, err
	}
	var rec ApprovalRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return ApprovalRecord{}, err
	}
	if err := fn(&rec); err != nil {
		return ApprovalRecord{}, err
	}
	b, _ := json.Marshal(rec)
	if _, err := tx.ExecContext(ctx, `UPDATE lma_workflow_approvals SET state=?,record_json=? WHERE id=?`, string(rec.State), string(b), id); err != nil {
		return ApprovalRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return ApprovalRecord{}, err
	}
	return rec, nil
}

func (s *ApprovalStore) decideSQL(ctx context.Context, id, principalID string, approve bool) (ApprovalRecord, error) {
	return s.mutateSQL(ctx, id, func(rec *ApprovalRecord) error {
		now := s.clock.Now().UTC()
		if !now.Before(rec.ExpiresAt) {
			return workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval request has expired")
		}
		if rec.Binding.PrincipalID != principalID || principalID == "" {
			return workflow.NewError(workflow.ErrCodeForbidden, "only the authorized principal may decide this approval")
		}
		if rec.State != ApprovalPending {
			return workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("approval is already %q", rec.State))
		}
		rec.ApprovedBy = principalID
		rec.DecidedAt = &now
		if approve {
			rec.State = ApprovalApproved
		} else {
			rec.State = ApprovalDenied
		}
		return nil
	})
}

func (s *ApprovalStore) consumeSQL(ctx context.Context, id string, expected ApprovalBinding) (ApprovalRecord, error) {
	return s.mutateSQL(ctx, id, func(rec *ApprovalRecord) error {
		now := s.clock.Now().UTC()
		if !now.Before(rec.ExpiresAt) {
			return workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval expired")
		}
		if rec.State != ApprovalApproved {
			return workflow.NewError(workflow.ErrCodeApprovalInvalid, fmt.Sprintf("approval is not approved (state=%s)", rec.State))
		}
		if rec.Binding != expected {
			return workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval binding mismatch")
		}
		rec.State = ApprovalConsumed
		rec.ConsumedAt = &now
		return nil
	})
}

// ConsumeAndBeginMutation commits the one-use approval and operation record in
// the same transaction. A crash cannot leave an approved external call without
// a durable record that blocks replay.
func (s *ApprovalStore) ConsumeAndBeginMutation(ctx context.Context, id string, expected ApprovalBinding, mutations *MutationLedger, attemptID string) (MutationRecord, error) {
	if s.db == nil || mutations == nil || mutations.db != s.db {
		return MutationRecord{}, workflow.NewError(workflow.ErrCodeInternal, "durable approval and mutation stores must share a database")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MutationRecord{}, err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT record_json FROM lma_workflow_approvals WHERE id=? FOR UPDATE`, id).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MutationRecord{}, workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval not found")
		}
		return MutationRecord{}, err
	}
	var approval ApprovalRecord
	if err := json.Unmarshal([]byte(raw), &approval); err != nil {
		return MutationRecord{}, err
	}
	now := s.clock.Now().UTC()
	if !now.Before(approval.ExpiresAt) || approval.State != ApprovalApproved || approval.Binding != expected {
		return MutationRecord{}, workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval expired, already used, or binding changed")
	}
	var prior string
	err = tx.QueryRowContext(ctx, `SELECT op_id FROM lma_workflow_mutations WHERE run_id=? AND task_id=? FOR UPDATE`, expected.RunID, expected.TaskID).Scan(&prior)
	if err == nil {
		return MutationRecord{}, workflow.NewError(workflow.ErrCodeUnknownEffect, "task has a prior external operation; reconcile before retry")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return MutationRecord{}, err
	}
	opID := "mut-" + uuid.NewString()
	mut := MutationRecord{OpID: opID, RunID: expected.RunID, TaskID: expected.TaskID, AttemptID: attemptID, CapabilityID: expected.CapabilityID, ApprovalID: id, IdempotencyKey: opID, RequestFingerprint: expected.NormalizedArgsHash, Status: MutationDispatched, CreatedAt: now, UpdatedAt: now}
	mutRaw, _ := json.Marshal(mut)
	if _, err := tx.ExecContext(ctx, `INSERT INTO lma_workflow_mutations (op_id,run_id,task_id,approval_id,status,record_json) VALUES (?,?,?,?,?,?)`, opID, mut.RunID, mut.TaskID, id, string(mut.Status), string(mutRaw)); err != nil {
		return MutationRecord{}, workflow.NewError(workflow.ErrCodeUnknownEffect, "external operation may already exist; reconcile before retry")
	}
	approval.State = ApprovalConsumed
	approval.ConsumedAt = &now
	approvedRaw, _ := json.Marshal(approval)
	if _, err := tx.ExecContext(ctx, `UPDATE lma_workflow_approvals SET state=?,record_json=? WHERE id=?`, string(approval.State), string(approvedRaw), id); err != nil {
		return MutationRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return MutationRecord{}, err
	}
	return mut, nil
}

func (s *ApprovalStore) expireStaleSQL(ctx context.Context) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM lma_workflow_approvals WHERE state IN (?,?) AND expires_at<=?`, string(ApprovalPending), string(ApprovalApproved), s.clock.Now().UTC())
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	count := 0
	for _, id := range ids {
		_, err := s.mutateSQL(ctx, id, func(rec *ApprovalRecord) error {
			if (rec.State == ApprovalPending || rec.State == ApprovalApproved) && !s.clock.Now().UTC().Before(rec.ExpiresAt) {
				rec.State = ApprovalExpired
				count++
			}
			return nil
		})
		if err != nil {
			return count, err
		}
	}
	return count, nil
}

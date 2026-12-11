package store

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

// MigrateSQL creates or upgrades the hosted MySQL/MariaDB workflow tables.
// Private content for local-mode projects MUST NEVER be written to these tables;
// only minimal opaque coordination metadata may be stored in lma_workflow_local_coordination.
func MigrateSQL(ctx context.Context, db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS lma_workflow_runs (
			id VARCHAR(128) PRIMARY KEY,
			project_id VARCHAR(128) NOT NULL,
			principal_id VARCHAR(128) NOT NULL,
			idempotency_key VARCHAR(128) NULL,
			submission_hash VARCHAR(64) NOT NULL DEFAULT '',
			status VARCHAR(32) NOT NULL,
			active_plan_revision INT NOT NULL DEFAULT 0,
			version BIGINT NOT NULL DEFAULT 1,
			run_json MEDIUMTEXT NOT NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			UNIQUE KEY uniq_wf_idem (principal_id, project_id, idempotency_key),
			INDEX idx_wf_runs_project (project_id, created_at),
			INDEX idx_wf_runs_status (project_id, status, updated_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_workflow_plans (
			run_id VARCHAR(128) NOT NULL,
			project_id VARCHAR(128) NOT NULL,
			revision INT NOT NULL,
			plan_json MEDIUMTEXT NOT NULL,
			created_at DATETIME(6) NOT NULL,
			PRIMARY KEY (run_id, revision),
			INDEX idx_wf_plans_project (project_id, run_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_workflow_tasks (
			run_id VARCHAR(128) NOT NULL,
			project_id VARCHAR(128) NOT NULL,
			task_id VARCHAR(128) NOT NULL,
			status VARCHAR(32) NOT NULL,
			lease_epoch BIGINT NOT NULL DEFAULT 0,
			state_json MEDIUMTEXT NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (run_id, task_id),
			INDEX idx_wf_tasks_project (project_id, run_id, status)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_workflow_attempts (
			id VARCHAR(128) PRIMARY KEY,
			run_id VARCHAR(128) NOT NULL,
			project_id VARCHAR(128) NOT NULL,
			task_id VARCHAR(128) NOT NULL,
			attempt_number INT NOT NULL,
			lease_epoch BIGINT NOT NULL,
			status VARCHAR(32) NOT NULL,
			attempt_json MEDIUMTEXT NOT NULL,
			started_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			INDEX idx_wf_attempts_task (project_id, run_id, task_id, attempt_number)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_workflow_payloads (
			payload_id VARCHAR(128) PRIMARY KEY,
			run_id VARCHAR(128) NOT NULL,
			project_id VARCHAR(128) NOT NULL,
			task_id VARCHAR(128) NOT NULL DEFAULT '',
			attempt_id VARCHAR(128) NOT NULL DEFAULT '',
			media_type VARCHAR(128) NOT NULL,
			content_hash VARCHAR(64) NOT NULL,
			byte_size BIGINT NOT NULL,
			published TINYINT(1) NOT NULL DEFAULT 0,
			payload_bytes MEDIUMBLOB NOT NULL,
			created_at DATETIME(6) NOT NULL,
			committed_at DATETIME(6) NULL,
			INDEX idx_wf_payloads_orphan (project_id, published, created_at),
			INDEX idx_wf_payloads_run (project_id, run_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_workflow_outbox (
			sequence BIGINT AUTO_INCREMENT PRIMARY KEY,
			event_id VARCHAR(128) NOT NULL,
			run_id VARCHAR(128) NOT NULL,
			project_id VARCHAR(128) NOT NULL,
			task_id VARCHAR(128) NOT NULL DEFAULT '',
			attempt_id VARCHAR(128) NOT NULL DEFAULT '',
			event_type VARCHAR(64) NOT NULL,
			status VARCHAR(32) NOT NULL DEFAULT '',
			meta_json TEXT NULL,
			created_at DATETIME(6) NOT NULL,
			INDEX idx_wf_outbox_cursor (project_id, run_id, sequence)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_workflow_local_coordination (
			run_id VARCHAR(128) PRIMARY KEY,
			project_id VARCHAR(128) NOT NULL,
			connector_id VARCHAR(128) NOT NULL,
			status VARCHAR(32) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			INDEX idx_wf_local_coord_project (project_id, updated_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate workflow sql schema: %w", err)
		}
	}
	return nil
}

// SQLStore implements workflow.RunStore against hosted MySQL/MariaDB with
// transactional CAS, lease epoch fencing, and atomic outbox publication.
type SQLStore struct {
	DB *sql.DB
}

func (s SQLStore) CreateRun(ctx context.Context, run workflow.Run, initialPlan *workflow.PlanRevision) (workflow.Run, bool, error) {
	if s.DB == nil {
		return workflow.Run{}, false, workflow.NewError(workflow.ErrCodeInternal, "sql store DB is nil")
	}
	if err := run.Validate(); err != nil {
		return workflow.Run{}, false, err
	}
	if initialPlan != nil {
		if initialPlan.RunID != run.ID {
			return workflow.Run{}, false, workflow.NewError(workflow.ErrCodeInvalidContract, "initial plan run_id mismatch")
		}
		if err := initialPlan.Validate(run.Scope.ProjectID); err != nil {
			return workflow.Run{}, false, err
		}
	}
	run.Auth = nil
	if run.Version <= 0 {
		run.Version = 1
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return workflow.Run{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if run.IdempotencyKey != "" {
		var existingJSON, existingHash string
		err := tx.QueryRowContext(ctx,
			`SELECT run_json, submission_hash FROM lma_workflow_runs WHERE principal_id=? AND project_id=? AND idempotency_key=?`,
			run.Scope.PrincipalID, run.Scope.ProjectID, run.IdempotencyKey,
		).Scan(&existingJSON, &existingHash)
		if err == nil {
			if existingHash != run.SubmissionHash {
				return workflow.Run{}, false, workflow.NewError(workflow.ErrCodeIdempotencyMismatch, "idempotency key already used with different payload")
			}
			var existing workflow.Run
			if uerr := json.Unmarshal([]byte(existingJSON), &existing); uerr != nil {
				return workflow.Run{}, false, uerr
			}
			return existing, false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return workflow.Run{}, false, err
		}
	}

	if initialPlan != nil {
		run.ActivePlanRevision = initialPlan.Revision
	}
	runRaw, err := json.Marshal(run)
	if err != nil {
		return workflow.Run{}, false, err
	}
	var idemVal any
	if run.IdempotencyKey != "" {
		idemVal = run.IdempotencyKey
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO lma_workflow_runs (id, project_id, principal_id, idempotency_key, submission_hash, status, active_plan_revision, version, run_json, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		run.ID, run.Scope.ProjectID, run.Scope.PrincipalID, idemVal, run.SubmissionHash,
		string(run.Status), run.ActivePlanRevision, run.Version, string(runRaw), run.CreatedAt, run.UpdatedAt,
	); err != nil {
		return workflow.Run{}, false, workflow.WrapError(workflow.ErrCodeConflict, "failed to insert workflow run", err)
	}

	if initialPlan != nil {
		planRaw, err := json.Marshal(initialPlan)
		if err != nil {
			return workflow.Run{}, false, err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO lma_workflow_plans (run_id, project_id, revision, plan_json, created_at) VALUES (?,?,?,?,?)`,
			run.ID, run.Scope.ProjectID, initialPlan.Revision, string(planRaw), initialPlan.CreatedAt,
		); err != nil {
			return workflow.Run{}, false, err
		}
		for _, t := range initialPlan.Tasks {
			ts := workflow.TaskState{
				TaskID:           t.ID,
				Status:           workflow.TaskStatusPending,
				ValidationStatus: workflow.ValidationStatusNotRun,
				UpdatedAt:        run.CreatedAt,
			}
			tsRaw, _ := json.Marshal(ts)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO lma_workflow_tasks (run_id, project_id, task_id, status, lease_epoch, state_json, updated_at) VALUES (?,?,?,?,0,?,?)`,
				run.ID, run.Scope.ProjectID, t.ID, string(ts.Status), string(tsRaw), run.CreatedAt,
			); err != nil {
				return workflow.Run{}, false, err
			}
		}
	}

	if err := insertOutboxTx(ctx, tx, workflow.OutboxEvent{
		EventID:   "evt-" + uuid.NewString(),
		RunID:     run.ID,
		ProjectID: run.Scope.ProjectID,
		Type:      "run.created",
		Status:    string(run.Status),
		CreatedAt: run.CreatedAt,
	}); err != nil {
		return workflow.Run{}, false, err
	}

	if err := tx.Commit(); err != nil {
		return workflow.Run{}, false, err
	}
	return run, true, nil
}

func (s SQLStore) GetRun(ctx context.Context, projectID, runID string) (workflow.Run, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx,
		`SELECT run_json FROM lma_workflow_runs WHERE id=? AND project_id=?`,
		runID, projectID,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	if err != nil {
		return workflow.Run{}, err
	}
	var run workflow.Run
	if err := json.Unmarshal([]byte(raw), &run); err != nil {
		return workflow.Run{}, err
	}
	return run, nil
}

func (s SQLStore) ListRuns(ctx context.Context, filter workflow.ListRunsFilter) ([]workflow.Run, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	query := `SELECT run_json FROM lma_workflow_runs WHERE project_id=?`
	args := []any{filter.ProjectID}
	if filter.Status != "" {
		query += ` AND status=?`
		args = append(args, string(filter.Status))
	}
	query += ` ORDER BY created_at DESC, id ASC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]workflow.Run, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var r workflow.Run
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s SQLStore) TransitionRun(ctx context.Context, projectID, runID string, expectedVersion int64, next workflow.Run, event *workflow.OutboxEvent) (workflow.Run, error) {
	next.Auth = nil
	if err := next.Validate(); err != nil {
		return workflow.Run{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return workflow.Run{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var raw string
	err = tx.QueryRowContext(ctx,
		`SELECT run_json FROM lma_workflow_runs WHERE id=? AND project_id=? FOR UPDATE`,
		runID, projectID,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	if err != nil {
		return workflow.Run{}, err
	}
	var cur workflow.Run
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return workflow.Run{}, err
	}
	if cur.Version != expectedVersion {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeConflict, "run version conflict")
	}
	if cur.Status != next.Status {
		if _, err := workflow.TransitionRun(cur.Status, next.Status); err != nil {
			return workflow.Run{}, err
		}
	}
	next.ID = cur.ID
	next.Scope = cur.Scope
	next.Version = cur.Version + 1
	nextRaw, err := json.Marshal(next)
	if err != nil {
		return workflow.Run{}, err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE lma_workflow_runs SET status=?, active_plan_revision=?, version=?, run_json=?, updated_at=? WHERE id=? AND project_id=? AND version=?`,
		string(next.Status), next.ActivePlanRevision, next.Version, string(nextRaw), next.UpdatedAt, runID, projectID, expectedVersion,
	)
	if err != nil {
		return workflow.Run{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeConflict, "run version conflict")
	}
	if event != nil {
		ev := *event
		ev.RunID = runID
		ev.ProjectID = projectID
		if ev.EventID == "" {
			ev.EventID = "evt-" + uuid.NewString()
		}
		if err := insertOutboxTx(ctx, tx, ev); err != nil {
			return workflow.Run{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return workflow.Run{}, err
	}
	return next, nil
}

func (s SQLStore) SavePlanRevision(ctx context.Context, projectID string, plan workflow.PlanRevision, expectedRunVersion int64) (workflow.Run, error) {
	if err := plan.Validate(projectID); err != nil {
		return workflow.Run{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return workflow.Run{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var raw string
	err = tx.QueryRowContext(ctx,
		`SELECT run_json FROM lma_workflow_runs WHERE id=? AND project_id=? FOR UPDATE`,
		plan.RunID, projectID,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	if err != nil {
		return workflow.Run{}, err
	}
	var run workflow.Run
	if err := json.Unmarshal([]byte(raw), &run); err != nil {
		return workflow.Run{}, err
	}
	if run.Version != expectedRunVersion {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeConflict, "run version conflict")
	}
	planRaw, err := json.Marshal(plan)
	if err != nil {
		return workflow.Run{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO lma_workflow_plans (run_id, project_id, revision, plan_json, created_at) VALUES (?,?,?,?,?)`,
		plan.RunID, projectID, plan.Revision, string(planRaw), plan.CreatedAt,
	); err != nil {
		return workflow.Run{}, workflow.WrapError(workflow.ErrCodeConflict, "plan revision already exists", err)
	}
	for _, t := range plan.Tasks {
		ts := workflow.TaskState{
			TaskID:           t.ID,
			Status:           workflow.TaskStatusPending,
			ValidationStatus: workflow.ValidationStatusNotRun,
			UpdatedAt:        plan.CreatedAt,
		}
		tsRaw, _ := json.Marshal(ts)
		_, _ = tx.ExecContext(ctx,
			`INSERT IGNORE INTO lma_workflow_tasks (run_id, project_id, task_id, status, lease_epoch, state_json, updated_at) VALUES (?,?,?,?,0,?,?)`,
			plan.RunID, projectID, t.ID, string(ts.Status), string(tsRaw), plan.CreatedAt,
		)
	}
	run.ActivePlanRevision = plan.Revision
	run.Version++
	run.UpdatedAt = plan.CreatedAt
	runRaw, _ := json.Marshal(run)
	if _, err := tx.ExecContext(ctx,
		`UPDATE lma_workflow_runs SET active_plan_revision=?, version=?, run_json=?, updated_at=? WHERE id=? AND project_id=? AND version=?`,
		run.ActivePlanRevision, run.Version, string(runRaw), run.UpdatedAt, run.ID, projectID, expectedRunVersion,
	); err != nil {
		return workflow.Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return workflow.Run{}, err
	}
	return run, nil
}

func (s SQLStore) GetPlanRevision(ctx context.Context, projectID, runID string, revision int) (workflow.PlanRevision, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx,
		`SELECT plan_json FROM lma_workflow_plans WHERE run_id=? AND project_id=? AND revision=?`,
		runID, projectID, revision,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.PlanRevision{}, workflow.NewError(workflow.ErrCodeNotFound, "plan revision not found")
	}
	if err != nil {
		return workflow.PlanRevision{}, err
	}
	var plan workflow.PlanRevision
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		return workflow.PlanRevision{}, err
	}
	return plan, nil
}

func (s SQLStore) ListTaskStates(ctx context.Context, projectID, runID string) ([]workflow.TaskState, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT state_json FROM lma_workflow_tasks WHERE run_id=? AND project_id=? ORDER BY task_id ASC`,
		runID, projectID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]workflow.TaskState, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var ts workflow.TaskState
		if err := json.Unmarshal([]byte(raw), &ts); err != nil {
			return nil, err
		}
		out = append(out, ts)
	}
	return out, rows.Err()
}

func (s SQLStore) LeaseTaskAttempt(ctx context.Context, projectID, runID, taskID string, planRevision int, workerID string, attemptID string, now time.Time) (workflow.TaskAttempt, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var raw string
	var epoch int64
	err = tx.QueryRowContext(ctx,
		`SELECT state_json, lease_epoch FROM lma_workflow_tasks WHERE run_id=? AND project_id=? AND task_id=? FOR UPDATE`,
		runID, projectID, taskID,
	).Scan(&raw, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "task not found")
	}
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	var ts workflow.TaskState
	if err := json.Unmarshal([]byte(raw), &ts); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if ts.Status != workflow.TaskStatusPending && ts.Status != workflow.TaskStatusReady {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("task %q cannot be leased from %q", taskID, ts.Status))
	}
	epoch++
	ts.AttemptCount++
	ts.Status = workflow.TaskStatusLeased
	ts.LatestAttemptID = attemptID
	ts.UpdatedAt = now
	tsRaw, _ := json.Marshal(ts)
	if _, err := tx.ExecContext(ctx,
		`UPDATE lma_workflow_tasks SET status=?, lease_epoch=?, state_json=?, updated_at=? WHERE run_id=? AND project_id=? AND task_id=?`,
		string(ts.Status), epoch, string(tsRaw), now, runID, projectID, taskID,
	); err != nil {
		return workflow.TaskAttempt{}, err
	}
	att := workflow.TaskAttempt{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               attemptID,
		RunID:            runID,
		TaskID:           taskID,
		PlanRevision:     planRevision,
		AttemptNumber:    ts.AttemptCount,
		LeaseEpoch:       epoch,
		WorkerID:         workerID,
		Status:           workflow.AttemptStatusLeased,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		StartedAt:        now,
		UpdatedAt:        now,
	}
	attRaw, _ := json.Marshal(att)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO lma_workflow_attempts (id, run_id, project_id, task_id, attempt_number, lease_epoch, status, attempt_json, started_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?)`,
		att.ID, runID, projectID, taskID, att.AttemptNumber, att.LeaseEpoch, string(att.Status), string(attRaw), now, now,
	); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if err := tx.Commit(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	return att, nil
}

func (s SQLStore) UpdateAttemptStatus(ctx context.Context, projectID, runID, attemptID string, leaseEpoch int64, nextStatus workflow.AttemptStatus, taskStatus workflow.TaskStatus, errCode workflow.ErrorCode, errMsg string, now time.Time) (workflow.TaskAttempt, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var attRaw string
	err = tx.QueryRowContext(ctx,
		`SELECT attempt_json FROM lma_workflow_attempts WHERE id=? AND run_id=? AND project_id=? FOR UPDATE`,
		attemptID, runID, projectID,
	).Scan(&attRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "attempt not found")
	}
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	var att workflow.TaskAttempt
	if err := json.Unmarshal([]byte(attRaw), &att); err != nil {
		return workflow.TaskAttempt{}, err
	}

	var tsRaw string
	var curEpoch int64
	err = tx.QueryRowContext(ctx,
		`SELECT state_json, lease_epoch FROM lma_workflow_tasks WHERE run_id=? AND project_id=? AND task_id=? FOR UPDATE`,
		runID, projectID, att.TaskID,
	).Scan(&tsRaw, &curEpoch)
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	if curEpoch != leaseEpoch || att.LeaseEpoch != leaseEpoch {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeStaleLease, "stale lease epoch")
	}
	var ts workflow.TaskState
	if err := json.Unmarshal([]byte(tsRaw), &ts); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if att.Status != nextStatus {
		if _, err := workflow.TransitionAttempt(att.Status, nextStatus); err != nil {
			return workflow.TaskAttempt{}, err
		}
	}
	if ts.Status != taskStatus {
		if _, err := workflow.TransitionTask(ts.Status, taskStatus); err != nil {
			return workflow.TaskAttempt{}, err
		}
	}
	att.Status = nextStatus
	att.ErrorCode = errCode
	att.ErrorMessage = errMsg
	att.UpdatedAt = now
	if nextStatus.IsTerminal() {
		t := now
		att.CompletedAt = &t
	}
	ts.Status = taskStatus
	ts.ErrorCode = errCode
	ts.ErrorMessage = errMsg
	ts.UpdatedAt = now

	newAttRaw, _ := json.Marshal(att)
	newTSRaw, _ := json.Marshal(ts)
	if _, err := tx.ExecContext(ctx,
		`UPDATE lma_workflow_attempts SET status=?, attempt_json=?, updated_at=? WHERE id=? AND run_id=? AND project_id=?`,
		string(att.Status), string(newAttRaw), now, attemptID, runID, projectID,
	); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE lma_workflow_tasks SET status=?, state_json=?, updated_at=? WHERE run_id=? AND project_id=? AND task_id=? AND lease_epoch=?`,
		string(ts.Status), string(newTSRaw), now, runID, projectID, att.TaskID, leaseEpoch,
	); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if err := tx.Commit(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	return att, nil
}

func (s SQLStore) StagePayload(ctx context.Context, rec workflow.PayloadRecord, data []byte) (workflow.PayloadRecord, error) {
	if int64(len(data)) > workflow.DefaultMaxPayloadBytes {
		return workflow.PayloadRecord{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, "staged payload exceeds maximum size")
	}
	rec.ContentHash = workflow.ComputeBytesHash(data)
	rec.ByteSize = int64(len(data))
	rec.Published = false
	rec.CommittedAt = nil
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_workflow_payloads (payload_id, run_id, project_id, task_id, attempt_id, media_type, content_hash, byte_size, published, payload_bytes, created_at)
		 VALUES (?,?,?,?,?,?,?,?,0,?,?)`,
		rec.PayloadID, rec.RunID, rec.ProjectID, rec.TaskID, rec.AttemptID, rec.MediaType, rec.ContentHash, rec.ByteSize, data, rec.CreatedAt,
	); err != nil {
		return workflow.PayloadRecord{}, workflow.WrapError(workflow.ErrCodeConflict, "failed to stage payload", err)
	}
	return rec, nil
}

func (s SQLStore) ReadPayload(ctx context.Context, projectID, payloadID string, allowStaged bool) (workflow.PayloadRecord, []byte, error) {
	var rec workflow.PayloadRecord
	var data []byte
	var published int
	var committedAt sql.NullTime
	err := s.DB.QueryRowContext(ctx,
		`SELECT payload_id, run_id, project_id, task_id, attempt_id, media_type, content_hash, byte_size, published, payload_bytes, created_at, committed_at
		 FROM lma_workflow_payloads WHERE payload_id=? AND project_id=?`,
		payloadID, projectID,
	).Scan(&rec.PayloadID, &rec.RunID, &rec.ProjectID, &rec.TaskID, &rec.AttemptID, &rec.MediaType, &rec.ContentHash, &rec.ByteSize, &published, &data, &rec.CreatedAt, &committedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.PayloadRecord{}, nil, workflow.NewError(workflow.ErrCodeNotFound, "payload not found")
	}
	if err != nil {
		return workflow.PayloadRecord{}, nil, err
	}
	rec.Published = published != 0
	if committedAt.Valid {
		t := committedAt.Time
		rec.CommittedAt = &t
	}
	if !rec.Published && !allowStaged {
		return workflow.PayloadRecord{}, nil, workflow.NewError(workflow.ErrCodeForbidden, "unpublished staged payload is not publicly readable")
	}
	return rec, data, nil
}

func (s SQLStore) CommitAttemptAcceptance(ctx context.Context, projectID string, attempt workflow.TaskAttempt, event *workflow.OutboxEvent) (workflow.TaskAttempt, error) {
	if err := attempt.Validate(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if err := workflow.ValidateTaskAcceptance(attempt); err != nil {
		return workflow.TaskAttempt{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var tsRaw string
	var curEpoch int64
	err = tx.QueryRowContext(ctx,
		`SELECT state_json, lease_epoch FROM lma_workflow_tasks WHERE run_id=? AND project_id=? AND task_id=? FOR UPDATE`,
		attempt.RunID, projectID, attempt.TaskID,
	).Scan(&tsRaw, &curEpoch)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "task not found")
	}
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	if curEpoch != attempt.LeaseEpoch {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeStaleLease, "stale lease epoch")
	}

	now := attempt.UpdatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE lma_workflow_payloads SET published=1, committed_at=? WHERE payload_id=? AND project_id=? AND run_id=? AND content_hash=?`,
		now, attempt.Output.PayloadID, projectID, attempt.RunID, attempt.Output.ContentHash,
	)
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeValidationFailed, "staged payload missing or hash mismatch")
	}

	var ts workflow.TaskState
	_ = json.Unmarshal([]byte(tsRaw), &ts)
	attempt.Output.Published = true
	attempt.Output.CommittedAt = now
	attempt.CompletedAt = &now
	outCopy := *attempt.Output
	ts.Status = workflow.TaskStatusAccepted
	ts.AcceptedAttemptID = attempt.ID
	ts.AcceptedOutput = &outCopy
	ts.ValidationStatus = attempt.ValidationStatus
	ts.UpdatedAt = now

	attRaw, _ := json.Marshal(attempt)
	newTSRaw, _ := json.Marshal(ts)
	if _, err := tx.ExecContext(ctx,
		`UPDATE lma_workflow_attempts SET status=?, attempt_json=?, updated_at=? WHERE id=? AND run_id=? AND project_id=?`,
		string(attempt.Status), string(attRaw), now, attempt.ID, attempt.RunID, projectID,
	); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE lma_workflow_tasks SET status=?, state_json=?, updated_at=? WHERE run_id=? AND project_id=? AND task_id=? AND lease_epoch=?`,
		string(ts.Status), string(newTSRaw), now, attempt.RunID, projectID, attempt.TaskID, attempt.LeaseEpoch,
	); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if event != nil {
		ev := *event
		ev.RunID = attempt.RunID
		ev.ProjectID = projectID
		ev.TaskID = attempt.TaskID
		ev.AttemptID = attempt.ID
		if ev.EventID == "" {
			ev.EventID = "evt-" + uuid.NewString()
		}
		if err := insertOutboxTx(ctx, tx, ev); err != nil {
			return workflow.TaskAttempt{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	return attempt, nil
}

func (s SQLStore) SkipTask(ctx context.Context, projectID, runID, taskID string, reason string, now time.Time) (workflow.TaskState, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return workflow.TaskState{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var tsRaw string
	err = tx.QueryRowContext(ctx,
		`SELECT state_json FROM lma_workflow_tasks WHERE run_id=? AND project_id=? AND task_id=? FOR UPDATE`,
		runID, projectID, taskID,
	).Scan(&tsRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.TaskState{}, workflow.NewError(workflow.ErrCodeNotFound, "task not found")
	}
	if err != nil {
		return workflow.TaskState{}, err
	}
	var ts workflow.TaskState
	_ = json.Unmarshal([]byte(tsRaw), &ts)
	if _, err := workflow.TransitionTask(ts.Status, workflow.TaskStatusSkipped); err != nil {
		return workflow.TaskState{}, err
	}
	ts.Status = workflow.TaskStatusSkipped
	ts.ErrorMessage = reason
	ts.UpdatedAt = now
	newRaw, _ := json.Marshal(ts)
	if _, err := tx.ExecContext(ctx,
		`UPDATE lma_workflow_tasks SET status=?, state_json=?, updated_at=? WHERE run_id=? AND project_id=? AND task_id=?`,
		string(ts.Status), string(newRaw), now, runID, projectID, taskID,
	); err != nil {
		return workflow.TaskState{}, err
	}
	if err := insertOutboxTx(ctx, tx, workflow.OutboxEvent{
		EventID:   "evt-" + uuid.NewString(),
		RunID:     runID,
		ProjectID: projectID,
		TaskID:    taskID,
		Type:      "task.skipped",
		Status:    string(workflow.TaskStatusSkipped),
		CreatedAt: now,
	}); err != nil {
		return workflow.TaskState{}, err
	}
	if err := tx.Commit(); err != nil {
		return workflow.TaskState{}, err
	}
	return ts, nil
}

func (s SQLStore) ListAttempts(ctx context.Context, projectID, runID, taskID string) ([]workflow.TaskAttempt, error) {
	query := `SELECT attempt_json FROM lma_workflow_attempts WHERE run_id=? AND project_id=?`
	args := []any{runID, projectID}
	if taskID != "" {
		query += ` AND task_id=?`
		args = append(args, taskID)
	}
	query += ` ORDER BY task_id ASC, attempt_number ASC`
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]workflow.TaskAttempt, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var att workflow.TaskAttempt
		if err := json.Unmarshal([]byte(raw), &att); err != nil {
			return nil, err
		}
		out = append(out, att)
	}
	return out, rows.Err()
}

func (s SQLStore) ListEvents(ctx context.Context, projectID, runID string, afterSequence int64, limit int) ([]workflow.OutboxEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT sequence, event_id, run_id, project_id, task_id, attempt_id, event_type, status, meta_json, created_at
		 FROM lma_workflow_outbox WHERE project_id=? AND run_id=? AND sequence>? ORDER BY sequence ASC LIMIT ?`,
		projectID, runID, afterSequence, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]workflow.OutboxEvent, 0)
	for rows.Next() {
		var ev workflow.OutboxEvent
		var metaJSON sql.NullString
		if err := rows.Scan(&ev.Sequence, &ev.EventID, &ev.RunID, &ev.ProjectID, &ev.TaskID, &ev.AttemptID, &ev.Type, &ev.Status, &metaJSON, &ev.CreatedAt); err != nil {
			return nil, err
		}
		if metaJSON.Valid && metaJSON.String != "" {
			_ = json.Unmarshal([]byte(metaJSON.String), &ev.Meta)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s SQLStore) DeleteRun(ctx context.Context, projectID, runID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM lma_workflow_runs WHERE id=? AND project_id=?`, runID, projectID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	_, _ = tx.ExecContext(ctx, `DELETE FROM lma_workflow_plans WHERE run_id=? AND project_id=?`, runID, projectID)
	_, _ = tx.ExecContext(ctx, `DELETE FROM lma_workflow_tasks WHERE run_id=? AND project_id=?`, runID, projectID)
	_, _ = tx.ExecContext(ctx, `DELETE FROM lma_workflow_attempts WHERE run_id=? AND project_id=?`, runID, projectID)
	_, _ = tx.ExecContext(ctx, `DELETE FROM lma_workflow_payloads WHERE run_id=? AND project_id=?`, runID, projectID)
	_, _ = tx.ExecContext(ctx, `DELETE FROM lma_workflow_outbox WHERE run_id=? AND project_id=?`, runID, projectID)
	_, _ = tx.ExecContext(ctx, `DELETE FROM lma_workflow_budgets WHERE run_id=?`, runID)
	return tx.Commit()
}

func (s SQLStore) CleanupStagedOrphans(ctx context.Context, projectID string, olderThan time.Time) (int, error) {
	res, err := s.DB.ExecContext(ctx,
		`DELETE FROM lma_workflow_payloads WHERE project_id=? AND published=0 AND created_at<?`,
		projectID, olderThan,
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func insertOutboxTx(ctx context.Context, tx *sql.Tx, ev workflow.OutboxEvent) error {
	var metaJSON any
	if len(ev.Meta) > 0 {
		b, _ := json.Marshal(ev.Meta)
		metaJSON = string(b)
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO lma_workflow_outbox (event_id, run_id, project_id, task_id, attempt_id, event_type, status, meta_json, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		ev.EventID, ev.RunID, ev.ProjectID, ev.TaskID, ev.AttemptID, ev.Type, ev.Status, metaJSON, ev.CreatedAt,
	)
	return err
}

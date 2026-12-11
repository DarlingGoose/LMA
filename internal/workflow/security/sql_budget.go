package security

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
	"github.com/google/uuid"
)

// SQLBudgetAccountant serializes reservations across API processes with a
// row lock. Reservations left by a crashed worker are charged conservatively.
type SQLBudgetAccountant struct{ DB *sql.DB }

type sqlBudgetState struct {
	Limit     workflow.Budget                 `json:"limit"`
	Usage     workflow.BudgetUsage            `json:"usage"`
	StartedAt time.Time                       `json:"started_at"`
	Pending   map[string]sqlBudgetReservation `json:"pending"`
}
type sqlBudgetReservation struct {
	wscheduler.BudgetReservation
	CreatedAt time.Time `json:"created_at"`
}

func MigrateSQLBudget(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_workflow_budgets (
		run_id VARCHAR(128) PRIMARY KEY,
		state_json MEDIUMTEXT NOT NULL,
		updated_at DATETIME(6) NOT NULL
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	return err
}

func (a *SQLBudgetAccountant) EnsureRun(ctx context.Context, run workflow.Run) error {
	if a == nil || a.DB == nil {
		return workflow.NewError(workflow.ErrCodeInternal, "workflow budget database is unavailable")
	}
	st := sqlBudgetState{Limit: run.Snapshot.Budget, StartedAt: run.CreatedAt, Pending: map[string]sqlBudgetReservation{}}
	raw, _ := json.Marshal(st)
	_, err := a.DB.ExecContext(ctx, `INSERT IGNORE INTO lma_workflow_budgets (run_id,state_json,updated_at) VALUES (?,?,?)`, run.ID, string(raw), time.Now().UTC())
	return err
}

func (a *SQLBudgetAccountant) mutate(ctx context.Context, runID string, fn func(*sqlBudgetState) error) error {
	if a == nil || a.DB == nil {
		return workflow.NewError(workflow.ErrCodeInternal, "workflow budget database is unavailable")
	}
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	if err = tx.QueryRowContext(ctx, `SELECT state_json FROM lma_workflow_budgets WHERE run_id=? FOR UPDATE`, runID).Scan(&raw); err != nil {
		if err == sql.ErrNoRows {
			return workflow.NewError(workflow.ErrCodeNotFound, "run budget not initialized")
		}
		return err
	}
	var st sqlBudgetState
	if err = json.Unmarshal([]byte(raw), &st); err != nil {
		return err
	}
	if st.Pending == nil {
		st.Pending = map[string]sqlBudgetReservation{}
	}
	if err = fn(&st); err != nil {
		return err
	}
	rawBytes, _ := json.Marshal(st)
	if _, err = tx.ExecContext(ctx, `UPDATE lma_workflow_budgets SET state_json=?,updated_at=? WHERE run_id=?`, string(rawBytes), time.Now().UTC(), runID); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *SQLBudgetAccountant) Reserve(ctx context.Context, runID, taskID string, estTokens int64, modelCalls, toolCalls int) (wscheduler.BudgetReservation, error) {
	if modelCalls > 0 && estTokens <= 0 {
		estTokens = 512
	}
	var result wscheduler.BudgetReservation
	err := a.mutate(ctx, runID, func(st *sqlBudgetState) error {
		now := time.Now().UTC()
		if st.Limit.MaxWallTimeMS > 0 && now.Sub(st.StartedAt).Milliseconds() > st.Limit.MaxWallTimeMS {
			return workflow.NewError(workflow.ErrCodeBudgetExhausted, "run wall-time budget exceeded")
		}
		var pendingTokens int64
		var pendingModels, pendingTools int
		for id, p := range st.Pending {
			if now.Sub(p.CreatedAt) > 20*time.Minute {
				st.Usage.Tokens += p.ReservedTokens
				st.Usage.ModelCalls += p.ReservedCalls
				st.Usage.ToolCalls += p.ReservedTools
				delete(st.Pending, id)
				continue
			}
			pendingTokens += p.ReservedTokens
			pendingModels += p.ReservedCalls
			pendingTools += p.ReservedTools
		}
		if st.Limit.MaxTokens > 0 && st.Usage.Tokens+pendingTokens+estTokens > st.Limit.MaxTokens {
			return workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("token budget exceeded (%d/%d)", st.Usage.Tokens+pendingTokens+estTokens, st.Limit.MaxTokens))
		}
		if st.Limit.MaxModelCalls > 0 && st.Usage.ModelCalls+pendingModels+modelCalls > st.Limit.MaxModelCalls {
			return workflow.NewError(workflow.ErrCodeBudgetExhausted, "model call budget exceeded")
		}
		if st.Limit.MaxToolCalls > 0 && st.Usage.ToolCalls+pendingTools+toolCalls > st.Limit.MaxToolCalls {
			return workflow.NewError(workflow.ErrCodeBudgetExhausted, "tool call budget exceeded")
		}
		result = wscheduler.BudgetReservation{ID: "bres-" + uuid.NewString(), RunID: runID, TaskID: taskID, ReservedTokens: estTokens, ReservedCalls: modelCalls, ReservedTools: toolCalls}
		st.Pending[result.ID] = sqlBudgetReservation{BudgetReservation: result, CreatedAt: now}
		return nil
	})
	return result, err
}

func (a *SQLBudgetAccountant) Reconcile(ctx context.Context, res wscheduler.BudgetReservation, actual wscheduler.ActualUsage) error {
	return a.mutate(ctx, res.RunID, func(st *sqlBudgetState) error {
		pending, ok := st.Pending[res.ID]
		if !ok {
			return nil
		}
		delete(st.Pending, res.ID)
		tokens := actual.Tokens
		if tokens <= 0 {
			tokens = pending.ReservedTokens
		}
		st.Usage.Tokens += tokens
		st.Usage.ModelCalls += actual.ModelCall
		st.Usage.ToolCalls += actual.ToolCall
		return nil
	})
}

func (a *SQLBudgetAccountant) Release(ctx context.Context, res wscheduler.BudgetReservation) {
	_ = a.mutate(ctx, res.RunID, func(st *sqlBudgetState) error { delete(st.Pending, res.ID); return nil })
}

func (a *SQLBudgetAccountant) Usage(ctx context.Context, runID string) (workflow.BudgetUsage, error) {
	var raw string
	if err := a.DB.QueryRowContext(ctx, `SELECT state_json FROM lma_workflow_budgets WHERE run_id=?`, runID).Scan(&raw); err != nil {
		return workflow.BudgetUsage{}, err
	}
	var st sqlBudgetState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return workflow.BudgetUsage{}, err
	}
	st.Usage.ElapsedMS = time.Since(st.StartedAt).Milliseconds()
	return st.Usage, nil
}

var _ wscheduler.BudgetAccountant = (*SQLBudgetAccountant)(nil)

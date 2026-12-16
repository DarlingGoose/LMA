package apiserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// Background jobs are independent of foreground subscriptions. An owner must
// explicitly create one; the lease makes the recurring read safe across pods.
type widgetBackgroundJob struct {
	ID         string         `json:"id"`
	Connector  string         `json:"connector_id"`
	Plugin     string         `json:"plugin_id"`
	Widget     string         `json:"widget_id"`
	Source     string         `json:"source_id"`
	Revision   int            `json:"revision"`
	Parameters map[string]any `json:"parameters"`
	Interval   int            `json:"interval_seconds"`
	Status     string         `json:"status"`
	LastRun    sql.NullTime   `json:"-"`
	NextRun    time.Time      `json:"next_run_at"`
}

type createWidgetBackgroundJob struct {
	Connector  string         `json:"connector_id"`
	Plugin     string         `json:"plugin_id"`
	Widget     string         `json:"widget_id"`
	Source     string         `json:"source_id"`
	Revision   int            `json:"revision"`
	Parameters map[string]any `json:"parameters"`
	Interval   int            `json:"interval_seconds"`
}

func migrateWidgetBackgroundJobs(ctx context.Context, db *sql.DB) error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS lma_widget_background_jobs (
		 job_id CHAR(36) NOT NULL PRIMARY KEY, owner_user_id VARCHAR(36) NOT NULL,
		 owner_slot TINYINT UNSIGNED NOT NULL, connector_id VARCHAR(64) NOT NULL,
		 plugin_id VARCHAR(128) NOT NULL, widget_id VARCHAR(128) NOT NULL, source_id VARCHAR(128) NOT NULL,
		 revision INT NOT NULL, parameters_json TEXT NOT NULL, interval_seconds INT NOT NULL,
		 status VARCHAR(24) NOT NULL DEFAULT 'pending', enabled BOOLEAN NOT NULL DEFAULT TRUE,
		 result_hash CHAR(64) NOT NULL DEFAULT '',
		 last_run_at DATETIME(6) NULL, next_run_at DATETIME(6) NOT NULL,
		 lease_token CHAR(36) NULL, lease_until DATETIME(6) NULL, created_at DATETIME(6) NOT NULL,
		 UNIQUE KEY idx_widget_background_slot (owner_user_id,owner_slot),
		 INDEX idx_widget_background_due (next_run_at,lease_until)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_widget_background_notifications (
		 notification_id CHAR(36) NOT NULL PRIMARY KEY, owner_user_id VARCHAR(36) NOT NULL,
		 job_id CHAR(36) NOT NULL, kind VARCHAR(24) NOT NULL, created_at DATETIME(6) NOT NULL,
		 INDEX idx_widget_background_notice_owner (owner_user_id,created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func (s *widgetRuntime) backgroundOwner(r *http.Request) (string, bool) {
	if s.mcp.SessionUser == nil {
		return "", false
	}
	u, err := s.mcp.SessionUser(r)
	if err != nil || u == nil || u.UserID == "" {
		return "", false
	}
	return u.UserID, true
}

func (s *widgetRuntime) auditBackground(ctx context.Context, owner, action, outcome, id string) {
	if s.mcp.OnAudit != nil {
		s.mcp.OnAudit(ctx, owner, "widget.background."+action, "user", owner, outcome, map[string]any{"job_id": id})
	}
}

func (s *widgetRuntime) HandleBackgroundJobs(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.backgroundOwner(r)
	if !ok {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if r.Method == http.MethodGet {
		rows, err := s.db.QueryContext(r.Context(), `SELECT job_id,connector_id,plugin_id,widget_id,source_id,revision,parameters_json,interval_seconds,status,last_run_at,next_run_at FROM lma_widget_background_jobs WHERE owner_user_id=? ORDER BY created_at DESC`, owner)
		if err != nil {
			widgetError(w, 500, "background jobs unavailable")
			return
		}
		defer rows.Close()
		items := make([]map[string]any, 0)
		for rows.Next() {
			var j widgetBackgroundJob
			var params string
			if rows.Scan(&j.ID, &j.Connector, &j.Plugin, &j.Widget, &j.Source, &j.Revision, &params, &j.Interval, &j.Status, &j.LastRun, &j.NextRun) != nil {
				widgetError(w, 500, "background jobs unavailable")
				return
			}
			_ = json.Unmarshal([]byte(params), &j.Parameters)
			var lastRun any
			if j.LastRun.Valid {
				lastRun = j.LastRun.Time
			}
			items = append(items, map[string]any{"id": j.ID, "connector_id": j.Connector, "plugin_id": j.Plugin, "widget_id": j.Widget, "source_id": j.Source, "revision": j.Revision, "parameters": j.Parameters, "interval_seconds": j.Interval, "status": j.Status, "last_run_at": lastRun, "next_run_at": j.NextRun})
		}
		if rows.Err() != nil {
			widgetError(w, 500, "background jobs unavailable")
			return
		}
		writeWidgetJSON(w, 200, map[string]any{"items": items})
		return
	}
	var input createWidgetBackgroundJob
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.Interval < 60 || input.Interval > 3600 || input.Revision < 1 || input.Connector == "" || input.Plugin == "" || input.Widget == "" || input.Source == "" || len(input.Connector) > 64 || len(input.Plugin) > 128 || len(input.Widget) > 128 || len(input.Source) > 128 {
		widgetError(w, 400, "invalid background job; interval must be 60–3600 seconds")
		return
	}
	// Preflight through the same widget source and MCP authorization path as a
	// foreground snapshot. The worker repeats these checks on every run.
	status, _, err := s.backgroundSnapshot(r.Context(), owner, input)
	if err != nil {
		widgetError(w, status, "widget source is unavailable or not authorized")
		return
	}
	parameters, err := json.Marshal(input.Parameters)
	if err != nil || len(parameters) > 12<<10 {
		widgetError(w, 400, "invalid widget parameters")
		return
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	for slot := 0; slot < 8; slot++ {
		_, err = s.db.ExecContext(r.Context(), `INSERT INTO lma_widget_background_jobs (job_id,owner_user_id,owner_slot,connector_id,plugin_id,widget_id,source_id,revision,parameters_json,interval_seconds,next_run_at,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, id, owner, slot, input.Connector, input.Plugin, input.Widget, input.Source, input.Revision, parameters, input.Interval, now.Add(time.Duration(input.Interval)*time.Second), now)
		if err == nil {
			s.auditBackground(r.Context(), owner, "create", "allowed", id)
			writeWidgetJSON(w, 201, map[string]any{"id": id, "status": "pending"})
			return
		}
		// A concurrent creator may have taken this slot. Other database errors
		// should not be mistaken for a quota violation.
		if !isWidgetDuplicateKey(err) {
			widgetError(w, 500, "background job store unavailable")
			return
		}
	}
	widgetError(w, 429, "background job quota exceeded (8 per user)")
}

func (s *widgetRuntime) HandleBackgroundJob(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.backgroundOwner(r)
	if !ok {
		widgetError(w, 401, "authentication required")
		return
	}
	id := mux.Vars(r)["jobId"]
	if uuid.Validate(id) != nil {
		widgetError(w, 400, "invalid job ID")
		return
	}
	result, err := s.db.ExecContext(r.Context(), `DELETE FROM lma_widget_background_jobs WHERE job_id=? AND owner_user_id=?`, id, owner)
	if err != nil {
		widgetError(w, 500, "background job store unavailable")
		return
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		widgetError(w, 404, "background job not found")
		return
	}
	s.auditBackground(r.Context(), owner, "cancel", "allowed", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *widgetRuntime) HandleBackgroundNotifications(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.backgroundOwner(r)
	if !ok {
		widgetError(w, 401, "authentication required")
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT notification_id,job_id,kind,created_at FROM lma_widget_background_notifications WHERE owner_user_id=? ORDER BY created_at DESC LIMIT 100`, owner)
	if err != nil {
		widgetError(w, 500, "notifications unavailable")
		return
	}
	defer rows.Close()
	items := make([]map[string]any, 0)
	for rows.Next() {
		var id, job, kind string
		var at time.Time
		if rows.Scan(&id, &job, &kind, &at) != nil {
			widgetError(w, 500, "notifications unavailable")
			return
		}
		items = append(items, map[string]any{"id": id, "job_id": job, "kind": kind, "created_at": at})
	}
	if rows.Err() != nil {
		widgetError(w, 500, "notifications unavailable")
		return
	}
	writeWidgetJSON(w, 200, map[string]any{"items": items})
}

func (s *widgetRuntime) HandleBackgroundNotification(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.backgroundOwner(r)
	if !ok {
		widgetError(w, 401, "authentication required")
		return
	}
	id := mux.Vars(r)["notificationId"]
	if uuid.Validate(id) != nil {
		widgetError(w, 400, "invalid notification ID")
		return
	}
	result, err := s.db.ExecContext(r.Context(), `DELETE FROM lma_widget_background_notifications WHERE notification_id=? AND owner_user_id=?`, id, owner)
	if err != nil {
		widgetError(w, 500, "notifications unavailable")
		return
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		widgetError(w, 404, "notification not found")
		return
	}
	w.WriteHeader(204)
}

func writeWidgetJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func isWidgetDuplicateKey(err error) bool {
	var myErr *mysql.MySQLError
	return errors.As(err, &myErr) && myErr.Number == 1062
}

// backgroundSnapshot deliberately creates a synthetic, scoped browser actor.
// It carries only the job owner's ID and is used solely by the server's
// read-only snapshot route. MCP still checks connector ownership, policy,
// grants, schema, rate limits, and connector state on every execution.
func (s *widgetRuntime) backgroundSnapshot(ctx context.Context, owner string, input createWidgetBackgroundJob) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, _ := json.Marshal(widgetRequest{Revision: input.Revision, Parameters: input.Parameters})
	r := httptest.NewRequest(http.MethodPost, "/v1/widgets/background", bytes.NewReader(body)).WithContext(ctx)
	r = mux.SetURLVars(r, map[string]string{"connectorId": input.Connector, "pluginId": input.Plugin, "widgetId": input.Widget, "sourceId": input.Source})
	local := &widgetRuntime{db: s.db, connectors: s.connectors, mcp: s.mcp}
	local.mcp.SessionUser = func(*http.Request) (*session.UserSessionData, error) {
		return &session.UserSessionData{UserID: owner, SignedIn: true}, nil
	}
	w := httptest.NewRecorder()
	local.HandleSnapshot(w, r)
	if w.Code != 200 {
		return w.Code, nil, errors.New("source unavailable")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(w.Body.Bytes(), &envelope) != nil ||
		len(envelope.Data) > widgetMaxSourceBytes {

		return 502, nil, errors.New("invalid source result")
	}
	return 200, envelope.Data, nil
}

func (s *widgetRuntime) runBackgroundJobs(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.runOneBackgroundJob(ctx)
		}
	}
}

func (s *widgetRuntime) runOneBackgroundJob(ctx context.Context) {
	now := time.Now().UTC()
	rows, err := s.db.QueryContext(ctx, `SELECT job_id,owner_user_id,connector_id,plugin_id,widget_id,source_id,revision,parameters_json,interval_seconds,status,result_hash FROM lma_widget_background_jobs WHERE enabled=TRUE AND next_run_at<=? AND (lease_until IS NULL OR lease_until<?) ORDER BY next_run_at LIMIT 8`, now, now)
	if err != nil {
		return
	}
	type due struct {
		id, owner, connector, plugin, widget, source, params, status, hash string
		revision, interval                                                 int
	}
	jobs := make([]due, 0, 8)
	for rows.Next() {
		var j due
		if rows.Scan(&j.id, &j.owner, &j.connector, &j.plugin, &j.widget, &j.source, &j.revision, &j.params, &j.interval, &j.status, &j.hash) == nil {
			jobs = append(jobs, j)
		}
	}
	rows.Close()
	for _, j := range jobs {
		lease := uuid.NewString()
		res, err := s.db.ExecContext(ctx, `UPDATE lma_widget_background_jobs SET lease_token=?,lease_until=? WHERE job_id=? AND enabled=TRUE AND next_run_at<=? AND (lease_until IS NULL OR lease_until<?)`, lease, now.Add(45*time.Second), j.id, now, now)
		if err != nil {
			continue
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			continue
		}
		var params map[string]any
		if json.Unmarshal([]byte(j.params), &params) != nil {
			params = nil
		}
		code, data, runErr := s.backgroundSnapshot(ctx, j.owner, createWidgetBackgroundJob{Connector: j.connector, Plugin: j.plugin, Widget: j.widget, Source: j.source, Revision: j.revision, Parameters: params})
		nextStatus := "ok"
		nextHash := j.hash
		notice := ""
		if runErr != nil {
			nextStatus = "unavailable"
			if code == 401 || code == 403 || code == 404 {
				nextStatus = "revoked"
			}
			if j.status != "unavailable" && j.status != "revoked" {
				notice = nextStatus
			}
		} else {
			h := sha256.Sum256(data)
			nextHash = hex.EncodeToString(h[:])
			if j.hash != "" && j.hash != nextHash {
				notice = "changed"
			}
			if j.status == "unavailable" {
				notice = "recovered"
			}
		}
		// Completion and notification share a transaction. A deleted job or
		// superseded lease cannot publish a late result after cancellation.
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			continue
		}
		res, err = tx.ExecContext(ctx, `UPDATE lma_widget_background_jobs SET status=?,enabled=?,result_hash=?,last_run_at=?,next_run_at=?,lease_token=NULL,lease_until=NULL WHERE job_id=? AND lease_token=? AND enabled=TRUE`, nextStatus, nextStatus != "revoked", nextHash, time.Now().UTC(), time.Now().UTC().Add(time.Duration(j.interval)*time.Second), j.id, lease)
		if err != nil {
			_ = tx.Rollback()
			continue
		}
		n, _ = res.RowsAffected()
		if n == 0 {
			_ = tx.Rollback()
			continue
		}
		if notice != "" {
			_, err = tx.ExecContext(ctx, `INSERT INTO lma_widget_background_notifications (notification_id,owner_user_id,job_id,kind,created_at) VALUES (?,?,?,?,?)`, uuid.NewString(), j.owner, j.id, notice, time.Now().UTC())
			if err != nil {
				_ = tx.Rollback()
				continue
			}
			_, err = tx.ExecContext(ctx, `DELETE FROM lma_widget_background_notifications WHERE owner_user_id=? AND notification_id NOT IN (SELECT notification_id FROM (SELECT notification_id FROM lma_widget_background_notifications WHERE owner_user_id=? ORDER BY created_at DESC LIMIT 100) recent)`, j.owner, j.owner)
			if err != nil {
				_ = tx.Rollback()
				continue
			}
		}
		if tx.Commit() == nil {
			s.auditBackground(ctx, j.owner, "run", nextStatus, j.id)
		}
	}
}

package shares

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/google/uuid"
)

var (
	ErrNotFound     = errors.New("share not found")
	ErrForbidden    = errors.New("forbidden")
	ErrInvalidShare = errors.New("invalid share configuration")
)

const (
	StatusPending  = "pending"
	StatusActive   = "active"
	StatusDeclined = "declined"
	StatusRevoked  = "revoked"
)

type CapabilityGrant struct {
	Enabled     bool `json:"enabled"`
	AllowAppUse bool `json:"allow_app_use"`
}

type ShareRecord struct {
	ID                     string                     `json:"id"`
	OwnerUserID            string                     `json:"owner_user_id"`
	OwnerUsername          string                     `json:"owner_username,omitempty"`
	ConnectorID            string                     `json:"connector_id"`
	ConnectorName          string                     `json:"connector_name,omitempty"`
	RecipientUserID        string                     `json:"recipient_user_id"`
	RecipientUsername      string                     `json:"recipient_username,omitempty"`
	ProjectID              string                     `json:"project_id,omitempty"`
	Status                 string                     `json:"status"`
	Capabilities           map[string]CapabilityGrant `json:"capabilities"`
	ModelAllowlist         []string                   `json:"model_allowlist"`
	AllowAllModels         bool                       `json:"allow_all_models"`
	AllowAllModelsConfirm  bool                       `json:"allow_all_models_confirmed"`
	ToolAllowlist          []string                   `json:"tool_allowlist"`
	Timezone               string                     `json:"timezone"`
	AccessStartAt          *time.Time                 `json:"access_start_at,omitempty"`
	AccessEndAt            *time.Time                 `json:"access_end_at,omitempty"`
	MaxLifespanDays        int                        `json:"max_lifespan_days,omitempty"`
	DailyWindowStart       string                     `json:"daily_window_start,omitempty"` // "HH:MM"
	DailyWindowEnd         string                     `json:"daily_window_end,omitempty"`   // "HH:MM"
	DailyRuntimeMinutes    int                        `json:"daily_runtime_minutes,omitempty"`
	MaxConcurrency         int                        `json:"max_concurrency"`
	RecipientPriority      int                        `json:"recipient_priority"`
	OwnerPriority          int                        `json:"owner_priority"`
	CreatedAt              time.Time                  `json:"created_at"`
	UpdatedAt              time.Time                  `json:"updated_at"`
	AcceptedAt             *time.Time                 `json:"accepted_at,omitempty"`
	RevokedAt              *time.Time                 `json:"revoked_at,omitempty"`
	ActiveRequests         int                        `json:"active_requests"`
	DailyUsedSeconds       int64                      `json:"daily_used_seconds"`
}

type DailyUsage struct {
	ShareID        string `json:"share_id"`
	UsageDate      string `json:"usage_date"` // YYYY-MM-DD in share's IANA timezone
	ActiveSeconds  int64  `json:"active_seconds"`
	ActiveRequests int    `json:"active_requests"`
}

type Store struct {
	DB *sql.DB
}

func (s Store) EnsureSchema(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS lma_connector_shares (
			id VARCHAR(64) PRIMARY KEY,
			owner_user_id VARCHAR(64) NOT NULL,
			connector_id VARCHAR(64) NOT NULL,
			recipient_user_id VARCHAR(64) NOT NULL,
			project_id VARCHAR(64) NOT NULL DEFAULT '',
			status VARCHAR(24) NOT NULL,
			capabilities_json TEXT NOT NULL,
			model_allowlist_json TEXT NOT NULL,
			allow_all_models TINYINT(1) NOT NULL DEFAULT 0,
			allow_all_models_confirmed TINYINT(1) NOT NULL DEFAULT 0,
			tool_allowlist_json TEXT NOT NULL,
			timezone VARCHAR(64) NOT NULL DEFAULT 'UTC',
			access_start_at DATETIME(6) NULL,
			access_end_at DATETIME(6) NULL,
			max_lifespan_days INT NOT NULL DEFAULT 0,
			daily_window_start VARCHAR(8) NOT NULL DEFAULT '',
			daily_window_end VARCHAR(8) NOT NULL DEFAULT '',
			daily_runtime_minutes INT NOT NULL DEFAULT 0,
			max_concurrency INT NOT NULL DEFAULT 1,
			recipient_priority INT NOT NULL DEFAULT 50,
			owner_priority INT NOT NULL DEFAULT 80,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			accepted_at DATETIME(6) NULL,
			revoked_at DATETIME(6) NULL,
			INDEX idx_shares_owner (owner_user_id),
			INDEX idx_shares_recipient (recipient_user_id),
			INDEX idx_shares_connector (connector_id, recipient_user_id, status)
		)`,
		`CREATE TABLE IF NOT EXISTS lma_share_daily_usage (
			share_id VARCHAR(64) NOT NULL,
			usage_date VARCHAR(16) NOT NULL,
			active_seconds BIGINT NOT NULL DEFAULT 0,
			active_requests INT NOT NULL DEFAULT 0,
			PRIMARY KEY (share_id, usage_date)
		)`,
		`CREATE TABLE IF NOT EXISTS lma_workspace_device_shares (
			workspace_id VARCHAR(64) NOT NULL,
			connector_id VARCHAR(64) NOT NULL,
			owner_user_id VARCHAR(64) NOT NULL,
			allow_models TINYINT(1) NOT NULL DEFAULT 1,
			allowed_models_json TEXT NULL,
			allow_mcp TINYINT(1) NOT NULL DEFAULT 1,
			allowed_mcp_servers_json TEXT NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (workspace_id, connector_id),
			INDEX idx_ws_dev_shares_owner (owner_user_id),
			INDEX idx_ws_dev_shares_conn (connector_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	}
	for _, stmt := range stmts {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("ensure share schema: %w", err)
		}
	}
	return nil
}

func normalizeAndValidateShare(rec *ShareRecord) error {
	if strings.TrimSpace(rec.OwnerUserID) == "" || strings.TrimSpace(rec.ConnectorID) == "" || strings.TrimSpace(rec.RecipientUserID) == "" {
		return fmt.Errorf("%w: owner_user_id, connector_id, and recipient_user_id are required", ErrInvalidShare)
	}
	if rec.OwnerUserID == rec.RecipientUserID {
		return fmt.Errorf("%w: cannot share a connector with yourself", ErrInvalidShare)
	}
	if len(rec.Capabilities) == 0 {
		// Default to inference only, no app delegation.
		rec.Capabilities = map[string]CapabilityGrant{
			string(authz.ModelUse): {Enabled: true, AllowAppUse: false},
		}
	}
	for act := range rec.Capabilities {
		switch authz.Action(act) {
		case authz.ConnectorRead, authz.ModelUse, authz.ModelManage, authz.MCPRead, authz.MCPCall, authz.FilesRead, authz.FilesWrite, authz.FilesDelete, authz.FilesExecute:
		default:
			return fmt.Errorf("%w: action %q cannot be delegated via connector sharing", ErrInvalidShare, act)
		}
	}
	if rec.AllowAllModels && !rec.AllowAllModelsConfirm {
		return fmt.Errorf("%w: allow_all_models requires explicit allow_all_models_confirmed=true", ErrInvalidShare)
	}
	if strings.TrimSpace(rec.Timezone) == "" {
		rec.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(rec.Timezone); err != nil {
		return fmt.Errorf("%w: invalid IANA timezone %q", ErrInvalidShare, rec.Timezone)
	}
	if (rec.DailyWindowStart != "" && rec.DailyWindowEnd == "") || (rec.DailyWindowStart == "" && rec.DailyWindowEnd != "") {
		return fmt.Errorf("%w: both daily_window_start and daily_window_end must be set together", ErrInvalidShare)
	}
	if rec.DailyWindowStart != "" {
		if _, err := parseClockMinutes(rec.DailyWindowStart); err != nil {
			return fmt.Errorf("%w: invalid daily_window_start", ErrInvalidShare)
		}
		if _, err := parseClockMinutes(rec.DailyWindowEnd); err != nil {
			return fmt.Errorf("%w: invalid daily_window_end", ErrInvalidShare)
		}
	}
	if rec.MaxConcurrency <= 0 {
		rec.MaxConcurrency = 1
	}
	if rec.RecipientPriority <= 0 {
		rec.RecipientPriority = 50
	}
	if rec.RecipientPriority > 100 {
		rec.RecipientPriority = 100
	}
	if rec.OwnerPriority <= 0 {
		rec.OwnerPriority = 80
	}
	if rec.OwnerPriority > 100 {
		rec.OwnerPriority = 100
	}
	if rec.ModelAllowlist == nil {
		rec.ModelAllowlist = []string{}
	}
	if rec.ToolAllowlist == nil {
		rec.ToolAllowlist = []string{}
	}
	return nil
}

func (s Store) Create(ctx context.Context, rec ShareRecord) (ShareRecord, error) {
	if err := normalizeAndValidateShare(&rec); err != nil {
		return ShareRecord{}, err
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	rec.Status = StatusPending
	now := time.Now().UTC()
	rec.CreatedAt = now
	rec.UpdatedAt = now

	capsJSON, _ := json.Marshal(rec.Capabilities)
	modelsJSON, _ := json.Marshal(rec.ModelAllowlist)
	toolsJSON, _ := json.Marshal(rec.ToolAllowlist)

	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_connector_shares
		 (id, owner_user_id, connector_id, recipient_user_id, project_id, status,
		  capabilities_json, model_allowlist_json, allow_all_models, allow_all_models_confirmed,
		  tool_allowlist_json, timezone, access_start_at, access_end_at, max_lifespan_days,
		  daily_window_start, daily_window_end, daily_runtime_minutes, max_concurrency,
		  recipient_priority, owner_priority, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.OwnerUserID, rec.ConnectorID, rec.RecipientUserID, rec.ProjectID, rec.Status,
		string(capsJSON), string(modelsJSON), rec.AllowAllModels, rec.AllowAllModelsConfirm,
		string(toolsJSON), rec.Timezone, rec.AccessStartAt, rec.AccessEndAt, rec.MaxLifespanDays,
		rec.DailyWindowStart, rec.DailyWindowEnd, rec.DailyRuntimeMinutes, rec.MaxConcurrency,
		rec.RecipientPriority, rec.OwnerPriority, rec.CreatedAt, rec.UpdatedAt,
	)
	if err != nil {
		return ShareRecord{}, err
	}
	return rec, nil
}

func scanShare(row interface{ Scan(...any) error }) (ShareRecord, error) {
	var rec ShareRecord
	var capsStr, modelsStr, toolsStr string
	var startAt, endAt, accAt, revAt sql.NullTime
	err := row.Scan(
		&rec.ID, &rec.OwnerUserID, &rec.ConnectorID, &rec.RecipientUserID, &rec.ProjectID, &rec.Status,
		&capsStr, &modelsStr, &rec.AllowAllModels, &rec.AllowAllModelsConfirm,
		&toolsStr, &rec.Timezone, &startAt, &endAt, &rec.MaxLifespanDays,
		&rec.DailyWindowStart, &rec.DailyWindowEnd, &rec.DailyRuntimeMinutes, &rec.MaxConcurrency,
		&rec.RecipientPriority, &rec.OwnerPriority, &rec.CreatedAt, &rec.UpdatedAt, &accAt, &revAt,
	)
	if err != nil {
		return ShareRecord{}, err
	}
	_ = json.Unmarshal([]byte(capsStr), &rec.Capabilities)
	_ = json.Unmarshal([]byte(modelsStr), &rec.ModelAllowlist)
	_ = json.Unmarshal([]byte(toolsStr), &rec.ToolAllowlist)
	if startAt.Valid {
		t := startAt.Time.UTC()
		rec.AccessStartAt = &t
	}
	if endAt.Valid {
		t := endAt.Time.UTC()
		rec.AccessEndAt = &t
	}
	if accAt.Valid {
		t := accAt.Time.UTC()
		rec.AcceptedAt = &t
	}
	if revAt.Valid {
		t := revAt.Time.UTC()
		rec.RevokedAt = &t
	}
	return rec, nil
}

const selectShareCols = `id, owner_user_id, connector_id, recipient_user_id, project_id, status,
	capabilities_json, model_allowlist_json, allow_all_models, allow_all_models_confirmed,
	tool_allowlist_json, timezone, access_start_at, access_end_at, max_lifespan_days,
	daily_window_start, daily_window_end, daily_runtime_minutes, max_concurrency,
	recipient_priority, owner_priority, created_at, updated_at, accepted_at, revoked_at`

func (s Store) Get(ctx context.Context, shareID string) (ShareRecord, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT `+selectShareCols+` FROM lma_connector_shares WHERE id=?`, shareID)
	rec, err := scanShare(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ShareRecord{}, ErrNotFound
	}
	return rec, err
}

func (s Store) ListByOwner(ctx context.Context, ownerID string) ([]ShareRecord, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+selectShareCols+` FROM lma_connector_shares WHERE owner_user_id=? ORDER BY created_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShareRecord
	for rows.Next() {
		rec, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s Store) ListByRecipient(ctx context.Context, recipientID string) ([]ShareRecord, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+selectShareCols+` FROM lma_connector_shares WHERE recipient_user_id=? ORDER BY created_at DESC`, recipientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShareRecord
	for rows.Next() {
		rec, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s Store) ListActiveForRecipientAndConnector(ctx context.Context, recipientID, connectorID string) ([]ShareRecord, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT `+selectShareCols+` FROM lma_connector_shares
		 WHERE recipient_user_id=? AND connector_id=? AND status='active' AND revoked_at IS NULL`,
		recipientID, connectorID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShareRecord
	for rows.Next() {
		rec, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s Store) Respond(ctx context.Context, shareID, recipientID string, accept bool) (ShareRecord, error) {
	rec, err := s.Get(ctx, shareID)
	if err != nil {
		return ShareRecord{}, err
	}
	if rec.RecipientUserID != recipientID {
		return ShareRecord{}, ErrForbidden
	}
	if rec.Status != StatusPending {
		return ShareRecord{}, fmt.Errorf("%w: invitation is no longer pending", ErrInvalidShare)
	}
	now := time.Now().UTC()
	nextStatus := StatusDeclined
	var accAt *time.Time
	if accept {
		nextStatus = StatusActive
		accAt = &now
	}
	_, err = s.DB.ExecContext(ctx,
		`UPDATE lma_connector_shares SET status=?, accepted_at=?, updated_at=? WHERE id=?`,
		nextStatus, accAt, now, shareID,
	)
	if err != nil {
		return ShareRecord{}, err
	}
	rec.Status = nextStatus
	rec.AcceptedAt = accAt
	rec.UpdatedAt = now
	return rec, nil
}

func (s Store) Update(ctx context.Context, rec ShareRecord) (ShareRecord, error) {
	if err := normalizeAndValidateShare(&rec); err != nil {
		return ShareRecord{}, err
	}
	now := time.Now().UTC()
	rec.UpdatedAt = now
	capsJSON, _ := json.Marshal(rec.Capabilities)
	modelsJSON, _ := json.Marshal(rec.ModelAllowlist)
	toolsJSON, _ := json.Marshal(rec.ToolAllowlist)
	_, err := s.DB.ExecContext(ctx,
		`UPDATE lma_connector_shares SET
			capabilities_json=?, model_allowlist_json=?, allow_all_models=?, allow_all_models_confirmed=?,
			tool_allowlist_json=?, timezone=?, access_start_at=?, access_end_at=?, max_lifespan_days=?,
			daily_window_start=?, daily_window_end=?, daily_runtime_minutes=?, max_concurrency=?,
			recipient_priority=?, owner_priority=?, updated_at=?
		 WHERE id=? AND owner_user_id=?`,
		string(capsJSON), string(modelsJSON), rec.AllowAllModels, rec.AllowAllModelsConfirm,
		string(toolsJSON), rec.Timezone, rec.AccessStartAt, rec.AccessEndAt, rec.MaxLifespanDays,
		rec.DailyWindowStart, rec.DailyWindowEnd, rec.DailyRuntimeMinutes, rec.MaxConcurrency,
		rec.RecipientPriority, rec.OwnerPriority, now, rec.ID, rec.OwnerUserID,
	)
	if err != nil {
		return ShareRecord{}, err
	}
	return s.Get(ctx, rec.ID)
}

func (s Store) Revoke(ctx context.Context, shareID, actorUserID string) (ShareRecord, error) {
	rec, err := s.Get(ctx, shareID)
	if err != nil {
		return ShareRecord{}, err
	}
	if rec.OwnerUserID != actorUserID && rec.RecipientUserID != actorUserID {
		return ShareRecord{}, ErrForbidden
	}
	now := time.Now().UTC()
	_, err = s.DB.ExecContext(ctx,
		`UPDATE lma_connector_shares SET status='revoked', revoked_at=?, updated_at=? WHERE id=?`,
		now, now, shareID,
	)
	if err != nil {
		return ShareRecord{}, err
	}
	rec.Status = StatusRevoked
	rec.RevokedAt = &now
	rec.UpdatedAt = now
	return rec, nil
}

func (s Store) GetDailyUsage(ctx context.Context, shareID, usageDate string) (DailyUsage, error) {
	u := DailyUsage{ShareID: shareID, UsageDate: usageDate}
	err := s.DB.QueryRowContext(ctx,
		`SELECT active_seconds, active_requests FROM lma_share_daily_usage WHERE share_id=? AND usage_date=?`,
		shareID, usageDate,
	).Scan(&u.ActiveSeconds, &u.ActiveRequests)
	if errors.Is(err, sql.ErrNoRows) {
		return u, nil
	}
	return u, err
}

func (s Store) AdjustActiveRequests(ctx context.Context, shareID, usageDate string, delta int) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_share_daily_usage (share_id, usage_date, active_seconds, active_requests)
		 VALUES (?, ?, 0, GREATEST(0, ?))
		 ON DUPLICATE KEY UPDATE active_requests = GREATEST(0, active_requests + ?)`,
		shareID, usageDate, delta, delta,
	)
	return err
}

func (s Store) AddActiveRuntimeSeconds(ctx context.Context, shareID, usageDate string, seconds int64) error {
	if seconds <= 0 {
		return nil
	}
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_share_daily_usage (share_id, usage_date, active_seconds, active_requests)
		 VALUES (?, ?, ?, 0)
		 ON DUPLICATE KEY UPDATE active_seconds = active_seconds + ?`,
		shareID, usageDate, seconds, seconds,
	)
	return err
}

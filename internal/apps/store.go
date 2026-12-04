package apps

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/google/uuid"
)

const (
	AccessTokenPrefix  = "lma_app_"
	RefreshTokenPrefix = "lma_rfr_"
	AuthCodePrefix     = "lma_cod_"
	ClientSecretPrefix = "lma_sec_"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrForbidden    = errors.New("forbidden")
	ErrUnauthorized = errors.New("unauthorized")
	ErrInvalidReq   = errors.New("invalid request")
)

type AppRecord struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Publisher        string    `json:"publisher"`
	OwnerUserID      string    `json:"owner_user_id"`
	ClientType       string    `json:"client_type"` // public | confidential
	ClientSecretHash string    `json:"-"`
	RedirectURIs     []string  `json:"redirect_uris"`
	RequestedScopes  []string  `json:"requested_scopes"`
	CreatedAt        time.Time `json:"created_at"`
}

type AppGrant struct {
	ID                  string     `json:"id"`
	AppID               string     `json:"app_id"`
	AppName             string     `json:"app_name,omitempty"`
	AppPublisher        string     `json:"app_publisher,omitempty"`
	UserID              string     `json:"user_id"`
	ConnectorID         string     `json:"connector_id"`
	Scopes              []string   `json:"scopes"`
	ModelAllowlist      []string   `json:"model_allowlist"`
	ToolAllowlist       []string   `json:"tool_allowlist"`
	AllowInstructions   bool       `json:"allow_instructions"`
	Timezone            string     `json:"timezone"`
	DailyWindowStart    string     `json:"daily_window_start,omitempty"`
	DailyWindowEnd      string     `json:"daily_window_end,omitempty"`
	AccessEndAt         *time.Time `json:"access_end_at,omitempty"`
	MaxLifespanDays     int        `json:"max_lifespan_days,omitempty"`
	DailyRuntimeMinutes int        `json:"daily_runtime_minutes,omitempty"`
	MaxConcurrency      int        `json:"max_concurrency"`
	Priority            int        `json:"priority"`
	Status              string     `json:"status"` // active | revoked
	LastUsedAt          *time.Time `json:"last_used_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	RevokedAt           *time.Time `json:"revoked_at,omitempty"`
}

type AuthCodeRecord struct {
	CodeHash            string
	AppID               string
	UserID              string
	GrantID             string
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	ExpiresAt           time.Time
	UsedAt              *time.Time
}

type TokenRecord struct {
	ID               string
	GrantID          string
	AppID            string
	UserID           string
	AccessTokenHash  string
	RefreshTokenHash string
	ExpiresAt        time.Time
	RefreshExpiresAt time.Time
	RotatedAt        *time.Time
	RevokedAt        *time.Time
	CreatedAt        time.Time
}

type DailyUsage struct {
	GrantID        string
	UsageDate      string
	ActiveSeconds  int64
	ActiveRequests int
}

type Store struct {
	DB *sql.DB
}

func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func RandomToken(prefix string) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func ValidateRedirectURI(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%w: invalid redirect_uri %q", ErrInvalidReq, raw)
	}
	if u.Fragment != "" {
		return fmt.Errorf("%w: redirect_uri must not contain fragment", ErrInvalidReq)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		host := strings.ToLower(u.Hostname())
		if host == "127.0.0.1" || host == "localhost" || host == "::1" {
			return nil
		}
		return fmt.Errorf("%w: http redirect_uri is only permitted for loopback development clients", ErrInvalidReq)
	default:
		return fmt.Errorf("%w: redirect_uri must use https", ErrInvalidReq)
	}
}

func (s Store) EnsureSchema(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS lma_oauth_apps (
			id VARCHAR(64) PRIMARY KEY,
			name VARCHAR(128) NOT NULL,
			publisher VARCHAR(128) NOT NULL,
			owner_user_id VARCHAR(64) NOT NULL,
			client_type VARCHAR(24) NOT NULL,
			client_secret_hash VARCHAR(128) NOT NULL DEFAULT '',
			redirect_uris_json TEXT NOT NULL,
			requested_scopes_json TEXT NOT NULL,
			created_at DATETIME(6) NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS lma_oauth_grants (
			id VARCHAR(64) PRIMARY KEY,
			app_id VARCHAR(64) NOT NULL,
			user_id VARCHAR(64) NOT NULL,
			connector_id VARCHAR(64) NOT NULL,
			scopes_json TEXT NOT NULL,
			model_allowlist_json TEXT NOT NULL,
			tool_allowlist_json TEXT NOT NULL,
			allow_instructions TINYINT(1) NOT NULL DEFAULT 0,
			timezone VARCHAR(64) NOT NULL DEFAULT 'UTC',
			daily_window_start VARCHAR(8) NOT NULL DEFAULT '',
			daily_window_end VARCHAR(8) NOT NULL DEFAULT '',
			access_end_at DATETIME(6) NULL,
			max_lifespan_days INT NOT NULL DEFAULT 0,
			daily_runtime_minutes INT NOT NULL DEFAULT 0,
			max_concurrency INT NOT NULL DEFAULT 1,
			priority INT NOT NULL DEFAULT 50,
			status VARCHAR(24) NOT NULL DEFAULT 'active',
			last_used_at DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			revoked_at DATETIME(6) NULL,
			INDEX idx_grants_user (user_id, status),
			INDEX idx_grants_app_user (app_id, user_id, connector_id, status)
		)`,
		`CREATE TABLE IF NOT EXISTS lma_oauth_codes (
			code_hash VARCHAR(128) PRIMARY KEY,
			app_id VARCHAR(64) NOT NULL,
			user_id VARCHAR(64) NOT NULL,
			grant_id VARCHAR(64) NOT NULL,
			redirect_uri TEXT NOT NULL,
			code_challenge VARCHAR(256) NOT NULL,
			code_challenge_method VARCHAR(16) NOT NULL,
			expires_at DATETIME(6) NOT NULL,
			used_at DATETIME(6) NULL
		)`,
		`CREATE TABLE IF NOT EXISTS lma_oauth_tokens (
			id VARCHAR(64) PRIMARY KEY,
			grant_id VARCHAR(64) NOT NULL,
			app_id VARCHAR(64) NOT NULL,
			user_id VARCHAR(64) NOT NULL,
			access_token_hash VARCHAR(128) NOT NULL,
			refresh_token_hash VARCHAR(128) NOT NULL,
			expires_at DATETIME(6) NOT NULL,
			refresh_expires_at DATETIME(6) NOT NULL,
			rotated_at DATETIME(6) NULL,
			revoked_at DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			UNIQUE INDEX idx_oauth_access_hash (access_token_hash),
			UNIQUE INDEX idx_oauth_refresh_hash (refresh_token_hash),
			INDEX idx_oauth_grant (grant_id)
		)`,
		`CREATE TABLE IF NOT EXISTS lma_oauth_daily_usage (
			grant_id VARCHAR(64) NOT NULL,
			usage_date VARCHAR(16) NOT NULL,
			active_seconds BIGINT NOT NULL DEFAULT 0,
			active_requests INT NOT NULL DEFAULT 0,
			PRIMARY KEY (grant_id, usage_date)
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("ensure oauth apps schema: %w", err)
		}
	}
	return nil
}

func (s Store) CreateApp(ctx context.Context, app AppRecord) (AppRecord, string, error) {
	if strings.TrimSpace(app.Name) == "" || strings.TrimSpace(app.Publisher) == "" {
		return AppRecord{}, "", fmt.Errorf("%w: name and publisher are required", ErrInvalidReq)
	}
	if len(app.RedirectURIs) == 0 {
		return AppRecord{}, "", fmt.Errorf("%w: at least one redirect_uri is required", ErrInvalidReq)
	}
	for _, u := range app.RedirectURIs {
		if err := ValidateRedirectURI(u); err != nil {
			return AppRecord{}, "", err
		}
	}
	ct := strings.ToLower(strings.TrimSpace(app.ClientType))
	if ct == "" {
		ct = "public"
	}
	if ct != "public" && ct != "confidential" {
		return AppRecord{}, "", fmt.Errorf("%w: client_type must be public or confidential", ErrInvalidReq)
	}
	app.ClientType = ct
	if len(app.RequestedScopes) == 0 {
		app.RequestedScopes = []string{string(authz.ConnectorRead), string(authz.ModelUse)}
	}
	if app.ID == "" {
		app.ID = uuid.NewString()
	}
	app.CreatedAt = time.Now().UTC()

	var plainSecret string
	if ct == "confidential" {
		var err error
		plainSecret, err = RandomToken(ClientSecretPrefix)
		if err != nil {
			return AppRecord{}, "", err
		}
		app.ClientSecretHash = HashToken(plainSecret)
	}

	redirJSON, _ := json.Marshal(app.RedirectURIs)
	scopesJSON, _ := json.Marshal(app.RequestedScopes)
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_oauth_apps (id, name, publisher, owner_user_id, client_type, client_secret_hash, redirect_uris_json, requested_scopes_json, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		app.ID, app.Name, app.Publisher, app.OwnerUserID, app.ClientType, app.ClientSecretHash, string(redirJSON), string(scopesJSON), app.CreatedAt,
	)
	if err != nil {
		return AppRecord{}, "", err
	}
	return app, plainSecret, nil
}

func (s Store) GetApp(ctx context.Context, appID string) (AppRecord, error) {
	var app AppRecord
	var redirStr, scopeStr string
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, name, publisher, owner_user_id, client_type, client_secret_hash, redirect_uris_json, requested_scopes_json, created_at
		 FROM lma_oauth_apps WHERE id=?`, appID,
	).Scan(&app.ID, &app.Name, &app.Publisher, &app.OwnerUserID, &app.ClientType, &app.ClientSecretHash, &redirStr, &scopeStr, &app.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AppRecord{}, ErrNotFound
	}
	if err != nil {
		return AppRecord{}, err
	}
	_ = json.Unmarshal([]byte(redirStr), &app.RedirectURIs)
	_ = json.Unmarshal([]byte(scopeStr), &app.RequestedScopes)
	return app, nil
}

func (s Store) ListApps(ctx context.Context) ([]AppRecord, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, name, publisher, owner_user_id, client_type, client_secret_hash, redirect_uris_json, requested_scopes_json, created_at
		 FROM lma_oauth_apps ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppRecord
	for rows.Next() {
		var app AppRecord
		var redirStr, scopeStr string
		if err := rows.Scan(&app.ID, &app.Name, &app.Publisher, &app.OwnerUserID, &app.ClientType, &app.ClientSecretHash, &redirStr, &scopeStr, &app.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(redirStr), &app.RedirectURIs)
		_ = json.Unmarshal([]byte(scopeStr), &app.RequestedScopes)
		out = append(out, app)
	}
	return out, rows.Err()
}

func (s Store) CreateGrant(ctx context.Context, g AppGrant) (AppGrant, error) {
	if g.ID == "" {
		g.ID = uuid.NewString()
	}
	if strings.TrimSpace(g.Timezone) == "" {
		g.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(g.Timezone); err != nil {
		return AppGrant{}, fmt.Errorf("%w: invalid timezone", ErrInvalidReq)
	}
	if g.MaxConcurrency <= 0 {
		g.MaxConcurrency = 1
	}
	if g.Priority <= 0 {
		g.Priority = 50
	}
	if g.Priority > 100 {
		g.Priority = 100
	}
	if g.Scopes == nil {
		g.Scopes = []string{string(authz.ConnectorRead), string(authz.ModelUse)}
	}
	if g.ModelAllowlist == nil {
		g.ModelAllowlist = []string{}
	}
	if g.ToolAllowlist == nil {
		g.ToolAllowlist = []string{}
	}
	g.Status = "active"
	g.CreatedAt = time.Now().UTC()

	scopesJSON, _ := json.Marshal(g.Scopes)
	modelsJSON, _ := json.Marshal(g.ModelAllowlist)
	toolsJSON, _ := json.Marshal(g.ToolAllowlist)
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_oauth_grants
		 (id, app_id, user_id, connector_id, scopes_json, model_allowlist_json, tool_allowlist_json,
		  allow_instructions, timezone, daily_window_start, daily_window_end, access_end_at,
		  max_lifespan_days, daily_runtime_minutes, max_concurrency, priority, status, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.ID, g.AppID, g.UserID, g.ConnectorID, string(scopesJSON), string(modelsJSON), string(toolsJSON),
		g.AllowInstructions, g.Timezone, g.DailyWindowStart, g.DailyWindowEnd, g.AccessEndAt,
		g.MaxLifespanDays, g.DailyRuntimeMinutes, g.MaxConcurrency, g.Priority, g.Status, g.CreatedAt,
	)
	if err != nil {
		return AppGrant{}, err
	}
	return g, nil
}

const grantCols = `g.id, g.app_id, a.name, a.publisher, g.user_id, g.connector_id,
	g.scopes_json, g.model_allowlist_json, g.tool_allowlist_json, g.allow_instructions,
	g.timezone, g.daily_window_start, g.daily_window_end, g.access_end_at, g.max_lifespan_days,
	g.daily_runtime_minutes, g.max_concurrency, g.priority, g.status, g.last_used_at, g.created_at, g.revoked_at`

func scanGrant(row interface{ Scan(...any) error }) (AppGrant, error) {
	var g AppGrant
	var scopesStr, modelsStr, toolsStr string
	var endAt, lastUsed, revAt sql.NullTime
	err := row.Scan(
		&g.ID, &g.AppID, &g.AppName, &g.AppPublisher, &g.UserID, &g.ConnectorID,
		&scopesStr, &modelsStr, &toolsStr, &g.AllowInstructions,
		&g.Timezone, &g.DailyWindowStart, &g.DailyWindowEnd, &endAt, &g.MaxLifespanDays,
		&g.DailyRuntimeMinutes, &g.MaxConcurrency, &g.Priority, &g.Status, &lastUsed, &g.CreatedAt, &revAt,
	)
	if err != nil {
		return AppGrant{}, err
	}
	_ = json.Unmarshal([]byte(scopesStr), &g.Scopes)
	_ = json.Unmarshal([]byte(modelsStr), &g.ModelAllowlist)
	_ = json.Unmarshal([]byte(toolsStr), &g.ToolAllowlist)
	if endAt.Valid {
		t := endAt.Time.UTC()
		g.AccessEndAt = &t
	}
	if lastUsed.Valid {
		t := lastUsed.Time.UTC()
		g.LastUsedAt = &t
	}
	if revAt.Valid {
		t := revAt.Time.UTC()
		g.RevokedAt = &t
	}
	return g, nil
}

func (s Store) GetGrant(ctx context.Context, grantID string) (AppGrant, error) {
	row := s.DB.QueryRowContext(ctx,
		`SELECT `+grantCols+` FROM lma_oauth_grants g JOIN lma_oauth_apps a ON a.id = g.app_id WHERE g.id=?`,
		grantID,
	)
	g, err := scanGrant(row)
	if errors.Is(err, sql.ErrNoRows) {
		return AppGrant{}, ErrNotFound
	}
	return g, err
}

func (s Store) ListGrantsByUser(ctx context.Context, userID string) ([]AppGrant, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT `+grantCols+` FROM lma_oauth_grants g JOIN lma_oauth_apps a ON a.id = g.app_id WHERE g.user_id=? ORDER BY g.created_at DESC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppGrant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s Store) ListActiveGrantsForAppUser(ctx context.Context, userID, appID, connectorID string) ([]AppGrant, error) {
	query := `SELECT ` + grantCols + ` FROM lma_oauth_grants g JOIN lma_oauth_apps a ON a.id = g.app_id WHERE g.user_id=? AND g.app_id=? AND g.status='active' AND g.revoked_at IS NULL`
	args := []any{userID, appID}
	if connectorID != "" {
		query += ` AND g.connector_id=?`
		args = append(args, connectorID)
	}
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppGrant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s Store) UpdateGrant(ctx context.Context, g AppGrant) (AppGrant, error) {
	scopesJSON, _ := json.Marshal(g.Scopes)
	modelsJSON, _ := json.Marshal(g.ModelAllowlist)
	toolsJSON, _ := json.Marshal(g.ToolAllowlist)
	_, err := s.DB.ExecContext(ctx,
		`UPDATE lma_oauth_grants SET
			scopes_json=?, model_allowlist_json=?, tool_allowlist_json=?, allow_instructions=?,
			timezone=?, daily_window_start=?, daily_window_end=?, access_end_at=?,
			max_lifespan_days=?, daily_runtime_minutes=?, max_concurrency=?, priority=?
		 WHERE id=? AND user_id=?`,
		string(scopesJSON), string(modelsJSON), string(toolsJSON), g.AllowInstructions,
		g.Timezone, g.DailyWindowStart, g.DailyWindowEnd, g.AccessEndAt,
		g.MaxLifespanDays, g.DailyRuntimeMinutes, g.MaxConcurrency, g.Priority, g.ID, g.UserID,
	)
	if err != nil {
		return AppGrant{}, err
	}
	return s.GetGrant(ctx, g.ID)
}

func (s Store) RevokeGrant(ctx context.Context, grantID, userID string) error {
	now := time.Now().UTC()
	res, err := s.DB.ExecContext(ctx, `UPDATE lma_oauth_grants SET status='revoked', revoked_at=? WHERE id=? AND user_id=?`, now, grantID, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, _ = s.DB.ExecContext(ctx, `UPDATE lma_oauth_tokens SET revoked_at=? WHERE grant_id=? AND revoked_at IS NULL`, now, grantID)
	return nil
}

func (s Store) CreateAuthCode(ctx context.Context, rec AuthCodeRecord) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_oauth_codes (code_hash, app_id, user_id, grant_id, redirect_uri, code_challenge, code_challenge_method, expires_at)
		 VALUES (?,?,?,?,?,?,?,?)`,
		rec.CodeHash, rec.AppID, rec.UserID, rec.GrantID, rec.RedirectURI, rec.CodeChallenge, rec.CodeChallengeMethod, rec.ExpiresAt,
	)
	return err
}

// ConsumeAuthCode atomically marks a single-use authorization code as used.
func (s Store) ConsumeAuthCode(ctx context.Context, codeHash string) (AuthCodeRecord, error) {
	var rec AuthCodeRecord
	var usedAt sql.NullTime
	err := s.DB.QueryRowContext(ctx,
		`SELECT code_hash, app_id, user_id, grant_id, redirect_uri, code_challenge, code_challenge_method, expires_at, used_at
		 FROM lma_oauth_codes WHERE code_hash=?`, codeHash,
	).Scan(&rec.CodeHash, &rec.AppID, &rec.UserID, &rec.GrantID, &rec.RedirectURI, &rec.CodeChallenge, &rec.CodeChallengeMethod, &rec.ExpiresAt, &usedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AuthCodeRecord{}, ErrUnauthorized
	}
	if err != nil {
		return AuthCodeRecord{}, err
	}
	if usedAt.Valid {
		return AuthCodeRecord{}, fmt.Errorf("%w: authorization code already used", ErrUnauthorized)
	}
	now := time.Now().UTC()
	if !now.Before(rec.ExpiresAt) {
		return AuthCodeRecord{}, fmt.Errorf("%w: authorization code expired", ErrUnauthorized)
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE lma_oauth_codes SET used_at=? WHERE code_hash=? AND used_at IS NULL`, now, codeHash)
	if err != nil {
		return AuthCodeRecord{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return AuthCodeRecord{}, fmt.Errorf("%w: authorization code already used", ErrUnauthorized)
	}
	return rec, nil
}

func (s Store) IssueTokens(ctx context.Context, grantID, appID, userID string, accessTTL, refreshTTL time.Duration) (accessPlain, refreshPlain string, rec TokenRecord, err error) {
	accessPlain, err = RandomToken(AccessTokenPrefix)
	if err != nil {
		return "", "", TokenRecord{}, err
	}
	refreshPlain, err = RandomToken(RefreshTokenPrefix)
	if err != nil {
		return "", "", TokenRecord{}, err
	}
	now := time.Now().UTC()
	rec = TokenRecord{
		ID:               uuid.NewString(),
		GrantID:          grantID,
		AppID:            appID,
		UserID:           userID,
		AccessTokenHash:  HashToken(accessPlain),
		RefreshTokenHash: HashToken(refreshPlain),
		ExpiresAt:        now.Add(accessTTL),
		RefreshExpiresAt: now.Add(refreshTTL),
		CreatedAt:        now,
	}
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_oauth_tokens (id, grant_id, app_id, user_id, access_token_hash, refresh_token_hash, expires_at, refresh_expires_at, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.GrantID, rec.AppID, rec.UserID, rec.AccessTokenHash, rec.RefreshTokenHash, rec.ExpiresAt, rec.RefreshExpiresAt, rec.CreatedAt,
	)
	return accessPlain, refreshPlain, rec, err
}

func (s Store) LookupAccessToken(ctx context.Context, plain string) (TokenRecord, AppGrant, error) {
	if !strings.HasPrefix(plain, AccessTokenPrefix) {
		return TokenRecord{}, AppGrant{}, fmt.Errorf("%w: not an app bearer token", ErrUnauthorized)
	}
	var t TokenRecord
	var rotAt, revAt sql.NullTime
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, grant_id, app_id, user_id, access_token_hash, refresh_token_hash, expires_at, refresh_expires_at, rotated_at, revoked_at, created_at
		 FROM lma_oauth_tokens WHERE access_token_hash=?`, HashToken(plain),
	).Scan(&t.ID, &t.GrantID, &t.AppID, &t.UserID, &t.AccessTokenHash, &t.RefreshTokenHash, &t.ExpiresAt, &t.RefreshExpiresAt, &rotAt, &revAt, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TokenRecord{}, AppGrant{}, ErrUnauthorized
	}
	if err != nil {
		return TokenRecord{}, AppGrant{}, err
	}
	if revAt.Valid || rotAt.Valid || !time.Now().UTC().Before(t.ExpiresAt) {
		return TokenRecord{}, AppGrant{}, ErrUnauthorized
	}
	grant, err := s.GetGrant(ctx, t.GrantID)
	if err != nil || grant.Status != "active" || grant.RevokedAt != nil {
		return TokenRecord{}, AppGrant{}, ErrUnauthorized
	}
	_, _ = s.DB.ExecContext(ctx, `UPDATE lma_oauth_grants SET last_used_at=? WHERE id=?`, time.Now().UTC(), grant.ID)
	return t, grant, nil
}

// RotateRefreshToken atomically invalidates the old token pair and issues a new one.
// Reusing an already-rotated refresh token fails and revokes the grant's tokens.
func (s Store) RotateRefreshToken(ctx context.Context, refreshPlain, appID string, accessTTL, refreshTTL time.Duration) (string, string, TokenRecord, error) {
	if !strings.HasPrefix(refreshPlain, RefreshTokenPrefix) {
		return "", "", TokenRecord{}, ErrUnauthorized
	}
	var t TokenRecord
	var rotAt, revAt sql.NullTime
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, grant_id, app_id, user_id, access_token_hash, refresh_token_hash, expires_at, refresh_expires_at, rotated_at, revoked_at, created_at
		 FROM lma_oauth_tokens WHERE refresh_token_hash=?`, HashToken(refreshPlain),
	).Scan(&t.ID, &t.GrantID, &t.AppID, &t.UserID, &t.AccessTokenHash, &t.RefreshTokenHash, &t.ExpiresAt, &t.RefreshExpiresAt, &rotAt, &revAt, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", TokenRecord{}, ErrUnauthorized
	}
	if err != nil {
		return "", "", TokenRecord{}, err
	}
	if t.AppID != appID {
		return "", "", TokenRecord{}, ErrUnauthorized
	}
	now := time.Now().UTC()
	if rotAt.Valid || revAt.Valid || !now.Before(t.RefreshExpiresAt) {
		// Refresh token replay detection: revoke all tokens for this grant!
		_, _ = s.DB.ExecContext(ctx, `UPDATE lma_oauth_tokens SET revoked_at=? WHERE grant_id=? AND revoked_at IS NULL`, now, t.GrantID)
		return "", "", TokenRecord{}, fmt.Errorf("%w: refresh token expired or already rotated", ErrUnauthorized)
	}
	grant, err := s.GetGrant(ctx, t.GrantID)
	if err != nil || grant.Status != "active" || grant.RevokedAt != nil {
		return "", "", TokenRecord{}, ErrUnauthorized
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE lma_oauth_tokens SET rotated_at=? WHERE id=? AND rotated_at IS NULL`, now, t.ID)
	if err != nil {
		return "", "", TokenRecord{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return "", "", TokenRecord{}, ErrUnauthorized
	}
	return s.IssueTokens(ctx, t.GrantID, t.AppID, t.UserID, accessTTL, refreshTTL)
}

func (s Store) GetDailyUsage(ctx context.Context, grantID, usageDate string) (DailyUsage, error) {
	u := DailyUsage{GrantID: grantID, UsageDate: usageDate}
	err := s.DB.QueryRowContext(ctx,
		`SELECT active_seconds, active_requests FROM lma_oauth_daily_usage WHERE grant_id=? AND usage_date=?`,
		grantID, usageDate,
	).Scan(&u.ActiveSeconds, &u.ActiveRequests)
	if errors.Is(err, sql.ErrNoRows) {
		return u, nil
	}
	return u, err
}

func (s Store) AdjustActiveRequests(ctx context.Context, grantID, usageDate string, delta int) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_oauth_daily_usage (grant_id, usage_date, active_seconds, active_requests)
		 VALUES (?, ?, 0, GREATEST(0, ?))
		 ON DUPLICATE KEY UPDATE active_requests = GREATEST(0, active_requests + ?)`,
		grantID, usageDate, delta, delta,
	)
	return err
}

func (s Store) AddActiveRuntimeSeconds(ctx context.Context, grantID, usageDate string, seconds int64) error {
	if seconds <= 0 {
		return nil
	}
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_oauth_daily_usage (grant_id, usage_date, active_seconds, active_requests)
		 VALUES (?, ?, ?, 0)
		 ON DUPLICATE KEY UPDATE active_seconds = active_seconds + ?`,
		grantID, usageDate, seconds, seconds,
	)
	return err
}

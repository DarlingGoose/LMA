package deviceauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/credentials/user"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/google/uuid"
)

const authorizationLifetime = 5 * time.Minute
const tokenLifetime = 90 * 24 * time.Hour

type AuditEvent struct {
	ActorKind  string
	ActorID    string
	ScopeKind  string
	ScopeID    string
	Operation  string
	TargetID   string
	Decision   string
	StatusCode int
}

type Service struct {
	DB            *sql.DB
	Users         user.Store
	SessionSecret []byte
	SessionKeys   *session.RotatingKeyRing
	Origin        string
	Policy        authz.Policy
	OnAudit       func(ctx context.Context, ev AuditEvent)
	OnRevoke      func(ctx context.Context, connectorID string)
}

func Migrate(ctx context.Context, db *sql.DB) error {
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS lma_cli_authorizations (
		 id CHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, client_id VARCHAR(64) NOT NULL,
		 redirect_uri VARCHAR(512) NOT NULL, state VARCHAR(128) NOT NULL,
		 code_challenge CHAR(43) NOT NULL, csrf_hash BINARY(32) NOT NULL,
		 code_hash BINARY(32) UNIQUE, status VARCHAR(16) NOT NULL,
		 expires_at DATETIME(6) NOT NULL, created_at DATETIME(6) NOT NULL,
		 INDEX (user_id, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_devices (
		 id CHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL,
		 token_hash BINARY(32) NOT NULL UNIQUE, created_at DATETIME(6) NOT NULL,
		 expires_at DATETIME(6) NOT NULL, revoked_at DATETIME(6) NULL,
		 INDEX (user_id, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_device_authorizations (
		 device_code_hash BINARY(32) PRIMARY KEY,
		 user_code VARCHAR(16) NOT NULL UNIQUE,
		 device_name VARCHAR(128) NOT NULL DEFAULT '',
		 capabilities_json TEXT NOT NULL,
		 status VARCHAR(24) NOT NULL,
		 approving_user_id VARCHAR(36) NULL,
		 connector_id CHAR(36) NULL,
		 interval_seconds INT NOT NULL DEFAULT 2,
		 last_poll_at DATETIME(6) NULL,
		 expires_at DATETIME(6) NOT NULL,
		 created_at DATETIME(6) NOT NULL,
		 INDEX (user_code, status)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate device auth: %w", err)
		}
	}
	return nil
}

func randomString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func validChallenge(s string) bool {
	if len(s) != 43 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil
}

func validateRedirect(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/callback" {
		return errors.New("redirect_uri must be a loopback HTTP /callback URL")
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return errors.New("redirect_uri must use loopback")
	}
	_, port, err := net.SplitHostPort(u.Host)
	if err != nil || port == "" {
		return errors.New("redirect_uri needs an explicit port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("redirect_uri needs a valid port")
	}
	return nil
}

func validateRequest(q url.Values) error {
	if q.Get("client_id") != "lma-cli" || !validChallenge(q.Get("code_challenge")) || len(q.Get("state")) < 16 || len(q.Get("state")) > 128 {
		return errors.New("invalid client_id, code_challenge, or state")
	}
	return validateRedirect(q.Get("redirect_uri"))
}

func (s Service) audit(ctx context.Context, ev AuditEvent) {
	if s.OnAudit != nil {
		s.OnAudit(ctx, ev)
	}
}

func (s Service) sessionUser(r *http.Request) (*session.UserSessionData, error) {
	if s.SessionKeys != nil {
		return session.GetSessionFromCookieWithKeyRing(r, s.SessionKeys)
	}
	return session.GetSessionFromCookie(r, s.SessionSecret)
}

func (s Service) currentUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	// A CLI device token or bearer token must never stand in for a browser session.
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return "", false
	}
	u, err := s.sessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "browser sign-in required", http.StatusUnauthorized)
		return "", false
	}
	if _, err := s.Users.GetUserByID(r.Context(), u.UserID); err != nil {
		http.Error(w, "browser sign-in required", http.StatusUnauthorized)
		return "", false
	}
	return u.UserID, true
}

var consentPage = template.Must(template.New("consent").Parse(`<!doctype html><html lang="en"><meta charset="utf-8"><title>Connect LMA CLI</title><h1>Connect this device?</h1><p>The LMA CLI is requesting access to your account. Approve only if you started this sign-in.</p><form method="post"><input type="hidden" name="request_id" value="{{.ID}}"><input type="hidden" name="csrf" value="{{.CSRF}}"><button name="decision" value="allow">Allow</button><button name="decision" value="deny">Deny</button></form></html>`))

func (s Service) Authorize(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if _, err := s.sessionUser(r); err != nil {
			next := "authorize?" + r.URL.RawQuery
			http.Redirect(w, r, "sign-in?next="+url.QueryEscape(next), http.StatusSeeOther)
			return
		}
	}
	userID, ok := s.currentUser(w, r)
	if !ok {
		return
	}
	if err := s.Policy.Check(r.Context(), authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}, authz.Resource{ScopeKind: authz.UserScope, ScopeID: userID}, authz.ConnectorRegister); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet {
		if err := validateRequest(r.URL.Query()); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		csrf, err := randomString()
		if err != nil {
			http.Error(w, "random source unavailable", http.StatusInternalServerError)
			return
		}
		id := uuid.NewString()
		csrfHash := sha256.Sum256([]byte(csrf))
		q := r.URL.Query()
		_, err = s.DB.ExecContext(r.Context(), `INSERT INTO lma_cli_authorizations
		(id,user_id,client_id,redirect_uri,state,code_challenge,csrf_hash,status,expires_at,created_at)
		VALUES (?,?,?,?,?,?,?,'pending',?,?)`, id, userID, q.Get("client_id"), q.Get("redirect_uri"), q.Get("state"), q.Get("code_challenge"), csrfHash[:], time.Now().UTC().Add(authorizationLifetime), time.Now().UTC())
		if err != nil {
			http.Error(w, "could not create authorization", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		_ = consentPage.Execute(w, struct{ ID, CSRF string }{id, csrf})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	id := r.PostForm.Get("request_id")
	if _, err := uuid.Parse(id); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	decision := r.PostForm.Get("decision")
	if decision != "allow" && decision != "deny" {
		http.Error(w, "invalid decision", http.StatusBadRequest)
		return
	}
	tx, err := s.DB.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	var owner, redirect, state, status string
	var csrfHash []byte
	var expiry time.Time
	err = tx.QueryRowContext(r.Context(), `SELECT user_id,redirect_uri,state,csrf_hash,status,expires_at FROM lma_cli_authorizations WHERE id=? FOR UPDATE`, id).Scan(&owner, &redirect, &state, &csrfHash, &status, &expiry)
	if err != nil || owner != userID || status != "pending" || !time.Now().Before(expiry) {
		http.Error(w, "authorization unavailable", http.StatusBadRequest)
		return
	}
	got := sha256.Sum256([]byte(r.PostForm.Get("csrf")))
	if subtle.ConstantTimeCompare(csrfHash, got[:]) != 1 {
		http.Error(w, "invalid consent token", http.StatusForbidden)
		return
	}
	code := ""
	if decision == "allow" {
		code, err = randomString()
		if err != nil {
			http.Error(w, "random source unavailable", http.StatusInternalServerError)
			return
		}
		hash := sha256.Sum256([]byte(code))
		_, err = tx.ExecContext(r.Context(), `UPDATE lma_cli_authorizations SET code_hash=?,status='approved' WHERE id=?`, hash[:], id)
	} else {
		_, err = tx.ExecContext(r.Context(), `UPDATE lma_cli_authorizations SET status='denied' WHERE id=?`, id)
	}
	if err != nil || tx.Commit() != nil {
		http.Error(w, "could not save consent", http.StatusInternalServerError)
		return
	}
	s.audit(r.Context(), AuditEvent{
		ActorKind: string(authz.BrowserPrincipal), ActorID: userID,
		ScopeKind: string(authz.UserScope), ScopeID: userID,
		Operation: "cli.authorize." + decision, TargetID: id,
		Decision: decision, StatusCode: http.StatusSeeOther,
	})
	u, _ := url.Parse(redirect)
	q := u.Query()
	q.Set("state", state)
	if decision == "allow" {
		q.Set("code", code)
	} else {
		q.Set("error", "access_denied")
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

type tokenRequest struct {
	Code     string `json:"code"`
	Verifier string `json:"code_verifier"`
	Redirect string `json:"redirect_uri"`
}

func (s Service) Token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var input tokenRequest
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Code) != 43 || len(input.Verifier) < 43 || len(input.Verifier) > 128 || validateRedirect(input.Redirect) != nil {
		http.Error(w, "invalid token request", http.StatusBadRequest)
		return
	}
	codeHash := sha256.Sum256([]byte(input.Code))
	tx, err := s.DB.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	var userID, redirect, challenge, status string
	var expires time.Time
	err = tx.QueryRowContext(r.Context(), `SELECT user_id,redirect_uri,code_challenge,status,expires_at FROM lma_cli_authorizations WHERE code_hash=? FOR UPDATE`, codeHash[:]).Scan(&userID, &redirect, &challenge, &status, &expires)
	verifierHash := sha256.Sum256([]byte(input.Verifier))
	computed := base64.RawURLEncoding.EncodeToString(verifierHash[:])
	if err != nil || redirect != input.Redirect || status != "approved" || !time.Now().Before(expires) || subtle.ConstantTimeCompare([]byte(challenge), []byte(computed)) != 1 {
		http.Error(w, "invalid authorization code", http.StatusBadRequest)
		return
	}
	token, err := randomString()
	if err != nil {
		http.Error(w, "random source unavailable", http.StatusInternalServerError)
		return
	}
	tokenHash := sha256.Sum256([]byte(token))
	id := uuid.NewString()
	expiresAt := time.Now().UTC().Add(tokenLifetime)
	_, err = tx.ExecContext(r.Context(), `INSERT INTO lma_devices (id,user_id,token_hash,created_at,expires_at) VALUES (?,?,?,?,?)`, id, userID, tokenHash[:], time.Now().UTC(), expiresAt)
	if err == nil {
		_, err = tx.ExecContext(r.Context(), `UPDATE lma_cli_authorizations SET status='exchanged' WHERE code_hash=?`, codeHash[:])
	}
	if err != nil || tx.Commit() != nil {
		http.Error(w, "could not issue device token", http.StatusInternalServerError)
		return
	}
	s.audit(r.Context(), AuditEvent{
		ActorKind: string(authz.ConnectorPrincipal), ActorID: id,
		ScopeKind: string(authz.UserScope), ScopeID: userID,
		Operation: string(authz.ConnectorRegister), TargetID: id,
		Decision: "allow", StatusCode: http.StatusOK,
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"access_token": token,
		"token_type":   "Bearer",
		"connector_id": id,
		"expires_at":   expiresAt.Format(time.RFC3339),
	})
}

// RotateToken replaces an active device's token hash and extends its expiry
// while keeping the same connector_id. Revoked or expired tokens are rejected.
func (s Service) RotateToken(w http.ResponseWriter, r *http.Request) {
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	deviceID, userID, err := s.AuthenticateToken(r.Context(), parts[1])
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err := s.Policy.Check(
		r.Context(),
		authz.Principal{Kind: authz.ConnectorPrincipal, UserID: userID, ConnectorID: deviceID},
		authz.Resource{ScopeKind: authz.UserScope, ScopeID: userID, ConnectorID: deviceID},
		authz.ConnectorConnect,
	); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	nextToken, err := randomString()
	if err != nil {
		http.Error(w, "random source unavailable", http.StatusInternalServerError)
		return
	}
	nextHash := sha256.Sum256([]byte(nextToken))
	oldHash := sha256.Sum256([]byte(parts[1]))
	nextExpiry := time.Now().UTC().Add(tokenLifetime)
	res, err := s.DB.ExecContext(
		r.Context(),
		`UPDATE lma_devices SET token_hash=?, expires_at=? WHERE id=? AND token_hash=? AND revoked_at IS NULL AND expires_at > UTC_TIMESTAMP(6)`,
		nextHash[:], nextExpiry, deviceID, oldHash[:],
	)
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.audit(r.Context(), AuditEvent{
		ActorKind: string(authz.ConnectorPrincipal), ActorID: deviceID,
		ScopeKind: string(authz.UserScope), ScopeID: userID,
		Operation: "connector.rotate", TargetID: deviceID,
		Decision: "allow", StatusCode: http.StatusOK,
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"access_token": nextToken,
		"token_type":   "Bearer",
		"connector_id": deviceID,
		"expires_at":   nextExpiry.Format(time.RFC3339),
	})
}

// AuthenticateToken looks up only token hashes, and denies expired or revoked devices.
func (s Service) AuthenticateToken(ctx context.Context, raw string) (string, string, error) {
	if len(raw) != 43 || strings.ContainsAny(raw, " \t\r\n") {
		return "", "", errors.New("invalid token")
	}
	hash := sha256.Sum256([]byte(raw))
	var deviceID, userID string
	err := s.DB.QueryRowContext(ctx, `SELECT d.id,d.user_id FROM lma_devices d INNER JOIN users u ON u.id=d.user_id WHERE d.token_hash=? AND d.revoked_at IS NULL AND d.expires_at > UTC_TIMESTAMP(6)`, hash[:]).Scan(&deviceID, &userID)
	if err != nil {
		return "", "", errors.New("invalid token")
	}
	return deviceID, userID, nil
}

// RevokeSelf lets the CLI invalidate its own token before deleting local credentials.
func (s Service) RevokeSelf(w http.ResponseWriter, r *http.Request) {
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	deviceID, userID, err := s.AuthenticateToken(r.Context(), parts[1])
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	result, err := s.DB.ExecContext(r.Context(), `UPDATE lma_devices SET revoked_at=UTC_TIMESTAMP(6) WHERE id=? AND revoked_at IS NULL`, deviceID)
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if s.OnRevoke != nil {
		s.OnRevoke(r.Context(), deviceID)
	}
	s.audit(r.Context(), AuditEvent{
		ActorKind: string(authz.ConnectorPrincipal), ActorID: deviceID,
		ScopeKind: string(authz.UserScope), ScopeID: userID,
		Operation: string(authz.ConnectorRevoke), TargetID: deviceID,
		Decision: "allow", StatusCode: http.StatusNoContent,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s Service) Devices(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.currentUser(w, r)
	if !ok {
		return
	}
	principal := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	if r.Method == http.MethodGet {
		if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: userID}, authz.ConnectorRead); err != nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		rows, err := s.DB.QueryContext(r.Context(), `SELECT id,created_at,expires_at,revoked_at FROM lma_devices WHERE user_id=? ORDER BY created_at DESC`, userID)
		if err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		defer rows.Close()
		type device struct {
			ID        string     `json:"id"`
			CreatedAt time.Time  `json:"created_at"`
			ExpiresAt time.Time  `json:"expires_at"`
			RevokedAt *time.Time `json:"revoked_at,omitempty"`
		}
		items := []device{}
		for rows.Next() {
			var item device
			var revoked sql.NullTime
			if err := rows.Scan(&item.ID, &item.CreatedAt, &item.ExpiresAt, &revoked); err != nil {
				http.Error(w, "database unavailable", http.StatusServiceUnavailable)
				return
			}
			if revoked.Valid {
				item.RevokedAt = &revoked.Time
			}
			items = append(items, item)
		}
		if rows.Err() != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		return
	}
	if r.Method == http.MethodDelete {
		id := r.URL.Query().Get("id")
		if _, err := uuid.Parse(id); err != nil {
			http.Error(w, "invalid device id", http.StatusBadRequest)
			return
		}
		if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: userID, ConnectorID: id}, authz.ConnectorRevoke); err != nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		result, err := s.DB.ExecContext(r.Context(), `UPDATE lma_devices SET revoked_at=UTC_TIMESTAMP(6) WHERE id=? AND user_id=? AND revoked_at IS NULL`, id, userID)
		if err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		count, _ := result.RowsAffected()
		if count == 0 {
			http.NotFound(w, r)
			return
		}
		if s.OnRevoke != nil {
			s.OnRevoke(r.Context(), id)
		}
		s.audit(r.Context(), AuditEvent{
			ActorKind: string(authz.BrowserPrincipal), ActorID: userID,
			ScopeKind: string(authz.UserScope), ScopeID: userID,
			Operation: string(authz.ConnectorRevoke), TargetID: id,
			Decision: "allow", StatusCode: http.StatusNoContent,
		})
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
}

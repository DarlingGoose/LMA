package apiserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/credentials/user"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/deviceauth"
	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

const (
	totpChallengeLifetime = 5 * time.Minute
	browserSessionTTL     = 24 * time.Hour
)

// DurableLoginService handles password and TOTP login using MySQL-backed
// single-use TOTP challenges and the shared rotating session key ring so
// challenges and sessions work seamlessly across API pods and restarts.
type DurableLoginService struct {
	DB          *sql.DB
	Users       user.Store
	SessionKeys *session.RotatingKeyRing
	PublicHost  string
	Secure      bool
	Audit       *AuditStore
	Metrics     *Metrics
}

func MigrateTOTP(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_totp_challenges (
		id CHAR(36) PRIMARY KEY,
		user_id VARCHAR(36) NOT NULL,
		expires_at DATETIME(6) NOT NULL,
		consumed_at DATETIME(6) NULL,
		created_at DATETIME(6) NOT NULL,
		INDEX (user_id, created_at),
		INDEX (expires_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("migrate totp challenges: %w", err)
	}
	return nil
}

func (s DurableLoginService) setSessionCookie(w http.ResponseWriter, u *user.User, methods []string) error {
	data := &session.UserSessionData{
		UserID:      u.UserID(),
		Roles:       u.Roles,
		SignedIn:    true,
		ExpiresAt:   time.Now().Add(browserSessionTTL).Unix(),
		AuthMethods: methods,
		Issuer:      s.PublicHost,
		Audience:    []string{s.PublicHost},
		// Leave Domain empty so the cookie is host-only for the responding API
		// host (e.g. lma-api.darlinggoose.com). Setting Domain to the UI host
		// causes browsers to silently reject the Set-Cookie header.
		Domain: "",
	}
	if err := session.SetSessionCookieWithKeyRing(w, data, s.SessionKeys); err != nil {
		return err
	}
	if !s.Secure {
		// In loopback HTTP development, strip Secure/Partitioned/SameSite=None so
		// standard HTTP clients and browsers send the cookie over http://localhost.
		cookies := w.Header().Values("Set-Cookie")
		w.Header().Del("Set-Cookie")
		for _, raw := range cookies {
			c := strings.ReplaceAll(raw, "; Secure", "")
			c = strings.ReplaceAll(c, "; Partitioned", "")
			c = strings.ReplaceAll(c, "SameSite=None", "SameSite=Lax")
			w.Header().Add("Set-Cookie", c)
		}
	}
	return nil
}

func (s DurableLoginService) LoginPasswordHandler(w http.ResponseWriter, r *http.Request) {
	var req user.LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	u, err := s.Users.GetUserByUsername(r.Context(), req.Username)
	if err != nil || bcrypt.CompareHashAndPassword(u.PasswordHash, []byte(req.Password)) != nil {
		s.Metrics.RecordAuthFailure()
		s.Audit.Record(r.Context(), deviceauth.AuditEvent{
			ActorKind: string(authz.BrowserPrincipal), ActorID: req.Username,
			ScopeKind: string(authz.PlatformScope), ScopeID: authz.PlatformScopeID,
			Operation: "user.login", TargetID: req.Username,
			Decision: "deny", StatusCode: http.StatusUnauthorized,
		})
		http.Error(w, "invalid username or password", http.StatusUnauthorized)
		return
	}
	if u.TOTPEnabled {
		challengeID := uuid.NewString()
		now := time.Now().UTC()
		_, err := s.DB.ExecContext(
			r.Context(),
			`INSERT INTO lma_totp_challenges (id, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`,
			challengeID, u.UserID(), now.Add(totpChallengeLifetime), now,
		)
		if err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"message":   "TOTP required",
			"sessionId": challengeID,
			"userId":    u.UserID(),
			"username":  u.Username,
		})
		return
	}
	if err := s.setSessionCookie(w, u, []string{"password"}); err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}
	s.Audit.Record(r.Context(), deviceauth.AuditEvent{
		ActorKind: string(authz.BrowserPrincipal), ActorID: u.UserID(),
		ScopeKind: string(authz.UserScope), ScopeID: u.UserID(),
		Operation: "user.login", TargetID: u.UserID(),
		Decision: "allow", StatusCode: http.StatusOK,
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"message":  "Logged in successfully",
		"userId":   u.UserID(),
		"username": u.Username,
	})
}

func (s DurableLoginService) LoginTOTPHandler(w http.ResponseWriter, r *http.Request) {
	var req user.TOTPLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if _, err := uuid.Parse(req.SessionID); err != nil || strings.TrimSpace(req.TOTPCode) == "" {
		http.Error(w, "sessionId and totpCode are required", http.StatusBadRequest)
		return
	}
	tx, err := s.DB.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	var userID string
	var expiresAt time.Time
	var consumedAt sql.NullTime
	err = tx.QueryRowContext(
		r.Context(),
		`SELECT user_id, expires_at, consumed_at FROM lma_totp_challenges WHERE id=? FOR UPDATE`,
		req.SessionID,
	).Scan(&userID, &expiresAt, &consumedAt)
	if err != nil || consumedAt.Valid || !time.Now().UTC().Before(expiresAt) {
		s.Metrics.RecordAuthFailure()
		http.Error(w, "invalid or expired TOTP challenge", http.StatusUnauthorized)
		return
	}
	u, err := s.Users.GetUserByID(r.Context(), userID)
	if err != nil || !u.TOTPEnabled || u.TOTPSecret == "" {
		s.Metrics.RecordAuthFailure()
		http.Error(w, "invalid TOTP state", http.StatusUnauthorized)
		return
	}
	if !totp.Validate(strings.TrimSpace(req.TOTPCode), u.TOTPSecret) {
		s.Metrics.RecordAuthFailure()
		s.Audit.Record(r.Context(), deviceauth.AuditEvent{
			ActorKind: string(authz.BrowserPrincipal), ActorID: u.UserID(),
			ScopeKind: string(authz.UserScope), ScopeID: u.UserID(),
			Operation: "user.login.totp", TargetID: u.UserID(),
			Decision: "deny", StatusCode: http.StatusUnauthorized,
		})
		http.Error(w, "invalid TOTP code", http.StatusUnauthorized)
		return
	}
	if _, err := tx.ExecContext(r.Context(), `UPDATE lma_totp_challenges SET consumed_at=UTC_TIMESTAMP(6) WHERE id=?`, req.SessionID); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := s.setSessionCookie(w, u, []string{"password", "totp"}); err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}
	s.Audit.Record(r.Context(), deviceauth.AuditEvent{
		ActorKind: string(authz.BrowserPrincipal), ActorID: u.UserID(),
		ScopeKind: string(authz.UserScope), ScopeID: u.UserID(),
		Operation: "user.login.totp", TargetID: u.UserID(),
		Decision: "allow", StatusCode: http.StatusOK,
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"message":  "Logged in successfully",
		"userId":   u.UserID(),
		"username": u.Username,
	})
}

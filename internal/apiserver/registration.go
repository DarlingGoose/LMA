package apiserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/credentials/user"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/deviceauth"
	"github.com/DarlingGoose/rbac"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"golang.org/x/crypto/bcrypt"
)

const (
	RegistrationModeInvite    = "invite"
	RegistrationModeAllowlist = "allowlist"
	RegistrationModeClosed    = "closed"
	RegistrationModeOpen      = "open"
	DefaultRegistrationMode   = RegistrationModeInvite
)

// NormalizeRegistrationMode validates and normalizes the configured registration mode.
// An empty value defaults to invite-only for safe self-hosting.
func NormalizeRegistrationMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return DefaultRegistrationMode, nil
	}
	switch mode {
	case RegistrationModeInvite, RegistrationModeAllowlist, RegistrationModeClosed, RegistrationModeOpen:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid registration-mode %q (must be invite, allowlist, closed, or open)", raw)
	}
}

// NormalizeAllowedUsernames builds a lowercase set from a list of usernames or
// comma-separated entries.
func NormalizeAllowedUsernames(entries []string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, entry := range entries {
		for _, part := range strings.Split(entry, ",") {
			name := strings.ToLower(strings.TrimSpace(part))
			if name != "" {
				out[name] = struct{}{}
			}
		}
	}
	return out
}

func MigrateRegistrationInvites(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_registration_invites (
		id CHAR(36) PRIMARY KEY,
		code_hash CHAR(64) NOT NULL UNIQUE,
		code_prefix VARCHAR(20) NOT NULL,
		allowed_username VARCHAR(255) NOT NULL DEFAULT '',
		note VARCHAR(255) NOT NULL DEFAULT '',
		max_uses INT NOT NULL DEFAULT 1,
		used_count INT NOT NULL DEFAULT 0,
		created_by VARCHAR(36) NOT NULL,
		expires_at DATETIME(6) NULL,
		revoked_at DATETIME(6) NULL,
		created_at DATETIME(6) NOT NULL,
		INDEX (created_by, created_at),
		INDEX (expires_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("migrate registration invites: %w", err)
	}
	return nil
}

// ResolveBootstrapPassword resolves the bootstrap admin password from either an
// inline value or a secret file path (useful for Docker/Kubernetes secrets).
func ResolveBootstrapPassword(inline, filePath string) (string, error) {
	if strings.TrimSpace(filePath) != "" {
		data, err := os.ReadFile(strings.TrimSpace(filePath))
		if err != nil {
			return "", fmt.Errorf("read bootstrap-admin-password-file: %w", err)
		}
		return strings.TrimRight(string(data), "\r\n"), nil
	}
	return inline, nil
}

// BootstrapAdminAccount idempotently ensures the configured admin account exists
// and holds the lma.platform.admin role. If the user already exists, its password
// is never overwritten.
func BootstrapAdminAccount(
	ctx context.Context,
	store user.Store,
	manager *rbac.Manager,
	username, password, passwordFile string,
	logger *slog.Logger,
) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil
	}
	resolvedPassword, err := ResolveBootstrapPassword(password, passwordFile)
	if err != nil {
		return err
	}

	existing, err := store.GetUserByUsername(ctx, username)
	var targetUser *user.User
	if err == nil && existing != nil {
		targetUser = existing
	} else {
		if resolvedPassword == "" {
			return errors.New("bootstrap-admin-password or bootstrap-admin-password-file is required when bootstrap-admin-username is set and user does not exist yet")
		}
		if err := user.ValidateCredentials(username, resolvedPassword); err != nil {
			return fmt.Errorf("invalid bootstrap admin credentials: %w", err)
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(resolvedPassword), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("hash bootstrap admin password: %w", err)
		}
		newUser := &user.User{
			ID:           uuid.NewString(),
			Username:     username,
			PasswordHash: hash,
			Roles:        []string{authz.RolePlatformAdmin},
		}
		if createErr := store.CreateUser(ctx, newUser); createErr != nil {
			// Handle concurrent startup across multiple API pods cleanly.
			after, getErr := store.GetUserByUsername(ctx, username)
			if getErr != nil || after == nil {
				return fmt.Errorf("create bootstrap admin user %q: %w", username, createErr)
			}
			targetUser = after
		} else {
			targetUser = newUser
			if logger != nil {
				logger.Info("bootstrapped platform admin account", "username", username, "user_id", newUser.ID)
			}
		}
	}

	scope := rbac.Scope{Type: string(authz.PlatformScope), ID: authz.PlatformScopeID}
	assignmentID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("bootstrap-admin:"+targetUser.ID)).String()
	if err := authz.GrantRole(ctx, manager, targetUser.ID, targetUser.Username, authz.RolePlatformAdmin, scope, assignmentID); err != nil {
		// Ignore duplicate assignment if already granted on an earlier startup.
		allowed, checkErr := manager.Check(ctx, rbac.CheckRequest{
			UserID:       targetUser.ID,
			ResourceType: string(authz.PlatformScope),
			ResourceID:   authz.PlatformScopeID,
			Action:       rbac.Action(authz.InviteManage),
		})
		if checkErr != nil || !allowed {
			return fmt.Errorf("grant platform admin role to %q: %w", username, err)
		}
	}
	return nil
}

type RegistrationInvite struct {
	ID              string     `json:"id"`
	CodePrefix      string     `json:"code_prefix"`
	AllowedUsername string     `json:"allowed_username,omitempty"`
	Note            string     `json:"note,omitempty"`
	MaxUses         int        `json:"max_uses"`
	UsedCount       int        `json:"used_count"`
	CreatedBy       string     `json:"created_by"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	Active          bool       `json:"active"`
}

type RegistrationService struct {
	DB               *sql.DB
	Users            user.Store
	Mode             string
	AllowedUsernames map[string]struct{}
	Policy           authz.Policy
	PublicURL        string
	InnerRegister    http.HandlerFunc
	Audit            *AuditStore
}

func (s RegistrationService) IsPlatformAdmin(ctx context.Context, userID string) bool {
	if userID == "" {
		return false
	}
	err := s.Policy.Check(
		ctx,
		authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID},
		authz.Resource{ScopeKind: authz.PlatformScope, ScopeID: authz.PlatformScopeID},
		authz.InviteManage,
	)
	return err == nil
}

// HandlePolicy serves GET /user/registration-policy (public).
func (s RegistrationService) HandlePolicy(w http.ResponseWriter, _ *http.Request) {
	mode := s.Mode
	if mode == "" {
		mode = DefaultRegistrationMode
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"registration_mode":    mode,
		"invite_required":      mode == RegistrationModeInvite,
		"registration_enabled": mode != RegistrationModeClosed,
	})
}

type registrationRequestBody struct {
	Username     string `json:"username"`
	Password     string `json:"password"`
	InviteCode   string `json:"invite_code,omitempty"`
	Discoverable bool   `json:"discoverable,omitempty"`
}

type statusCapturingWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func newStatusCapturingWriter() *statusCapturingWriter {
	return &statusCapturingWriter{header: make(http.Header), status: http.StatusOK}
}

func (w *statusCapturingWriter) Header() http.Header         { return w.header }
func (w *statusCapturingWriter) WriteHeader(code int)        { w.status = code }
func (w *statusCapturingWriter) Write(p []byte) (int, error) { return w.body.Write(p) }

func hashInviteCode(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

func generateInviteCode() (string, string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	code := "lma_inv_" + base64.RawURLEncoding.EncodeToString(raw)
	prefix := code
	if len(prefix) > 14 {
		prefix = prefix[:14]
	}
	return code, prefix, nil
}

// HandleRegister wraps identity.RegisterHandler with the configured registration policy.
func (s RegistrationService) HandleRegister(w http.ResponseWriter, r *http.Request) {
	mode := s.Mode
	if mode == "" {
		mode = DefaultRegistrationMode
	}
	if mode == RegistrationModeClosed {
		writeRegJSON(w, http.StatusForbidden, map[string]string{"error": "registration is disabled on this server"})
		return
	}

	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
		return
	}
	var req registrationRequestBody
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid registration payload"})
		return
	}

	username := strings.TrimSpace(req.Username)
	normalizedUsername := strings.ToLower(username)

	var claimedInviteHash string
	switch mode {
	case RegistrationModeAllowlist:
		if _, ok := s.AllowedUsernames[normalizedUsername]; !ok {
			writeRegJSON(w, http.StatusForbidden, map[string]string{"error": "registration is restricted to approved usernames"})
			return
		}
	case RegistrationModeInvite:
		code := strings.TrimSpace(req.InviteCode)
		if code == "" {
			writeRegJSON(w, http.StatusForbidden, map[string]string{"error": "a valid invite code is required to register"})
			return
		}
		if err := user.ValidateCredentials(username, req.Password); err != nil {
			writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		codeHash := hashInviteCode(code)
		now := time.Now().UTC()
		res, err := s.DB.ExecContext(r.Context(), `
			UPDATE lma_registration_invites
			SET used_count = used_count + 1
			WHERE code_hash = ?
			  AND revoked_at IS NULL
			  AND (expires_at IS NULL OR expires_at > ?)
			  AND used_count < max_uses
			  AND (allowed_username = '' OR LOWER(allowed_username) = ?)
		`, codeHash, now, normalizedUsername)
		if err != nil {
			writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to validate invite code"})
			return
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			writeRegJSON(w, http.StatusForbidden, map[string]string{"error": "invalid, expired, or ineligible invite code"})
			return
		}
		claimedInviteHash = codeHash
	case RegistrationModeOpen:
		// Open registration; pass through directly.
	default:
		writeRegJSON(w, http.StatusForbidden, map[string]string{"error": "registration is disabled on this server"})
		return
	}

	// Forward clean {username, password} body to credentials/user RegisterHandler.
	forwardedPayload, _ := json.Marshal(map[string]string{
		"username": username,
		"password": req.Password,
	})
	cloned := r.Clone(r.Context())
	cloned.Body = io.NopCloser(bytes.NewReader(forwardedPayload))
	cloned.ContentLength = int64(len(forwardedPayload))

	rec := newStatusCapturingWriter()
	s.InnerRegister(rec, cloned)

	if claimedInviteHash != "" && (rec.status < 200 || rec.status >= 300) {
		// Roll back invite consumption if account creation failed (e.g. username already taken).
		_, _ = s.DB.ExecContext(r.Context(),
			`UPDATE lma_registration_invites SET used_count = GREATEST(used_count - 1, 0) WHERE code_hash = ?`,
			claimedInviteHash,
		)
	}

	if rec.status >= 200 && rec.status < 300 && s.Users != nil {
		if created, err := s.Users.GetUserByUsername(r.Context(), username); err == nil && created != nil {
			_ = SetUserDiscoverable(r.Context(), s.DB, created.ID, created.Username, req.Discoverable)
			_ = InitNewAccountOnboarding(r.Context(), s.DB, created.ID)
		}
	}

	for k, vals := range rec.header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(rec.status)
	_, _ = w.Write(rec.body.Bytes())
}

func (s RegistrationService) requireAdmin(r *http.Request) (string, error) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		return "", authz.ErrUnauthenticated
	}
	ses, err := session.GetSession(r.Context())
	if err != nil || ses.UserID == "" {
		return "", authz.ErrUnauthenticated
	}
	if err := s.Policy.Check(
		r.Context(),
		authz.Principal{Kind: authz.BrowserPrincipal, UserID: ses.UserID},
		authz.Resource{ScopeKind: authz.PlatformScope, ScopeID: authz.PlatformScopeID},
		authz.InviteManage,
	); err != nil {
		return "", err
	}
	return ses.UserID, nil
}

// HandleListInvites serves GET /v1/admin/invites.
func (s RegistrationService) HandleListInvites(w http.ResponseWriter, r *http.Request) {
	if _, err := s.requireAdmin(r); err != nil {
		writeAuthzErr(w, err)
		return
	}
	rows, err := s.DB.QueryContext(r.Context(), `
		SELECT id, code_prefix, allowed_username, note, max_uses, used_count, created_by, expires_at, revoked_at, created_at
		FROM lma_registration_invites
		ORDER BY created_at DESC
		LIMIT 200
	`)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to list invites"})
		return
	}
	defer rows.Close()

	now := time.Now().UTC()
	invites := make([]RegistrationInvite, 0)
	for rows.Next() {
		var inv RegistrationInvite
		var expiresAt, revokedAt sql.NullTime
		if err := rows.Scan(
			&inv.ID, &inv.CodePrefix, &inv.AllowedUsername, &inv.Note,
			&inv.MaxUses, &inv.UsedCount, &inv.CreatedBy, &expiresAt, &revokedAt, &inv.CreatedAt,
		); err != nil {
			writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to scan invites"})
			return
		}
		if expiresAt.Valid {
			t := expiresAt.Time.UTC()
			inv.ExpiresAt = &t
		}
		if revokedAt.Valid {
			t := revokedAt.Time.UTC()
			inv.RevokedAt = &t
		}
		inv.Active = inv.RevokedAt == nil &&
			inv.UsedCount < inv.MaxUses &&
			(inv.ExpiresAt == nil || inv.ExpiresAt.After(now))
		invites = append(invites, inv)
	}
	writeRegJSON(w, http.StatusOK, map[string]any{
		"registration_mode": s.Mode,
		"invites":           invites,
	})
}

type createInviteRequest struct {
	AllowedUsername string `json:"allowed_username"`
	Note            string `json:"note"`
	MaxUses         int    `json:"max_uses"`
	ExpiresInHours  int    `json:"expires_in_hours"`
}

// HandleCreateInvite serves POST /v1/admin/invites.
func (s RegistrationService) HandleCreateInvite(w http.ResponseWriter, r *http.Request) {
	adminID, err := s.requireAdmin(r)
	if err != nil {
		writeAuthzErr(w, err)
		return
	}
	var req createInviteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid invite request"})
		return
	}
	maxUses := req.MaxUses
	if maxUses <= 0 {
		maxUses = 1
	}
	if maxUses > 1000 {
		maxUses = 1000
	}
	expiresInHours := req.ExpiresInHours
	if expiresInHours <= 0 {
		expiresInHours = 168 // 7 days default
	}
	if expiresInHours > 24*365 {
		expiresInHours = 24 * 365
	}

	code, prefix, err := generateInviteCode()
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate invite code"})
		return
	}
	now := time.Now().UTC()
	exp := now.Add(time.Duration(expiresInHours) * time.Hour)
	inv := RegistrationInvite{
		ID:              uuid.NewString(),
		CodePrefix:      prefix,
		AllowedUsername: strings.TrimSpace(req.AllowedUsername),
		Note:            strings.TrimSpace(req.Note),
		MaxUses:         maxUses,
		UsedCount:       0,
		CreatedBy:       adminID,
		ExpiresAt:       &exp,
		CreatedAt:       now,
		Active:          true,
	}
	if len(inv.Note) > 255 {
		inv.Note = inv.Note[:255]
	}
	if len(inv.AllowedUsername) > 255 {
		inv.AllowedUsername = inv.AllowedUsername[:255]
	}

	_, err = s.DB.ExecContext(r.Context(), `
		INSERT INTO lma_registration_invites
		(id, code_hash, code_prefix, allowed_username, note, max_uses, used_count, created_by, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?)
	`, inv.ID, hashInviteCode(code), inv.CodePrefix, inv.AllowedUsername, inv.Note, inv.MaxUses, inv.CreatedBy, exp, now)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save invite"})
		return
	}

	if s.Audit != nil {
		s.Audit.Record(r.Context(), deviceauth.AuditEvent{
			ActorKind:  string(authz.BrowserPrincipal),
			ActorID:    adminID,
			ScopeKind:  string(authz.PlatformScope),
			ScopeID:    authz.PlatformScopeID,
			Operation:  string(authz.InviteManage),
			TargetID:   inv.ID,
			Decision:   "allow",
			StatusCode: http.StatusCreated,
		})
	}

	inviteURL := fmt.Sprintf("%s/login?mode=register&invite=%s", strings.TrimRight(s.PublicURL, "/"), url.QueryEscape(code))
	writeRegJSON(w, http.StatusCreated, map[string]any{
		"invite":     inv,
		"code":       code,
		"invite_url": inviteURL,
	})
}

// HandleRevokeInvite serves DELETE /v1/admin/invites/{id}.
func (s RegistrationService) HandleRevokeInvite(w http.ResponseWriter, r *http.Request) {
	adminID, err := s.requireAdmin(r)
	if err != nil {
		writeAuthzErr(w, err)
		return
	}
	id := strings.TrimSpace(mux.Vars(r)["id"])
	if id == "" {
		id = strings.TrimSpace(r.PathValue("id"))
	}
	if id == "" {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invite id is required"})
		return
	}
	now := time.Now().UTC()
	res, err := s.DB.ExecContext(r.Context(),
		`UPDATE lma_registration_invites SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		now, id,
	)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to revoke invite"})
		return
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		writeRegJSON(w, http.StatusNotFound, map[string]string{"error": "invite not found or already revoked"})
		return
	}
	if s.Audit != nil {
		s.Audit.Record(r.Context(), deviceauth.AuditEvent{
			ActorKind:  string(authz.BrowserPrincipal),
			ActorID:    adminID,
			ScopeKind:  string(authz.PlatformScope),
			ScopeID:    authz.PlatformScopeID,
			Operation:  string(authz.InviteManage),
			TargetID:   id,
			Decision:   "revoke",
			StatusCode: http.StatusNoContent,
		})
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeRegJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAuthzErr(w http.ResponseWriter, err error) {
	if errors.Is(err, authz.ErrUnauthenticated) {
		writeRegJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeRegJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
}

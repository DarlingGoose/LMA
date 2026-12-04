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
)

func MigrateUserDiscoverability(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_user_discoverability (
		user_id CHAR(36) PRIMARY KEY,
		username VARCHAR(255) NOT NULL UNIQUE,
		discoverable BOOLEAN NOT NULL DEFAULT FALSE,
		updated_at DATETIME(6) NOT NULL,
		INDEX (discoverable, username)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("migrate user discoverability: %w", err)
	}
	return nil
}

func SetUserDiscoverable(ctx context.Context, db *sql.DB, userID, username string, discoverable bool) error {
	if db == nil || userID == "" || strings.TrimSpace(username) == "" {
		return nil
	}
	now := time.Now().UTC()
	_, err := db.ExecContext(ctx, `
		INSERT INTO lma_user_discoverability (user_id, username, discoverable, updated_at)
		VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			username = VALUES(username),
			discoverable = VALUES(discoverable),
			updated_at = VALUES(updated_at)
	`, userID, strings.TrimSpace(username), discoverable, now)
	return err
}

func GetUserDiscoverable(ctx context.Context, db *sql.DB, userID string) bool {
	if db == nil || userID == "" {
		return false
	}
	var discoverable bool
	err := db.QueryRowContext(ctx, `SELECT discoverable FROM lma_user_discoverability WHERE user_id = ?`, userID).Scan(&discoverable)
	if err != nil {
		return false
	}
	return discoverable
}

type DiscoverableUserResult struct {
	Username string `json:"username"`
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func SearchDiscoverableUsers(ctx context.Context, db *sql.DB, excludeUserID, query string, limit int) ([]DiscoverableUserResult, error) {
	if limit <= 0 || limit > 25 {
		limit = 10
	}
	q := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(query), "@"))
	pattern := "%" + escapeLike(q) + "%"
	prefix := escapeLike(q) + "%"

	rows, err := db.QueryContext(ctx, `
		SELECT username
		FROM lma_user_discoverability
		WHERE discoverable = TRUE
		  AND user_id <> ?
		  AND LOWER(username) LIKE ? ESCAPE '\\'
		ORDER BY (LOWER(username) LIKE ? ESCAPE '\\') DESC, username ASC
		LIMIT ?
	`, excludeUserID, pattern, prefix, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]DiscoverableUserResult, 0)
	for rows.Next() {
		var uname string
		if err := rows.Scan(&uname); err != nil {
			return nil, err
		}
		out = append(out, DiscoverableUserResult{Username: uname})
	}
	return out, nil
}

type UserPrivacyService struct {
	DB    *sql.DB
	Users user.Store
}

// HandleUpdatePrivacy serves PATCH /v1/user/privacy.
func (s UserPrivacyService) HandleUpdatePrivacy(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return
	}
	ses, err := session.GetSession(r.Context())
	if err != nil || ses.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	u, err := s.Users.GetUserByID(r.Context(), ses.UserID)
	if err != nil || u == nil {
		http.Error(w, "user unavailable", http.StatusUnauthorized)
		return
	}
	var req struct {
		Discoverable bool `json:"discoverable"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if err := SetUserDiscoverable(r.Context(), s.DB, u.ID, u.Username, req.Discoverable); err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update privacy settings"})
		return
	}
	writeRegJSON(w, http.StatusOK, map[string]any{
		"discoverable": req.Discoverable,
	})
}

// HandleSearchUsers serves GET /v1/users/search?q=...
// Only returns users who have explicitly opted into discoverability.
func (s UserPrivacyService) HandleSearchUsers(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return
	}
	ses, err := session.GetSession(r.Context())
	if err != nil || ses.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	q := r.URL.Query().Get("q")
	results, err := SearchDiscoverableUsers(r.Context(), s.DB, ses.UserID, q, 10)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to search users"})
		return
	}
	writeRegJSON(w, http.StatusOK, map[string]any{
		"users": results,
	})
}

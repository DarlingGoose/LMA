package files

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// UserFilePreferences stores a user's default writable file connector and
// optional default save folder prefix used across Chat tools, sandbox output
// exports, and Live Canvas saves.
type UserFilePreferences struct {
	DefaultConnectorID string `json:"default_connector_id"`
	DefaultSaveDir     string `json:"default_save_dir"`
}

func MigratePreferences(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_user_file_preferences (
		user_id VARCHAR(64) PRIMARY KEY,
		default_connector_id VARCHAR(64) NOT NULL DEFAULT '',
		default_save_dir VARCHAR(255) NOT NULL DEFAULT '',
		updated_at DATETIME(6) NOT NULL
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	return err
}

func (s Service) GetUserFilePreferences(ctx context.Context, userID string) (UserFilePreferences, error) {
	if s.DB == nil || strings.TrimSpace(userID) == "" {
		return UserFilePreferences{}, nil
	}
	var prefs UserFilePreferences
	err := s.DB.QueryRowContext(ctx,
		`SELECT default_connector_id, default_save_dir FROM lma_user_file_preferences WHERE user_id=?`,
		userID,
	).Scan(&prefs.DefaultConnectorID, &prefs.DefaultSaveDir)
	if errors.Is(err, sql.ErrNoRows) {
		return UserFilePreferences{}, nil
	}
	return prefs, err
}

func (s Service) SetUserFilePreferences(ctx context.Context, userID string, prefs UserFilePreferences) (UserFilePreferences, error) {
	if s.DB == nil {
		return UserFilePreferences{}, errors.New("file preferences storage unavailable")
	}
	dir := strings.Trim(strings.TrimSpace(prefs.DefaultSaveDir), "/")
	if dir != "" && dir != "." {
		clean, err := SanitizeRelPath(dir)
		if err != nil {
			return UserFilePreferences{}, err
		}
		dir = clean
	} else {
		dir = ""
	}
	connID := strings.TrimSpace(prefs.DefaultConnectorID)
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_user_file_preferences (user_id, default_connector_id, default_save_dir, updated_at)
		 VALUES (?, ?, ?, UTC_TIMESTAMP(6))
		 ON DUPLICATE KEY UPDATE
		   default_connector_id=VALUES(default_connector_id),
		   default_save_dir=VALUES(default_save_dir),
		   updated_at=UTC_TIMESTAMP(6)`,
		userID, connID, dir,
	)
	if err != nil {
		return UserFilePreferences{}, err
	}
	return UserFilePreferences{
		DefaultConnectorID: connID,
		DefaultSaveDir:     dir,
	}, nil
}

// HandleGetPreferences serves GET /v1/files/preferences.
func (s Service) HandleGetPreferences(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	prefs, err := s.GetUserFilePreferences(r.Context(), actor.UserID)
	if err != nil {
		http.Error(w, "could not load file preferences", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(prefs)
}

// HandleSetPreferences serves PUT /v1/files/preferences.
func (s Service) HandleSetPreferences(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req UserFilePreferences
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	saved, err := s.SetUserFilePreferences(r.Context(), actor.UserID, req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(saved)
}

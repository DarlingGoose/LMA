package presence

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
	"github.com/DarlingGoose/lma/internal/media"
	"github.com/DarlingGoose/lma/internal/workspace"
	"github.com/gorilla/mux"
)

const PresenceTTL = 45 * time.Second

type MemberPresence struct {
	ProjectID      string    `json:"project_id"`
	UserID         string    `json:"user_id"`
	Username       string    `json:"username"`
	AvatarURL      string    `json:"avatar_url,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	Activity       string    `json:"activity"` // viewing | prompting | idle
	UpdatedAt      time.Time `json:"updated_at"`
}

type Store struct {
	DB *sql.DB
}

func (s Store) EnsureSchema(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_project_presence (
		project_id VARCHAR(64) NOT NULL,
		user_id VARCHAR(64) NOT NULL,
		username VARCHAR(128) NOT NULL,
		conversation_id VARCHAR(64) NOT NULL DEFAULT '',
		activity VARCHAR(24) NOT NULL DEFAULT 'viewing',
		hidden TINYINT(1) NOT NULL DEFAULT 0,
		updated_at DATETIME(6) NOT NULL,
		expires_at DATETIME(6) NOT NULL,
		PRIMARY KEY (project_id, user_id),
		INDEX idx_presence_exp (project_id, expires_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("ensure presence schema: %w", err)
	}
	return nil
}

func (s Store) Upsert(ctx context.Context, projectID, userID, username, convID, activity string, hidden bool) error {
	switch strings.ToLower(strings.TrimSpace(activity)) {
	case "viewing", "prompting", "idle":
		activity = strings.ToLower(strings.TrimSpace(activity))
	default:
		activity = "viewing"
	}
	now := time.Now().UTC()
	exp := now.Add(PresenceTTL)
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_project_presence (project_id, user_id, username, conversation_id, activity, hidden, updated_at, expires_at)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON DUPLICATE KEY UPDATE
		  username=VALUES(username), conversation_id=VALUES(conversation_id),
		  activity=VALUES(activity), hidden=VALUES(hidden),
		  updated_at=VALUES(updated_at), expires_at=VALUES(expires_at)`,
		projectID, userID, username, convID, activity, hidden, now, exp,
	)
	return err
}

func (s Store) ListActive(ctx context.Context, projectID string) ([]MemberPresence, error) {
	now := time.Now().UTC()
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM lma_project_presence WHERE expires_at < ?`, now)
	rows, err := s.DB.QueryContext(ctx,
		`SELECT project_id, user_id, username, conversation_id, activity, updated_at
		 FROM lma_project_presence
		 WHERE project_id=? AND hidden=0 AND expires_at >= ?
		 ORDER BY updated_at DESC`,
		projectID, now,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemberPresence{}
	for rows.Next() {
		var m MemberPresence
		if err := rows.Scan(&m.ProjectID, &m.UserID, &m.Username, &m.ConversationID, &m.Activity, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

type UserLookup interface {
	GetUserByID(ctx context.Context, id string) (*user.User, error)
}

type Service struct {
	Store       Store
	Workspaces  workspace.Store
	Avatars     media.Store
	Users       UserLookup
	SessionUser func(r *http.Request) (*session.UserSessionData, error)
}

func (s Service) requireBrowserUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return "", false
	}
	u, err := s.SessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return "", false
	}
	return u.UserID, true
}

func (s Service) isSharedProject(ctx context.Context, projectID string) bool {
	proj, err := s.Workspaces.GetProject(ctx, projectID)
	if err != nil {
		return false
	}
	ws, err := s.Workspaces.GetWorkspace(ctx, proj.WorkspaceID)
	if err != nil {
		return false
	}
	return ws.Kind == workspace.KindShared
}

// HandleUpdatePresence serves PUT /v1/projects/{projectId}/presence.
func (s Service) HandleUpdatePresence(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projectID := mux.Vars(r)["projectId"]
	if _, err := s.Workspaces.CheckProjectAccess(r.Context(), userID, projectID); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// Personal projects are strictly private and never broadcast presence.
	if !s.isSharedProject(r.Context(), projectID) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var req struct {
		ConversationID string `json:"conversation_id"`
		Activity       string `json:"activity"`
		Hidden         bool   `json:"hidden"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	username := userID
	if s.Users != nil {
		if u, err := s.Users.GetUserByID(r.Context(), userID); err == nil && u != nil {
			username = u.Username
		}
	}
	if err := s.Store.Upsert(r.Context(), projectID, userID, username, req.ConversationID, req.Activity, req.Hidden); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleListPresence serves GET /v1/projects/{projectId}/presence.
func (s Service) HandleListPresence(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projectID := mux.Vars(r)["projectId"]
	if _, err := s.Workspaces.CheckProjectAccess(r.Context(), userID, projectID); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !s.isSharedProject(r.Context(), projectID) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"shared": false, "members": []MemberPresence{}})
		return
	}
	list, err := s.Store.ListActive(r.Context(), projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for i := range list {
		if s.Avatars.DB != nil {
			if etag := s.Avatars.GetAvatarETag(r.Context(), list[i].UserID); etag != "" {
				list[i].AvatarURL = fmt.Sprintf("/v1/users/%s/avatar?v=%s", list[i].UserID, etag)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"shared": true, "members": list})
}

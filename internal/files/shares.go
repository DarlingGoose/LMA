package files

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/user"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type FileShareRecord struct {
	ID          string     `json:"id"`
	OwnerUserID string     `json:"owner_user_id"`
	ConnectorID string     `json:"connector_id"`
	PathPrefix  string     `json:"path_prefix"`
	TargetKind  string     `json:"target_kind"` // "user" | "workspace"
	TargetID    string     `json:"target_id"`
	TargetLabel string     `json:"target_label"`
	CanRead     bool       `json:"can_read"`
	CanWrite    bool       `json:"can_write"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

type FileShareStore struct {
	DB *sql.DB
}

func MigrateFileShares(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS lma_file_shares (
			id CHAR(36) PRIMARY KEY,
			owner_user_id CHAR(36) NOT NULL,
			connector_id CHAR(36) NOT NULL,
			path_prefix VARCHAR(512) NOT NULL,
			target_kind VARCHAR(16) NOT NULL,
			target_id CHAR(36) NOT NULL,
			target_label VARCHAR(255) NOT NULL DEFAULT '',
			can_read TINYINT(1) NOT NULL DEFAULT 1,
			can_write TINYINT(1) NOT NULL DEFAULT 0,
			created_at DATETIME(6) NOT NULL,
			revoked_at DATETIME(6) NULL,
			INDEX idx_file_shares_owner (owner_user_id, connector_id),
			INDEX idx_file_shares_target (target_kind, target_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4
	`)
	return err
}

// PathWithinPrefix returns true when sanitized relPath is equal to or inside sanitized prefix.
func PathWithinPrefix(relPath, prefix string) bool {
	cleanPrefix, err := SanitizeRelPath(prefix)
	if err != nil {
		return false
	}
	cleanPath, err := SanitizeRelPath(relPath)
	if err != nil {
		return false
	}
	if cleanPrefix == "." || cleanPrefix == "" {
		return true
	}
	if cleanPath == cleanPrefix {
		return true
	}
	return strings.HasPrefix(cleanPath, cleanPrefix+"/")
}

func (s FileShareStore) Create(ctx context.Context, rec FileShareRecord) (FileShareRecord, error) {
	if s.DB == nil {
		return FileShareRecord{}, errors.New("file share database unavailable")
	}
	cleanPrefix, err := SanitizeRelPath(rec.PathPrefix)
	if err != nil {
		return FileShareRecord{}, fmt.Errorf("invalid path_prefix: %w", err)
	}
	rec.PathPrefix = cleanPrefix
	rec.TargetKind = strings.ToLower(strings.TrimSpace(rec.TargetKind))
	if rec.TargetKind != "user" && rec.TargetKind != "workspace" {
		return FileShareRecord{}, errors.New("target_kind must be 'user' or 'workspace'")
	}
	if strings.TrimSpace(rec.TargetID) == "" || strings.TrimSpace(rec.ConnectorID) == "" {
		return FileShareRecord{}, errors.New("connector_id and target_id are required")
	}
	if !rec.CanRead && !rec.CanWrite {
		rec.CanRead = true
	}
	if rec.CanWrite {
		rec.CanRead = true
	}
	rec.ID = uuid.NewString()
	rec.CreatedAt = time.Now().UTC()
	canReadInt := 0
	if rec.CanRead {
		canReadInt = 1
	}
	canWriteInt := 0
	if rec.CanWrite {
		canWriteInt = 1
	}
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO lma_file_shares
			(id, owner_user_id, connector_id, path_prefix, target_kind, target_id, target_label, can_read, can_write, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerUserID, rec.ConnectorID, rec.PathPrefix, rec.TargetKind, rec.TargetID, rec.TargetLabel, canReadInt, canWriteInt, rec.CreatedAt)
	if err != nil {
		return FileShareRecord{}, err
	}
	return rec, nil
}

func (s FileShareStore) Revoke(ctx context.Context, ownerUserID, shareID string) error {
	if s.DB == nil {
		return errors.New("file share database unavailable")
	}
	res, err := s.DB.ExecContext(ctx, `
		UPDATE lma_file_shares SET revoked_at = ? WHERE id = ? AND owner_user_id = ? AND revoked_at IS NULL
	`, time.Now().UTC(), strings.TrimSpace(shareID), ownerUserID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("file share not found")
	}
	return nil
}

func scanFileShareRows(rows *sql.Rows) ([]FileShareRecord, error) {
	var out []FileShareRecord
	for rows.Next() {
		var r FileShareRecord
		var cr, cw int
		var rev sql.NullTime
		if err := rows.Scan(&r.ID, &r.OwnerUserID, &r.ConnectorID, &r.PathPrefix, &r.TargetKind, &r.TargetID, &r.TargetLabel, &cr, &cw, &r.CreatedAt, &rev); err != nil {
			return nil, err
		}
		r.CanRead = cr != 0
		r.CanWrite = cw != 0
		if rev.Valid {
			t := rev.Time.UTC()
			r.RevokedAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s FileShareStore) ListOutgoing(ctx context.Context, ownerUserID string) ([]FileShareRecord, error) {
	if s.DB == nil {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, owner_user_id, connector_id, path_prefix, target_kind, target_id, target_label, can_read, can_write, created_at, revoked_at
		FROM lma_file_shares
		WHERE owner_user_id = ? AND revoked_at IS NULL
		ORDER BY created_at DESC
	`, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanFileShareRows(rows)
}

// ListIncoming returns all active file location shares accessible to userID
// (both direct user shares and workspace shares for any workspace userID belongs to).
func (s FileShareStore) ListIncoming(ctx context.Context, userID string) ([]FileShareRecord, error) {
	if s.DB == nil {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT fs.id, fs.owner_user_id, fs.connector_id, fs.path_prefix, fs.target_kind, fs.target_id, fs.target_label, fs.can_read, fs.can_write, fs.created_at, fs.revoked_at
		FROM lma_file_shares fs
		WHERE fs.revoked_at IS NULL
		  AND fs.owner_user_id <> ?
		  AND (
			(fs.target_kind = 'user' AND fs.target_id = ?)
			OR (fs.target_kind = 'workspace' AND EXISTS (
				SELECT 1 FROM lma_workspace_members wm
				WHERE wm.workspace_id = fs.target_id AND wm.user_id = ?
			))
		  )
		ORDER BY fs.created_at DESC
	`, userID, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanFileShareRows(rows)
}

// CheckAccess verifies whether userID has a valid active share on connectorID covering relPath.
func (s FileShareStore) CheckAccess(ctx context.Context, userID, connectorID, relPath string, needWrite bool) (bool, []FileShareRecord) {
	incoming, err := s.ListIncoming(ctx, userID)
	if err != nil || len(incoming) == 0 {
		return false, nil
	}
	var matching []FileShareRecord
	for _, sh := range incoming {
		if sh.ConnectorID != connectorID {
			continue
		}
		if needWrite && !sh.CanWrite {
			continue
		}
		if !needWrite && !sh.CanRead {
			continue
		}
		matching = append(matching, sh)
		if PathWithinPrefix(relPath, sh.PathPrefix) {
			return true, matching
		}
	}
	return false, matching
}

type FileShareUserLookup interface {
	GetUserByUsername(ctx context.Context, username string) (*user.User, error)
}

type FileShareWorkspaceLookup interface {
	GetWorkspaceNameForMember(ctx context.Context, workspaceID, userID string) (string, error)
}

func writeFileJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeFileErr(w http.ResponseWriter, status int, msg string) {
	writeFileJSON(w, status, map[string]string{"error": msg})
}

// HandleListFileShares handles GET /v1/files/shares.
func (s Service) HandleListFileShares(w http.ResponseWriter, r *http.Request) {
	if s.SessionUser == nil || s.FileShares == nil {
		writeFileErr(w, http.StatusServiceUnavailable, "file sharing unavailable")
		return
	}
	ses, err := s.SessionUser(r)
	if err != nil || ses == nil || ses.UserID == "" {
		writeFileErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	out, err := s.FileShares.ListOutgoing(r.Context(), ses.UserID)
	if err != nil {
		writeFileErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	in, err := s.FileShares.ListIncoming(r.Context(), ses.UserID)
	if err != nil {
		writeFileErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if out == nil {
		out = []FileShareRecord{}
	}
	if in == nil {
		in = []FileShareRecord{}
	}
	writeFileJSON(w, http.StatusOK, map[string]any{"outgoing": out, "incoming": in})
}

// HandleCreateFileShare handles POST /v1/files/shares.
func (s Service) HandleCreateFileShare(w http.ResponseWriter, r *http.Request) {
	if s.SessionUser == nil || s.FileShares == nil {
		writeFileErr(w, http.StatusServiceUnavailable, "file sharing unavailable")
		return
	}
	ses, err := s.SessionUser(r)
	if err != nil || ses == nil || ses.UserID == "" {
		writeFileErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req struct {
		ConnectorID       string `json:"connector_id"`
		PathPrefix        string `json:"path_prefix"`
		TargetKind        string `json:"target_kind"` // "user" | "workspace"
		TargetUsername    string `json:"target_username"`
		TargetWorkspaceID string `json:"target_workspace_id"`
		CanRead           *bool  `json:"can_read"`
		CanWrite          bool   `json:"can_write"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeFileErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	rec, err := s.Connectors.GetConnector(r.Context(), strings.TrimSpace(req.ConnectorID))
	if err != nil {
		writeFileErr(w, http.StatusNotFound, "connector not found")
		return
	}
	if rec.OwnerUserID != ses.UserID {
		writeFileErr(w, http.StatusForbidden, "only the connector owner can share file locations")
		return
	}

	targetKind := strings.ToLower(strings.TrimSpace(req.TargetKind))
	var targetID, targetLabel string
	switch targetKind {
	case "user":
		if s.ShareUsers == nil {
			writeFileErr(w, http.StatusServiceUnavailable, "user lookup unavailable")
			return
		}
		uname := strings.TrimPrefix(strings.TrimSpace(req.TargetUsername), "@")
		if uname == "" {
			writeFileErr(w, http.StatusBadRequest, "target_username is required")
			return
		}
		u, uerr := s.ShareUsers.GetUserByUsername(r.Context(), uname)
		if uerr != nil || u == nil {
			writeFileErr(w, http.StatusNotFound, fmt.Sprintf("user @%s not found", uname))
			return
		}
		if u.ID == ses.UserID {
			writeFileErr(w, http.StatusBadRequest, "cannot share with yourself")
			return
		}
		targetID = u.ID
		targetLabel = "@" + u.Username
	case "workspace":
		if s.ShareWorkspaces == nil {
			writeFileErr(w, http.StatusServiceUnavailable, "workspace lookup unavailable")
			return
		}
		wsID := strings.TrimSpace(req.TargetWorkspaceID)
		if wsID == "" {
			writeFileErr(w, http.StatusBadRequest, "target_workspace_id is required")
			return
		}
		wsName, werr := s.ShareWorkspaces.GetWorkspaceNameForMember(r.Context(), wsID, ses.UserID)
		if werr != nil || wsName == "" {
			writeFileErr(w, http.StatusForbidden, "workspace not found or you are not a member")
			return
		}
		targetID = wsID
		targetLabel = wsName
	default:
		writeFileErr(w, http.StatusBadRequest, "target_kind must be 'user' or 'workspace'")
		return
	}

	canRead := true
	if req.CanRead != nil {
		canRead = *req.CanRead
	}
	created, err := s.FileShares.Create(r.Context(), FileShareRecord{
		OwnerUserID: ses.UserID,
		ConnectorID: rec.ID,
		PathPrefix:  strings.TrimSpace(req.PathPrefix),
		TargetKind:  targetKind,
		TargetID:    targetID,
		TargetLabel: targetLabel,
		CanRead:     canRead,
		CanWrite:    req.CanWrite,
	})
	if err != nil {
		writeFileErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeFileJSON(w, http.StatusCreated, created)
}

// HandleRevokeFileShare handles DELETE /v1/files/shares/{shareId}.
func (s Service) HandleRevokeFileShare(w http.ResponseWriter, r *http.Request) {
	if s.SessionUser == nil || s.FileShares == nil {
		writeFileErr(w, http.StatusServiceUnavailable, "file sharing unavailable")
		return
	}
	ses, err := s.SessionUser(r)
	if err != nil || ses == nil || ses.UserID == "" {
		writeFileErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	shareID := strings.TrimSpace(mux.Vars(r)["shareId"])
	if err := s.FileShares.Revoke(r.Context(), ses.UserID, shareID); err != nil {
		writeFileErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeFileJSON(w, http.StatusOK, map[string]any{"revoked": true, "id": shareID})
}

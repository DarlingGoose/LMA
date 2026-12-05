package workspace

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
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

type WorkspaceInviteLink struct {
	ID                string     `json:"id"`
	WorkspaceID       string     `json:"workspace_id"`
	CodePrefix        string     `json:"code_prefix"`
	Role              Role       `json:"role"`
	AllProjectsAccess bool       `json:"all_projects_access"`
	MaxUses           int        `json:"max_uses"`
	UsedCount         int        `json:"used_count"`
	CreatedBy         string     `json:"created_by"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	Active            bool       `json:"active"`
}

type WorkspaceInviteLinkPreview struct {
	WorkspaceID   string     `json:"workspace_id"`
	WorkspaceName string     `json:"workspace_name"`
	Role          Role       `json:"role"`
	AlreadyMember bool       `json:"already_member"`
	Active        bool       `json:"active"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
}

func hashWorkspaceInviteCode(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

func generateWorkspaceInviteCode() (string, string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	code := "lma_wsinv_" + base64.RawURLEncoding.EncodeToString(raw)
	prefix := code
	if len(prefix) > 16 {
		prefix = prefix[:16]
	}
	return code, prefix, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func normalizeInviteRole(role Role) (Role, error) {
	switch strings.ToLower(strings.TrimSpace(string(role))) {
	case "", "editor", "member":
		return RoleEditor, nil
	case "viewer":
		return RoleViewer, nil
	default:
		return "", fmt.Errorf("%w: invalid workspace invite role (use editor or viewer)", ErrInvalidInput)
	}
}

func (s Store) CreateInviteLink(
	ctx context.Context,
	workspaceID, creatorUserID string,
	role Role,
	allProjectsAccess bool,
	maxUses int,
	ttl time.Duration,
) (WorkspaceInviteLink, string, error) {
	normRole, err := normalizeInviteRole(role)
	if err != nil {
		return WorkspaceInviteLink{}, "", err
	}
	ws, err := s.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return WorkspaceInviteLink{}, "", err
	}
	if ws.Kind != KindShared {
		return WorkspaceInviteLink{}, "", fmt.Errorf("%w: cannot create invite links for a personal workspace", ErrForbidden)
	}
	if ws.ArchivedAt != nil {
		return WorkspaceInviteLink{}, "", fmt.Errorf("%w: workspace is archived", ErrConflict)
	}
	acc, err := s.CheckWorkspaceAccess(ctx, creatorUserID, workspaceID)
	if err != nil || !acc.CanManage {
		return WorkspaceInviteLink{}, "", ErrForbidden
	}

	if maxUses <= 0 {
		maxUses = 1
	}
	if maxUses > 500 {
		maxUses = 500
	}
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}

	code, prefix, err := generateWorkspaceInviteCode()
	if err != nil {
		return WorkspaceInviteLink{}, "", err
	}
	now := time.Now().UTC()
	exp := now.Add(ttl)
	link := WorkspaceInviteLink{
		ID:                uuid.NewString(),
		WorkspaceID:       workspaceID,
		CodePrefix:        prefix,
		Role:              normRole,
		AllProjectsAccess: allProjectsAccess,
		MaxUses:           maxUses,
		UsedCount:         0,
		CreatedBy:         creatorUserID,
		ExpiresAt:         &exp,
		CreatedAt:         now,
		Active:            true,
	}
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO lma_workspace_invite_links
		(id, workspace_id, code_hash, code_prefix, role, all_projects_access, max_uses, used_count, created_by, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)
	`, link.ID, link.WorkspaceID, hashWorkspaceInviteCode(code), link.CodePrefix, string(link.Role), boolInt(link.AllProjectsAccess), link.MaxUses, link.CreatedBy, exp, now)
	if err != nil {
		return WorkspaceInviteLink{}, "", err
	}
	return link, code, nil
}

func (s Store) ListInviteLinks(ctx context.Context, workspaceID, actorUserID string) ([]WorkspaceInviteLink, error) {
	acc, err := s.CheckWorkspaceAccess(ctx, actorUserID, workspaceID)
	if err != nil || !acc.CanManage {
		return nil, ErrForbidden
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, workspace_id, code_prefix, role, all_projects_access, max_uses, used_count, created_by, expires_at, revoked_at, created_at
		FROM lma_workspace_invite_links
		WHERE workspace_id = ?
		ORDER BY created_at DESC
		LIMIT 100
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	now := time.Now().UTC()
	out := make([]WorkspaceInviteLink, 0)
	for rows.Next() {
		var l WorkspaceInviteLink
		var roleStr string
		var allProj int
		var expiresAt, revokedAt sql.NullTime
		if err := rows.Scan(
			&l.ID, &l.WorkspaceID, &l.CodePrefix, &roleStr, &allProj,
			&l.MaxUses, &l.UsedCount, &l.CreatedBy, &expiresAt, &revokedAt, &l.CreatedAt,
		); err != nil {
			return nil, err
		}
		l.Role = Role(roleStr)
		l.AllProjectsAccess = allProj != 0
		if expiresAt.Valid {
			t := expiresAt.Time.UTC()
			l.ExpiresAt = &t
		}
		if revokedAt.Valid {
			t := revokedAt.Time.UTC()
			l.RevokedAt = &t
		}
		l.Active = l.RevokedAt == nil &&
			l.UsedCount < l.MaxUses &&
			(l.ExpiresAt == nil || l.ExpiresAt.After(now))
		out = append(out, l)
	}
	return out, nil
}

func (s Store) RevokeInviteLink(ctx context.Context, workspaceID, linkID, actorUserID string) error {
	acc, err := s.CheckWorkspaceAccess(ctx, actorUserID, workspaceID)
	if err != nil || !acc.CanManage {
		return ErrForbidden
	}
	res, err := s.DB.ExecContext(ctx,
		`UPDATE lma_workspace_invite_links SET revoked_at = ? WHERE id = ? AND workspace_id = ? AND revoked_at IS NULL`,
		time.Now().UTC(), linkID, workspaceID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s Store) PreviewInviteLink(ctx context.Context, code, userID string) (WorkspaceInviteLinkPreview, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return WorkspaceInviteLinkPreview{}, ErrInvalidInput
	}
	var workspaceID, wsName, roleStr string
	var maxUses, usedCount int
	var expiresAt, revokedAt sql.NullTime
	err := s.DB.QueryRowContext(ctx, `
		SELECT l.workspace_id, w.name, l.role, l.max_uses, l.used_count, l.expires_at, l.revoked_at
		FROM lma_workspace_invite_links l
		JOIN lma_workspaces w ON w.id = l.workspace_id
		WHERE l.code_hash = ? AND w.archived_at IS NULL
	`, hashWorkspaceInviteCode(code)).Scan(&workspaceID, &wsName, &roleStr, &maxUses, &usedCount, &expiresAt, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkspaceInviteLinkPreview{}, ErrNotFound
	}
	if err != nil {
		return WorkspaceInviteLinkPreview{}, err
	}

	now := time.Now().UTC()
	var expPtr *time.Time
	if expiresAt.Valid {
		t := expiresAt.Time.UTC()
		expPtr = &t
	}
	active := !revokedAt.Valid && usedCount < maxUses && (expPtr == nil || expPtr.After(now))

	alreadyMember := false
	if userID != "" {
		if acc, err := s.CheckWorkspaceAccess(ctx, userID, workspaceID); err == nil && acc.Role != "" {
			alreadyMember = true
		}
	}
	return WorkspaceInviteLinkPreview{
		WorkspaceID:   workspaceID,
		WorkspaceName: wsName,
		Role:          Role(roleStr),
		AlreadyMember: alreadyMember,
		Active:        active,
		ExpiresAt:     expPtr,
	}, nil
}

func (s Store) RedeemInviteLink(ctx context.Context, code, userID string) (Workspace, bool, error) {
	code = strings.TrimSpace(code)
	if code == "" || userID == "" {
		return Workspace{}, false, ErrInvalidInput
	}
	codeHash := hashWorkspaceInviteCode(code)

	var linkID, workspaceID, roleStr string
	var allProj int
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, workspace_id, role, all_projects_access
		FROM lma_workspace_invite_links
		WHERE code_hash = ?
	`, codeHash).Scan(&linkID, &workspaceID, &roleStr, &allProj)
	if errors.Is(err, sql.ErrNoRows) {
		return Workspace{}, false, ErrNotFound
	}
	if err != nil {
		return Workspace{}, false, err
	}

	ws, err := s.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return Workspace{}, false, err
	}
	if ws.ArchivedAt != nil {
		return Workspace{}, false, fmt.Errorf("%w: workspace is archived", ErrConflict)
	}

	// If already a member, succeed idempotently without consuming a link use.
	if acc, err := s.CheckWorkspaceAccess(ctx, userID, workspaceID); err == nil && acc.Role != "" {
		return ws, true, nil
	}

	now := time.Now().UTC()
	res, err := s.DB.ExecContext(ctx, `
		UPDATE lma_workspace_invite_links
		SET used_count = used_count + 1
		WHERE id = ?
		  AND revoked_at IS NULL
		  AND (expires_at IS NULL OR expires_at > ?)
		  AND used_count < max_uses
	`, linkID, now)
	if err != nil {
		return Workspace{}, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return Workspace{}, false, fmt.Errorf("%w: invite link is invalid, expired, or exhausted", ErrConflict)
	}

	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO lma_workspace_members (workspace_id, user_id, role, all_projects_access, joined_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE updated_at = VALUES(updated_at)
	`, workspaceID, userID, roleStr, allProj, now, now)
	if err != nil {
		_, _ = s.DB.ExecContext(ctx, `UPDATE lma_workspace_invite_links SET used_count = GREATEST(used_count - 1, 0) WHERE id = ?`, linkID)
		return Workspace{}, false, err
	}
	return ws, false, nil
}

// HandleListInviteLinks serves GET /v1/workspaces/{workspaceId}/invite-links.
func (s Service) HandleListInviteLinks(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	links, err := s.Store.ListInviteLinks(r.Context(), wsID, userID)
	if err != nil {
		writeErrForWorkspace(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": links})
}

// HandleCreateInviteLink serves POST /v1/workspaces/{workspaceId}/invite-links.
func (s Service) HandleCreateInviteLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	var req struct {
		Role              string `json:"role"`
		AllProjectsAccess *bool  `json:"all_projects_access"`
		MaxUses           int    `json:"max_uses"`
		ExpiresInHours    int    `json:"expires_in_hours"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	allProj := true
	if req.AllProjectsAccess != nil {
		allProj = *req.AllProjectsAccess
	}
	ttl := time.Duration(req.ExpiresInHours) * time.Hour
	if req.ExpiresInHours <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	link, code, err := s.Store.CreateInviteLink(r.Context(), wsID, userID, Role(strings.TrimSpace(req.Role)), allProj, req.MaxUses, ttl)
	if err != nil {
		writeErrForWorkspace(w, err)
		return
	}
	base := strings.TrimRight(s.PublicURL, "/")
	inviteURL := fmt.Sprintf("%s/workspaces/join?code=%s", base, url.QueryEscape(code))
	s.audit(r.Context(), userID, "workspace.invite_link.create", "workspace", wsID, link.ID, "allow", http.StatusCreated)
	writeJSON(w, http.StatusCreated, map[string]any{
		"link":       link,
		"code":       code,
		"invite_url": inviteURL,
	})
}

// HandleRevokeInviteLink serves DELETE /v1/workspaces/{workspaceId}/invite-links/{linkId}.
func (s Service) HandleRevokeInviteLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	linkID := pathVar(r, "linkId")
	if err := s.Store.RevokeInviteLink(r.Context(), wsID, linkID, userID); err != nil {
		writeErrForWorkspace(w, err)
		return
	}
	s.audit(r.Context(), userID, "workspace.invite_link.revoke", "workspace", wsID, linkID, "revoke", http.StatusNoContent)
	w.WriteHeader(http.StatusNoContent)
}

// HandlePreviewInviteLink serves GET /v1/workspaces/join/preview?code=...
// Signed-in users receive full membership/expiry details; unauthenticated callers
// (such as SSR OpenGraph link-preview crawlers or signed-out invitees) receive only
// the workspace name and role for active links, never internal IDs or member data.
func (s Service) HandlePreviewInviteLink(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "code is required")
		return
	}
	userID := ""
	if strings.TrimSpace(r.Header.Get("Authorization")) == "" && s.SessionUser != nil {
		if ses, err := s.SessionUser(r); err == nil && ses != nil && ses.UserID != "" {
			userID = ses.UserID
		}
	}
	preview, err := s.Store.PreviewInviteLink(r.Context(), code, userID)
	if err != nil {
		writeErrForWorkspace(w, err)
		return
	}
	if userID == "" {
		if !preview.Active {
			writeErr(w, http.StatusNotFound, "not_found", "invite link unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"workspace_name": preview.WorkspaceName,
			"role":           preview.Role,
			"active":         true,
		})
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

// HandleJoinWorkspaceByLink serves POST /v1/workspaces/join.
func (s Service) HandleJoinWorkspaceByLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	ws, alreadyMember, err := s.Store.RedeemInviteLink(r.Context(), req.Code, userID)
	if err != nil {
		writeErrForWorkspace(w, err)
		return
	}
	s.audit(r.Context(), userID, "workspace.invite_link.join", "workspace", ws.ID, ws.ID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":      ws,
		"already_member": alreadyMember,
	})
}

func writeErrForWorkspace(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrForbidden):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	case errors.Is(err, ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrInvalidInput):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}

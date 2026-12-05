package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/credentials/user"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/gorilla/mux"
)

func pathVar(r *http.Request, name string) string {
	if v := strings.TrimSpace(mux.Vars(r)[name]); v != "" {
		return v
	}
	return strings.TrimSpace(r.PathValue(name))
}

type AuditCallback func(ctx context.Context, actorUserID, operation, scopeKind, scopeID, targetID, decision string, statusCode int)

type Service struct {
	Store       Store
	Connectors  tunnel.Store
	Users       user.Store
	PublicURL   string
	SessionUser func(*http.Request) (*session.UserSessionData, error)
	OnAudit     AuditCallback
}

// StorageStatus gives contributors a clear, live view of where project content
// is stored and whether a local data connector is currently reachable.
type StorageStatus struct {
	StorageMode        StorageMode    `json:"storage_mode"`
	StorageOwnerUserID string         `json:"storage_owner_user_id"`
	StorageConnectorID string         `json:"storage_connector_id,omitempty"`
	Online             bool           `json:"online"`
	UnsavedIfOffline   bool           `json:"unsaved_if_offline"`
	ContributionNotice string         `json:"contribution_notice"`
	StoragePolicy      *StoragePolicy `json:"storage_policy,omitempty"`
}

type ProjectDetail struct {
	Project
	Storage StorageStatus `json:"storage"`
}

func (s Service) requireBrowserUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "browser session required")
		return "", false
	}
	if s.SessionUser == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return "", false
	}
	ses, err := s.SessionUser(r)
	if err != nil || ses == nil || ses.UserID == "" {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return "", false
	}
	return ses.UserID, true
}

func (s Service) audit(ctx context.Context, actorUserID, op, scopeKind, scopeID, targetID, decision string, status int) {
	if s.OnAudit != nil {
		s.OnAudit(ctx, actorUserID, op, scopeKind, scopeID, targetID, decision, status)
	}
}

func (s Service) connectorOnline(ctx context.Context, connectorID string) bool {
	if connectorID == "" || s.Connectors.DB == nil {
		return false
	}
	rec, err := s.Connectors.GetConnector(ctx, connectorID)
	if err != nil {
		return false
	}
	if !rec.Connected || !rec.Healthy || rec.Draining || rec.RevokedAt != nil {
		return false
	}
	if rec.LeaseExpiresAt != nil && time.Now().UTC().After(*rec.LeaseExpiresAt) {
		return false
	}
	return true
}

func (s Service) verifyConnectorOwner(ctx context.Context, connectorID, ownerUserID string) error {
	if connectorID == "" {
		return nil
	}
	if s.Connectors.DB == nil {
		return ErrNotFound
	}
	rec, err := s.Connectors.GetConnector(ctx, connectorID)
	if err != nil {
		return fmtConnectorErr(err)
	}
	if rec.OwnerUserID != ownerUserID {
		return ErrForbidden
	}
	if rec.RevokedAt != nil {
		return ErrConflict
	}
	return nil
}

func fmtConnectorErr(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(strings.ToLower(err.Error()), "not found") {
		return ErrNotFound
	}
	return err
}

func (s Service) buildStorageStatus(ctx context.Context, p Project) StorageStatus {
	st := StorageStatus{
		StorageMode:        p.StorageMode,
		StorageOwnerUserID: p.StorageOwnerUserID,
		StorageConnectorID: p.StorageConnectorID,
		StoragePolicy:      p.StoragePolicy,
	}
	if p.StorageMode == StorageHosted {
		st.Online = true
		st.UnsavedIfOffline = false
		if p.WorkspaceKind == KindShared {
			st.ContributionNotice = "This shared project uses hosted LMA storage. New chats and memories contributed here are saved to this project's hosted store, not your personal store."
		} else {
			st.ContributionNotice = "This personal project uses hosted LMA storage."
		}
		return st
	}

	online := s.connectorOnline(ctx, p.StorageConnectorID)
	st.Online = online
	st.UnsavedIfOffline = !online
	if p.WorkspaceKind == KindShared {
		if online {
			st.ContributionNotice = "This shared project stores content on the project owner's local data connector. Contributions will be saved on that device, not in hosted storage or your personal store."
		} else {
			st.ContributionNotice = "The project owner's local data connector is currently offline. Saved project history is unavailable, and any new chat stays unsaved in your current browser session only."
		}
	} else {
		if online {
			st.ContributionNotice = "This personal project stores content on your local data connector."
		} else {
			st.ContributionNotice = "Your local data connector is offline. Saved history is unavailable, and any new chat stays unsaved in your current browser session only."
		}
	}
	return st
}

// HandleListWorkspaces handles GET /v1/workspaces.
func (s Service) HandleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	workspaces, err := s.Store.ListWorkspacesForUser(r.Context(), userID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	invitations, err := s.Store.ListInvitationsForUser(r.Context(), userID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if workspaces == nil {
		workspaces = []Workspace{}
	}
	if invitations == nil {
		invitations = []WorkspaceInvitation{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspaces":          workspaces,
		"pending_invitations": invitations,
	})
}

// HandleCreateWorkspace handles POST /v1/workspaces.
func (s Service) HandleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	ws, err := s.Store.CreateSharedWorkspace(r.Context(), userID, req.Name, req.Description)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	// Create a default "General" hosted project so the new shared workspace is immediately selectable in Chat.
	_, _ = s.Store.CreateProject(r.Context(), CreateProjectInput{
		WorkspaceID: ws.ID,
		ActorUserID: userID,
		Name:        "General",
		StorageMode: StorageHosted,
	})
	s.audit(r.Context(), userID, "workspace.create", "workspace", ws.ID, ws.ID, "allow", http.StatusCreated)
	writeJSON(w, http.StatusCreated, ws)
}

// HandleUpdateWorkspace handles PATCH /v1/workspaces/{workspaceId}.
func (s Service) HandleUpdateWorkspace(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Archived    *bool   `json:"archived"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	ws, err := s.Store.UpdateWorkspace(r.Context(), wsID, userID, req.Name, req.Description, req.Archived)
	if err != nil {
		s.audit(r.Context(), userID, "workspace.update", "workspace", wsID, wsID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "workspace.update", "workspace", ws.ID, ws.ID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, ws)
}

// HandleCreateInvitation handles POST /v1/workspaces/{workspaceId}/invitations.
func (s Service) HandleCreateInvitation(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	var req struct {
		InviteeUserID     string `json:"invitee_user_id"`
		InviteeUsername   string `json:"invitee_username"`
		Role              Role   `json:"role"`
		AllProjectsAccess bool   `json:"all_projects_access"`
		TTLHours          int    `json:"ttl_hours"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	inviteeID := strings.TrimSpace(req.InviteeUserID)
	if inviteeID == "" && strings.TrimSpace(req.InviteeUsername) != "" {
		if s.Users == nil {
			writeErr(w, http.StatusBadRequest, "invalid_request", "username lookup unavailable")
			return
		}
		cleanName := strings.TrimPrefix(strings.TrimSpace(req.InviteeUsername), "@")
		u, err := s.Users.GetUserByUsername(r.Context(), cleanName)
		if err != nil || u == nil || u.ID == "" {
			writeErr(w, http.StatusNotFound, "not_found", "invited user not found")
			return
		}
		inviteeID = u.ID
	}
	if inviteeID == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invitee_user_id or invitee_username is required")
		return
	}
	var ttl time.Duration
	if req.TTLHours > 0 {
		if req.TTLHours > 24*30 {
			req.TTLHours = 24 * 30
		}
		ttl = time.Duration(req.TTLHours) * time.Hour
	}
	inv, err := s.Store.CreateInvitation(r.Context(), wsID, userID, inviteeID, req.Role, req.AllProjectsAccess, ttl)
	if err != nil {
		s.audit(r.Context(), userID, "workspace.invite", "workspace", wsID, inviteeID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "workspace.invite", "workspace", wsID, inviteeID, "allow", http.StatusCreated)
	writeJSON(w, http.StatusCreated, inv)
}

// HandleRespondInvitation handles POST /v1/workspaces/{workspaceId}/invitations/{invitationId}/respond.
func (s Service) HandleRespondInvitation(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	invID := pathVar(r, "invitationId")
	var req struct {
		Decision string `json:"decision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	dec := strings.ToLower(strings.TrimSpace(req.Decision))
	if dec != "accept" && dec != "decline" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "decision must be accept or decline")
		return
	}
	inv, err := s.Store.RespondInvitation(r.Context(), wsID, invID, userID, dec == "accept")
	if err != nil {
		s.audit(r.Context(), userID, "workspace.invite."+dec, "workspace", wsID, invID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "workspace.invite."+dec, "workspace", wsID, invID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, inv)
}

// HandleListWorkspaceMembers handles GET /v1/workspaces/{workspaceId}/members.
func (s Service) HandleListWorkspaceMembers(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	members, err := s.Store.ListWorkspaceMembers(r.Context(), wsID, userID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if members == nil {
		members = []WorkspaceMember{}
	}
	if s.Users != nil {
		for i := range members {
			if u, err := s.Users.GetUserByID(r.Context(), members[i].UserID); err == nil && u != nil {
				members[i].Username = u.Username
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

// HandleUpdateWorkspaceMember handles PATCH /v1/workspaces/{workspaceId}/members/{memberUserId}.
func (s Service) HandleUpdateWorkspaceMember(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	memberID := pathVar(r, "memberUserId")
	var req struct {
		Role              Role `json:"role"`
		AllProjectsAccess bool `json:"all_projects_access"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	m, err := s.Store.UpdateWorkspaceMember(r.Context(), wsID, userID, memberID, req.Role, req.AllProjectsAccess)
	if err != nil {
		s.audit(r.Context(), userID, "workspace.member.update", "workspace", wsID, memberID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "workspace.member.update", "workspace", wsID, memberID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, m)
}

// HandleRemoveWorkspaceMember handles DELETE /v1/workspaces/{workspaceId}/members/{memberUserId}.
func (s Service) HandleRemoveWorkspaceMember(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	memberID := pathVar(r, "memberUserId")
	if err := s.Store.RemoveWorkspaceMember(r.Context(), wsID, userID, memberID); err != nil {
		s.audit(r.Context(), userID, "workspace.member.remove", "workspace", wsID, memberID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "workspace.member.remove", "workspace", wsID, memberID, "allow", http.StatusNoContent)
	w.WriteHeader(http.StatusNoContent)
}

// HandleListAllProjects handles GET /v1/projects.
func (s Service) HandleListAllProjects(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projects, err := s.Store.ListAllProjectsForUser(r.Context(), userID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	out := make([]ProjectDetail, 0, len(projects))
	for _, p := range projects {
		out = append(out, ProjectDetail{
			Project: p,
			Storage: s.buildStorageStatus(r.Context(), p),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": out})
}

// HandleListWorkspaceProjects handles GET /v1/workspaces/{workspaceId}/projects.
func (s Service) HandleListWorkspaceProjects(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	projects, err := s.Store.ListProjectsForWorkspace(r.Context(), wsID, userID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	out := make([]ProjectDetail, 0, len(projects))
	for _, p := range projects {
		out = append(out, ProjectDetail{
			Project: p,
			Storage: s.buildStorageStatus(r.Context(), p),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": out})
}

// HandleCreateProject handles POST /v1/workspaces/{workspaceId}/projects.
func (s Service) HandleCreateProject(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := pathVar(r, "workspaceId")
	var req struct {
		Name               string         `json:"name"`
		Description        string         `json:"description"`
		StorageMode        StorageMode    `json:"storage_mode"`
		StorageConnectorID string         `json:"storage_connector_id"`
		StoragePolicy      *StoragePolicy `json:"storage_policy"`
		Instructions       string         `json:"instructions"`
		RetentionDays      *int           `json:"retention_days"`
		DefaultModel       string         `json:"default_model"`
		AllowedModels      []string       `json:"allowed_models"`
		AllowedMCPServers  []string       `json:"allowed_mcp_servers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if req.StorageMode == StorageLocal && strings.TrimSpace(req.StorageConnectorID) != "" {
		if err := s.verifyConnectorOwner(r.Context(), strings.TrimSpace(req.StorageConnectorID), userID); err != nil {
			s.audit(r.Context(), userID, "project.create", "workspace", wsID, req.StorageConnectorID, "deny", statusForErr(err))
			writeStoreErr(w, err)
			return
		}
	}
	proj, err := s.Store.CreateProject(r.Context(), CreateProjectInput{
		WorkspaceID:        wsID,
		ActorUserID:        userID,
		Name:               req.Name,
		Description:        req.Description,
		StorageMode:        req.StorageMode,
		StorageConnectorID: req.StorageConnectorID,
		StoragePolicy:      req.StoragePolicy,
		Instructions:       req.Instructions,
		RetentionDays:      req.RetentionDays,
		DefaultModel:       req.DefaultModel,
		AllowedModels:      req.AllowedModels,
		AllowedMCPServers:  req.AllowedMCPServers,
	})
	if err != nil {
		s.audit(r.Context(), userID, "project.create", "workspace", wsID, "", "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "project.create", "workspace", wsID, proj.ID, "allow", http.StatusCreated)
	writeJSON(w, http.StatusCreated, ProjectDetail{
		Project: proj,
		Storage: s.buildStorageStatus(r.Context(), proj),
	})
}

// HandleGetProject handles GET /v1/projects/{projectId}.
func (s Service) HandleGetProject(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projID := pathVar(r, "projectId")
	acc, err := s.Store.CheckProjectAccess(r.Context(), userID, projID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ProjectDetail{
		Project: acc.Project,
		Storage: s.buildStorageStatus(r.Context(), acc.Project),
	})
}

// HandleUpdateProject handles PATCH /v1/projects/{projectId}.
func (s Service) HandleUpdateProject(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projID := pathVar(r, "projectId")
	var req struct {
		Name              *string   `json:"name"`
		Description       *string   `json:"description"`
		Instructions      *string   `json:"instructions"`
		RetentionDays     *int      `json:"retention_days"`
		DefaultModel      *string   `json:"default_model"`
		AllowedModels     *[]string `json:"allowed_models"`
		AllowedMCPServers *[]string `json:"allowed_mcp_servers"`
		Archived          *bool     `json:"archived"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	proj, err := s.Store.UpdateProject(r.Context(), UpdateProjectInput{
		ProjectID:         projID,
		ActorUserID:       userID,
		Name:              req.Name,
		Description:       req.Description,
		Instructions:      req.Instructions,
		RetentionDays:     req.RetentionDays,
		DefaultModel:      req.DefaultModel,
		AllowedModels:     req.AllowedModels,
		AllowedMCPServers: req.AllowedMCPServers,
		Archive:           req.Archived,
	})
	if err != nil {
		s.audit(r.Context(), userID, "project.update", "project", projID, projID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "project.update", "workspace", proj.WorkspaceID, proj.ID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, ProjectDetail{
		Project: proj,
		Storage: s.buildStorageStatus(r.Context(), proj),
	})
}

// HandleMoveProject handles POST /v1/projects/{projectId}/move.
func (s Service) HandleMoveProject(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projID := pathVar(r, "projectId")
	var req struct {
		TargetWorkspaceID string `json:"target_workspace_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	proj, err := s.Store.MoveProject(r.Context(), projID, userID, strings.TrimSpace(req.TargetWorkspaceID))
	if err != nil {
		s.audit(r.Context(), userID, "project.move", "project", projID, req.TargetWorkspaceID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "project.move", "workspace", proj.WorkspaceID, proj.ID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, ProjectDetail{
		Project: proj,
		Storage: s.buildStorageStatus(r.Context(), proj),
	})
}

// HandleMigrateProjectStorage handles POST /v1/projects/{projectId}/storage/migrate.
func (s Service) HandleMigrateProjectStorage(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projID := pathVar(r, "projectId")
	var req struct {
		StorageMode        StorageMode    `json:"storage_mode"`
		StorageConnectorID string         `json:"storage_connector_id"`
		StoragePolicy      *StoragePolicy `json:"storage_policy"`
		ConfirmMigration   bool           `json:"confirm_migration"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if req.StorageMode == StorageLocal && strings.TrimSpace(req.StorageConnectorID) != "" {
		if err := s.verifyConnectorOwner(r.Context(), strings.TrimSpace(req.StorageConnectorID), userID); err != nil {
			s.audit(r.Context(), userID, "project.storage.migrate", "project", projID, req.StorageConnectorID, "deny", statusForErr(err))
			writeStoreErr(w, err)
			return
		}
	}
	proj, err := s.Store.MigrateProjectStorage(r.Context(), projID, userID, req.StorageMode, req.StorageConnectorID, req.StoragePolicy, req.ConfirmMigration)
	if err != nil {
		s.audit(r.Context(), userID, "project.storage.migrate", "project", projID, projID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "project.storage.migrate", "workspace", proj.WorkspaceID, proj.ID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, ProjectDetail{
		Project: proj,
		Storage: s.buildStorageStatus(r.Context(), proj),
	})
}

// HandleEffectiveInstructions handles GET /v1/projects/{projectId}/instructions/effective.
func (s Service) HandleEffectiveInstructions(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projID := pathVar(r, "projectId")
	acc, err := s.Store.CheckProjectAccess(r.Context(), userID, projID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	optIn := strings.EqualFold(r.URL.Query().Get("opt_in_private"), "true") || r.URL.Query().Get("opt_in_private") == "1"
	userGlobal := r.URL.Query().Get("preview_user_global")
	eff := ResolveEffectiveInstructions(acc.Project, userGlobal, optIn)
	writeJSON(w, http.StatusOK, eff)
}

// HandleListProjectMembers handles GET /v1/projects/{projectId}/members.
func (s Service) HandleListProjectMembers(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projID := pathVar(r, "projectId")
	members, err := s.Store.ListProjectMembers(r.Context(), projID, userID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if members == nil {
		members = []ProjectMember{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

// HandleSetProjectMember handles PUT /v1/projects/{projectId}/members/{memberUserId}.
func (s Service) HandleSetProjectMember(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projID := pathVar(r, "projectId")
	memberID := pathVar(r, "memberUserId")
	var req struct {
		Role Role `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	m, err := s.Store.SetProjectMember(r.Context(), projID, userID, memberID, req.Role)
	if err != nil {
		s.audit(r.Context(), userID, "project.member.set", "project", projID, memberID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "project.member.set", "project", projID, memberID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, m)
}

// HandleRemoveProjectMember handles DELETE /v1/projects/{projectId}/members/{memberUserId}.
func (s Service) HandleRemoveProjectMember(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projID := pathVar(r, "projectId")
	memberID := pathVar(r, "memberUserId")
	if err := s.Store.RemoveProjectMember(r.Context(), projID, userID, memberID); err != nil {
		s.audit(r.Context(), userID, "project.member.remove", "project", projID, memberID, "deny", statusForErr(err))
		writeStoreErr(w, err)
		return
	}
	s.audit(r.Context(), userID, "project.member.remove", "project", projID, memberID, "allow", http.StatusNoContent)
	w.WriteHeader(http.StatusNoContent)
}

func statusForErr(err error) int {
	switch {
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrPolicyUnconfirmed), errors.Is(err, ErrMigrationUnreviewed):
		return http.StatusBadRequest
	case errors.Is(err, ErrConflict):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func writeStoreErr(w http.ResponseWriter, err error) {
	status := statusForErr(err)
	code := "internal_error"
	switch status {
	case http.StatusNotFound:
		code = "not_found"
	case http.StatusForbidden:
		code = "forbidden"
	case http.StatusBadRequest:
		code = "invalid_request"
	case http.StatusConflict:
		code = "conflict"
	}
	msg := err.Error()
	if status == http.StatusInternalServerError {
		msg = "internal workspace error"
	}
	writeErr(w, status, code, msg)
}

func writeErr(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

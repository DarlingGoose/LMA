package shares

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/gorilla/mux"
)

// WorkspaceDeviceShare grants all current members of a shared workspace access
// to a connector's GPU/models and/or MCP servers. Access is evaluated live
// against lma_workspace_members so removing a member immediately revokes access.
type WorkspaceDeviceShare struct {
	WorkspaceID       string    `json:"workspace_id"`
	ConnectorID       string    `json:"connector_id"`
	ConnectorName     string    `json:"connector_name,omitempty"`
	OwnerUserID       string    `json:"owner_user_id"`
	OwnerUsername     string    `json:"owner_username,omitempty"`
	AllowModels       bool      `json:"allow_models"`
	AllowedModels     []string  `json:"allowed_models"`
	AllowMCP          bool      `json:"allow_mcp"`
	AllowedMCPServers []string  `json:"allowed_mcp_servers"`
	Connected         bool      `json:"connected"`
	Healthy           bool      `json:"healthy"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

func (w WorkspaceDeviceShare) PermitsModel(modelName string) bool {
	if !w.AllowModels {
		return false
	}
	if len(w.AllowedModels) == 0 {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(modelName))
	for _, m := range w.AllowedModels {
		if strings.ToLower(strings.TrimSpace(m)) == target {
			return true
		}
	}
	return false
}

func (w WorkspaceDeviceShare) PermitsMCPServer(serverID string) bool {
	if !w.AllowMCP {
		return false
	}
	if len(w.AllowedMCPServers) == 0 {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(serverID))
	for _, s := range w.AllowedMCPServers {
		if strings.ToLower(strings.TrimSpace(s)) == target {
			return true
		}
	}
	return false
}

func (s Store) IsWorkspaceMember(ctx context.Context, workspaceID, userID string) (string, bool, error) {
	if s.DB == nil {
		return "", false, nil
	}
	var role string
	err := s.DB.QueryRowContext(ctx,
		`SELECT role FROM lma_workspace_members WHERE workspace_id=? AND user_id=?`,
		workspaceID, userID,
	).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return role, true, nil
}

func (s Store) UpsertWorkspaceDeviceShare(ctx context.Context, rec WorkspaceDeviceShare) (WorkspaceDeviceShare, error) {
	if s.DB == nil {
		return rec, errors.New("share store unavailable")
	}
	if strings.TrimSpace(rec.WorkspaceID) == "" || strings.TrimSpace(rec.ConnectorID) == "" || strings.TrimSpace(rec.OwnerUserID) == "" {
		return WorkspaceDeviceShare{}, ErrInvalidShare
	}
	if !rec.AllowModels && !rec.AllowMCP {
		return WorkspaceDeviceShare{}, errors.New("at least one of allow_models or allow_mcp must be enabled")
	}
	modelsJSON, _ := json.Marshal(rec.AllowedModels)
	mcpJSON, _ := json.Marshal(rec.AllowedMCPServers)
	now := time.Now().UTC()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_workspace_device_shares
		 (workspace_id, connector_id, owner_user_id, allow_models, allowed_models_json, allow_mcp, allowed_mcp_servers_json, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE
		   owner_user_id=VALUES(owner_user_id),
		   allow_models=VALUES(allow_models),
		   allowed_models_json=VALUES(allowed_models_json),
		   allow_mcp=VALUES(allow_mcp),
		   allowed_mcp_servers_json=VALUES(allowed_mcp_servers_json),
		   updated_at=VALUES(updated_at)`,
		rec.WorkspaceID, rec.ConnectorID, rec.OwnerUserID,
		rec.AllowModels, string(modelsJSON), rec.AllowMCP, string(mcpJSON), now, now,
	)
	if err != nil {
		return WorkspaceDeviceShare{}, err
	}
	rec.CreatedAt = now
	rec.UpdatedAt = now
	return rec, nil
}

func (s Store) DeleteWorkspaceDeviceShare(ctx context.Context, workspaceID, connectorID string) error {
	if s.DB == nil {
		return nil
	}
	_, err := s.DB.ExecContext(ctx,
		`DELETE FROM lma_workspace_device_shares WHERE workspace_id=? AND connector_id=?`,
		workspaceID, connectorID,
	)
	return err
}

func scanWorkspaceDeviceShares(rows *sql.Rows) ([]WorkspaceDeviceShare, error) {
	defer rows.Close()
	out := make([]WorkspaceDeviceShare, 0)
	for rows.Next() {
		var rec WorkspaceDeviceShare
		var modelsRaw, mcpRaw sql.NullString
		if err := rows.Scan(
			&rec.WorkspaceID, &rec.ConnectorID, &rec.OwnerUserID,
			&rec.AllowModels, &modelsRaw, &rec.AllowMCP, &mcpRaw,
			&rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if modelsRaw.Valid && strings.TrimSpace(modelsRaw.String) != "" {
			_ = json.Unmarshal([]byte(modelsRaw.String), &rec.AllowedModels)
		}
		if mcpRaw.Valid && strings.TrimSpace(mcpRaw.String) != "" {
			_ = json.Unmarshal([]byte(mcpRaw.String), &rec.AllowedMCPServers)
		}
		if rec.AllowedModels == nil {
			rec.AllowedModels = []string{}
		}
		if rec.AllowedMCPServers == nil {
			rec.AllowedMCPServers = []string{}
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s Store) ListWorkspaceDeviceShares(ctx context.Context, workspaceID string) ([]WorkspaceDeviceShare, error) {
	if s.DB == nil {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT workspace_id, connector_id, owner_user_id, allow_models, allowed_models_json, allow_mcp, allowed_mcp_servers_json, created_at, updated_at
		 FROM lma_workspace_device_shares
		 WHERE workspace_id=?
		 ORDER BY created_at DESC`,
		workspaceID,
	)
	if err != nil {
		return nil, err
	}
	return scanWorkspaceDeviceShares(rows)
}

func (s Store) ListWorkspaceDeviceSharesForUser(ctx context.Context, userID string) ([]WorkspaceDeviceShare, error) {
	if s.DB == nil {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT d.workspace_id, d.connector_id, d.owner_user_id, d.allow_models, d.allowed_models_json, d.allow_mcp, d.allowed_mcp_servers_json, d.created_at, d.updated_at
		 FROM lma_workspace_device_shares d
		 JOIN lma_workspace_members m ON m.workspace_id = d.workspace_id
		 WHERE m.user_id = ? AND d.owner_user_id <> ?`,
		userID, userID,
	)
	if err != nil {
		return nil, err
	}
	return scanWorkspaceDeviceShares(rows)
}

func (s Store) ListWorkspaceDeviceSharesForUserAndConnector(ctx context.Context, userID, connectorID string) ([]WorkspaceDeviceShare, error) {
	if s.DB == nil {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT d.workspace_id, d.connector_id, d.owner_user_id, d.allow_models, d.allowed_models_json, d.allow_mcp, d.allowed_mcp_servers_json, d.created_at, d.updated_at
		 FROM lma_workspace_device_shares d
		 JOIN lma_workspace_members m ON m.workspace_id = d.workspace_id
		 WHERE m.user_id = ? AND d.connector_id = ?`,
		userID, connectorID,
	)
	if err != nil {
		return nil, err
	}
	return scanWorkspaceDeviceShares(rows)
}

// ListAccessibleSharedConnectors returns all connector records shared with userID
// via either direct active user shares or shared-workspace device shares.
func (s Service) ListAccessibleSharedConnectors(ctx context.Context, userID string) ([]tunnel.ConnectorRecord, error) {
	if s.Store.DB == nil {
		return nil, nil
	}
	seen := make(map[string]bool)
	var out []tunnel.ConnectorRecord
	addConn := func(connID, expectedOwner string) {
		if connID == "" || seen[connID] {
			return
		}
		rec, err := s.Connectors.GetConnector(ctx, connID)
		if err != nil {
			return
		}
		if expectedOwner != "" && rec.OwnerUserID != expectedOwner {
			return
		}
		seen[connID] = true
		out = append(out, rec)
	}

	if direct, err := s.Store.ListByRecipient(ctx, userID); err == nil {
		now := time.Now().UTC()
		for _, sh := range direct {
			if sh.Status != StatusActive || sh.RevokedAt != nil {
				continue
			}
			usageDate := UsageDateInTimezone(now, sh.Timezone)
			usage, _ := s.Store.GetDailyUsage(ctx, sh.ID, usageDate)
			if EvaluateAccess(now, sh, usage, AccessRequest{Action: authz.ConnectorRead, SkipConcurrency: true}).Allowed {
				addConn(sh.ConnectorID, sh.OwnerUserID)
			}
		}
	}
	if wsShares, err := s.Store.ListWorkspaceDeviceSharesForUser(ctx, userID); err == nil {
		for _, ws := range wsShares {
			if ws.AllowModels || ws.AllowMCP {
				addConn(ws.ConnectorID, ws.OwnerUserID)
			}
		}
	}
	return out, nil
}

// HandleListWorkspaceDevices serves GET /v1/workspaces/{workspaceId}/devices.
func (s Service) HandleListWorkspaceDevices(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := strings.TrimSpace(mux.Vars(r)["workspaceId"])
	if _, member, err := s.Store.IsWorkspaceMember(r.Context(), wsID, userID); err != nil || !member {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	items, err := s.Store.ListWorkspaceDeviceShares(r.Context(), wsID)
	if err != nil {
		http.Error(w, "could not list workspace devices", http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	for i := range items {
		if s.Users != nil {
			if u, err := s.Users.GetUserByID(r.Context(), items[i].OwnerUserID); err == nil && u != nil {
				items[i].OwnerUsername = u.Username
			}
		}
		if rec, err := s.Connectors.GetConnector(r.Context(), items[i].ConnectorID); err == nil {
			items[i].ConnectorName = rec.DeviceName
			items[i].Connected = rec.Connected && rec.IsRoutable(now)
			items[i].Healthy = rec.Healthy && items[i].Connected
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// HandleShareWorkspaceDevice serves POST /v1/workspaces/{workspaceId}/devices.
func (s Service) HandleShareWorkspaceDevice(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	wsID := strings.TrimSpace(mux.Vars(r)["workspaceId"])
	if _, member, err := s.Store.IsWorkspaceMember(r.Context(), wsID, userID); err != nil || !member {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var req struct {
		ConnectorID       string   `json:"connector_id"`
		AllowModels       *bool    `json:"allow_models"`
		AllowedModels     []string `json:"allowed_models"`
		AllowMCP          *bool    `json:"allow_mcp"`
		AllowedMCPServers []string `json:"allowed_mcp_servers"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	connID := strings.TrimSpace(req.ConnectorID)
	connRec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		http.Error(w, "connector not found", http.StatusNotFound)
		return
	}
	if connRec.OwnerUserID != userID {
		http.Error(w, "only the device owner can share a device with a workspace", http.StatusForbidden)
		return
	}
	allowModels := true
	if req.AllowModels != nil {
		allowModels = *req.AllowModels
	}
	allowMCP := true
	if req.AllowMCP != nil {
		allowMCP = *req.AllowMCP
	}
	saved, err := s.Store.UpsertWorkspaceDeviceShare(r.Context(), WorkspaceDeviceShare{
		WorkspaceID:       wsID,
		ConnectorID:       connID,
		OwnerUserID:       userID,
		AllowModels:       allowModels,
		AllowedModels:     req.AllowedModels,
		AllowMCP:          allowMCP,
		AllowedMCPServers: req.AllowedMCPServers,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	saved.ConnectorName = connRec.DeviceName
	saved.Connected = connRec.Connected && connRec.IsRoutable(time.Now().UTC())
	saved.Healthy = connRec.Healthy && saved.Connected
	if s.Users != nil {
		if u, uerr := s.Users.GetUserByID(r.Context(), userID); uerr == nil && u != nil {
			saved.OwnerUsername = u.Username
		}
	}
	s.audit(r.Context(), userID, "workspace.device.share", wsID+":"+connID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, saved)
}

// HandleUnshareWorkspaceDevice serves DELETE /v1/workspaces/{workspaceId}/devices/{connectorId}.
func (s Service) HandleUnshareWorkspaceDevice(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	vars := mux.Vars(r)
	wsID := strings.TrimSpace(vars["workspaceId"])
	connID := strings.TrimSpace(vars["connectorId"])
	role, member, err := s.Store.IsWorkspaceMember(r.Context(), wsID, userID)
	if err != nil || !member {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	isOwner := false
	if connRec, err := s.Connectors.GetConnector(r.Context(), connID); err == nil && connRec.OwnerUserID == userID {
		isOwner = true
	}
	isAdmin := strings.EqualFold(role, "owner") || strings.EqualFold(role, "admin")
	if !isOwner && !isAdmin {
		http.Error(w, "only the device owner or workspace admin can unshare this device", http.StatusForbidden)
		return
	}
	if err := s.Store.DeleteWorkspaceDeviceShare(r.Context(), wsID, connID); err != nil {
		http.Error(w, "could not unshare device", http.StatusInternalServerError)
		return
	}
	s.audit(r.Context(), userID, "workspace.device.unshare", wsID+":"+connID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}

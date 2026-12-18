package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/pluginoauth"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// Service exposes the /v1/mcp/* browser/gateway endpoints backed by the
// shared MySQL MCP registry and replicated tunnel.Hub.
type Service struct {
	Store                 Store
	Connectors            tunnel.Store
	Hub                   *tunnel.Hub
	Policy                authz.Policy
	SessionUser           func(r *http.Request) (*session.UserSessionData, error)
	TokenAuth             func(ctx context.Context, rawToken string) (deviceID, userID string, err error)
	RateLimiter           *RateLimiter
	OAuthResolver         *pluginoauth.Resolver
	CheckProjectMCPServer func(ctx context.Context, userID, projectID, serverID string) error
	OnAudit               func(ctx context.Context, actorUserID, action, scopeKind, scopeID, outcome string, detail map[string]any)
	UIEnabled             bool
}

type apiError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeErrReq(w, status, code, msg, "")
}

func writeErrReq(w http.ResponseWriter, status int, code, msg, reqID string) {
	if reqID != "" {
		w.Header().Set("X-Request-ID", reqID)
	}
	writeJSON(w, status, apiError{
		Code:      code,
		Message:   SanitizeText(RedactSecrets(msg, nil), MaxErrorBytes),
		RequestID: reqID,
	})
}

func (s Service) requireUser(r *http.Request) (authz.Principal, error) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		return authz.Principal{}, authz.ErrUnauthenticated
	}
	if s.SessionUser == nil {
		return authz.Principal{}, authz.ErrUnauthenticated
	}
	sess, err := s.SessionUser(r)
	if err != nil || sess == nil || sess.UserID == "" {
		return authz.Principal{}, authz.ErrUnauthenticated
	}
	return authz.Principal{Kind: authz.BrowserPrincipal, UserID: sess.UserID}, nil
}

// requireMCPConsumer authenticates either a browser session (BrowserPrincipal)
// or a local MCP gateway bearer token (GatewayPrincipal, restricted to MCPRead
// and MCPCall by authz.Policy). If an Authorization header is present, only
// bearer auth is attempted so invalid/revoked tokens never fall back to cookies.
func (s Service) requireMCPConsumer(r *http.Request) (authz.Principal, error) {
	if authHdr := strings.TrimSpace(r.Header.Get("Authorization")); authHdr != "" {
		if s.TokenAuth == nil {
			return authz.Principal{}, authz.ErrUnauthenticated
		}
		parts := strings.Fields(authHdr)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return authz.Principal{}, authz.ErrUnauthenticated
		}
		deviceID, userID, err := s.TokenAuth(r.Context(), parts[1])
		if err != nil || userID == "" {
			return authz.Principal{}, authz.ErrUnauthenticated
		}
		return authz.Principal{Kind: authz.GatewayPrincipal, UserID: userID, ConnectorID: deviceID}, nil
	}
	return s.requireUser(r)
}

type APIToolView struct {
	Name                string                 `json:"name"`
	Description         string                 `json:"description,omitempty"`
	InputSchema         json.RawMessage        `json:"input_schema"`
	OutputSchema        json.RawMessage        `json:"output_schema,omitempty"`
	SchemaHash          string                 `json:"schema_hash"`
	SchemaVersion       int64                  `json:"schema_version"`
	Allowed             bool                   `json:"allowed"`
	RequireConfirmation bool                   `json:"require_confirmation"`
	MaxTimeoutMS        int                    `json:"max_timeout_ms,omitempty"`
	MaxOutputBytes      int                    `json:"max_output_bytes,omitempty"`
	ReadOnlyHint        bool                   `json:"read_only_hint,omitempty"`
	DestructiveHint     bool                   `json:"destructive_hint,omitempty"`
	AppOnly             bool                   `json:"app_only,omitempty"`
	UI                  *tunnel.MCPUIReference `json:"ui,omitempty"`
}

type APIServerView struct {
	ID              string                    `json:"id"`
	ConnectorID     string                    `json:"connector_id"`
	Name            string                    `json:"name"`
	Transport       string                    `json:"transport"`
	OwnerScope      string                    `json:"owner_scope,omitempty"`
	ProtocolVersion string                    `json:"protocol_version,omitempty"`
	Enabled         bool                      `json:"enabled"`
	Healthy         bool                      `json:"healthy"`
	Revision        string                    `json:"revision"`
	Auth            *tunnel.MCPAuthMetadata   `json:"auth,omitempty"`
	Tools           []APIToolView             `json:"tools"`
	Prompts         []tunnel.MCPPromptSummary `json:"prompts,omitempty"`
}

func (s Service) buildServerView(ctx context.Context, srv RegisteredServer, now time.Time) APIServerView {
	policies, _ := s.Store.ListToolPolicies(ctx, srv.ConnectorID)
	connHealthy := srv.Healthy && now.Before(srv.LeaseExpiresAt)
	if rec, err := s.Connectors.GetConnector(ctx, srv.ConnectorID); err == nil {
		connHealthy = connHealthy && rec.IsRoutable(now)
	}
	tools := make([]APIToolView, 0, len(srv.Tools))
	for _, t := range srv.Tools {
		if t.InternalOnly {
			continue
		}
		allowed := true
		reqConfirm := t.RequireConfirmation || t.DestructiveHint
		var maxTimeoutMS, maxOut int
		if pol, ok := policies[srv.ServerID+"/"+t.Name]; ok {
			allowed = pol.Allowed
			if pol.RequireConfirmation {
				reqConfirm = true
			}
			maxTimeoutMS = pol.MaxTimeoutMS
			maxOut = pol.MaxOutputBytes
		}
		inSchema := t.InputSchema
		if len(bytes.TrimSpace(inSchema)) == 0 {
			inSchema = json.RawMessage(`{"type":"object"}`)
		}
		tools = append(tools, APIToolView{
			Name:                SanitizeText(t.Name, MaxToolNameBytes),
			Description:         SanitizeText(RedactSecrets(t.Description, nil), MaxToolDescBytes),
			InputSchema:         inSchema,
			OutputSchema:        t.OutputSchema,
			SchemaHash:          t.SchemaHash,
			SchemaVersion:       t.SchemaVersion,
			Allowed:             allowed,
			RequireConfirmation: reqConfirm,
			MaxTimeoutMS:        maxTimeoutMS,
			MaxOutputBytes:      maxOut,
			ReadOnlyHint:        t.ReadOnlyHint,
			DestructiveHint:     t.DestructiveHint,
			AppOnly:             t.AppOnly,
			UI:                  s.uiReferenceForTool(ctx, srv.ConnectorID, srv.ServerID, t.Name),
		})
	}
	return APIServerView{
		ID:              SanitizeText(srv.ServerID, MaxServerNameBytes),
		ConnectorID:     srv.ConnectorID,
		Name:            SanitizeText(srv.Name, MaxServerNameBytes),
		Transport:       srv.Transport,
		OwnerScope:      srv.OwnerScope,
		ProtocolVersion: srv.ProtocolVersion,
		Enabled:         srv.Enabled,
		Healthy:         srv.Enabled && connHealthy,
		Revision:        fmt.Sprintf("%d", srv.CatalogRevision),
		Auth:            srv.Auth,
		Tools:           tools,
		Prompts:         srv.Prompts,
	}
}

// HandleListServers serves GET /v1/mcp/servers from the shared database registry.
func (s Service) HandleListServers(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireMCPConsumer(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	filterConn := strings.TrimSpace(r.URL.Query().Get("connector_id"))
	filterScope := strings.TrimSpace(r.URL.Query().Get("scope"))

	grantScopes := []string{"user:" + principal.UserID}
	if strings.HasPrefix(filterScope, "workspace:") {
		wsID := strings.TrimPrefix(filterScope, "workspace:")
		if wsID == "" || s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.WorkspaceScope, ScopeID: wsID}, authz.MCPRead) != nil {
			writeErr(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "workspace scope is not authorized")
			return
		}
		grantScopes = append(grantScopes, filterScope)
	}

	ownerServers, err := s.Store.ListOwnerServers(r.Context(), principal.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to load mcp servers")
		return
	}
	grantedServers, err := s.Store.ListGrantedServers(r.Context(), principal.UserID, grantScopes)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to load granted mcp servers")
		return
	}

	now := time.Now().UTC()
	items := []APIServerView{}
	for _, srv := range append(ownerServers, grantedServers...) {
		if filterConn != "" && srv.ConnectorID != filterConn {
			continue
		}
		if filterScope != "" && srv.OwnerScope != filterScope {
			continue
		}
		if err := s.Policy.Check(r.Context(), principal, authz.Resource{
			ScopeKind: authz.UserScope, ScopeID: srv.OwnerUserID, ConnectorID: srv.ConnectorID,
		}, authz.MCPRead); err != nil {
			continue
		}
		items = append(items, s.buildServerView(r.Context(), srv, now))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// HandleListServerTools serves GET /v1/mcp/servers/{serverId}/tools.
func (s Service) HandleListServerTools(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireMCPConsumer(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	serverID := strings.TrimSpace(mux.Vars(r)["serverId"])
	connectorID := strings.TrimSpace(r.URL.Query().Get("connector_id"))

	srv, err := s.resolveServer(r.Context(), principal, connectorID, serverID, authz.MCPRead)
	if err != nil {
		writeResolvedError(w, err, "")
		return
	}
	// If caller is not the owner, filter strictly to granted tools.
	if srv.OwnerUserID != principal.UserID {
		var allowedTools []RegisteredTool
		for _, t := range srv.Tools {
			g, _ := s.Store.FindActiveGrant(r.Context(), srv.ConnectorID, srv.ServerID, t.Name, "user:"+principal.UserID)
			if g != nil {
				allowedTools = append(allowedTools, t)
			}
		}
		if len(allowedTools) == 0 {
			writeErr(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "no active tool grants for this server")
			return
		}
		srv.Tools = allowedTools
	}
	view := s.buildServerView(r.Context(), srv, time.Now().UTC())
	writeJSON(w, http.StatusOK, map[string]any{
		"server_id":    view.ID,
		"connector_id": view.ConnectorID,
		"enabled":      view.Enabled,
		"healthy":      view.Healthy,
		"revision":     view.Revision,
		"items":        view.Tools,
	})
}

// HandleUpdateServer serves PATCH /v1/mcp/servers/{serverId} to enable/disable a registered server.
func (s Service) HandleUpdateServer(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireUser(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	serverID := strings.TrimSpace(mux.Vars(r)["serverId"])
	var req struct {
		ConnectorID string `json:"connector_id"`
		Enabled     *bool  `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil || req.Enabled == nil {
		writeErr(w, http.StatusBadRequest, tunnel.ErrCodeForbidden, "enabled boolean is required")
		return
	}
	srv, err := s.resolveServer(r.Context(), principal, strings.TrimSpace(req.ConnectorID), serverID, authz.MCPGrant)
	if err != nil {
		writeResolvedError(w, err, "")
		return
	}
	if srv.OwnerUserID != principal.UserID {
		writeErr(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "only the server owner may enable or disable it")
		return
	}
	ok, err := s.Store.SetServerEnabled(r.Context(), srv.ConnectorID, srv.ServerID, principal.UserID, *req.Enabled)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to update server")
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, tunnel.ErrCodeNotFound, "mcp server not found")
		return
	}
	srv.Enabled = *req.Enabled
	writeJSON(w, http.StatusOK, s.buildServerView(r.Context(), srv, time.Now().UTC()))
}

// HandleDeleteServer serves DELETE /v1/mcp/servers/{serverId}.
func (s Service) HandleDeleteServer(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireUser(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	serverID := strings.TrimSpace(mux.Vars(r)["serverId"])
	connectorID := strings.TrimSpace(r.URL.Query().Get("connector_id"))
	srv, err := s.resolveServer(r.Context(), principal, connectorID, serverID, authz.MCPGrant)
	if err != nil {
		writeResolvedError(w, err, "")
		return
	}
	if srv.OwnerUserID != principal.UserID {
		writeErr(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "only the server owner may delete it")
		return
	}
	ok, err := s.Store.DeleteServer(r.Context(), srv.ConnectorID, srv.ServerID, principal.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to delete server")
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, tunnel.ErrCodeNotFound, "mcp server not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleListGrants serves GET /v1/mcp/grants.
func (s Service) HandleListGrants(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireUser(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	grants, err := s.Store.ListGrantsByOwner(r.Context(), principal.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to list grants")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": grants})
}

// HandleGrantTool serves POST /v1/mcp/grants.
func (s Service) HandleGrantTool(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireUser(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	var req struct {
		ConnectorID         string     `json:"connector_id"`
		ServerID            string     `json:"server_id"`
		ToolName            string     `json:"tool_name"`
		Scope               string     `json:"scope"`
		RequireConfirmation bool       `json:"require_confirmation"`
		ExpiresAt           *time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, tunnel.ErrCodeForbidden, "invalid JSON body")
		return
	}
	req.ServerID = strings.TrimSpace(req.ServerID)
	req.ToolName = strings.TrimSpace(req.ToolName)
	req.Scope = strings.TrimSpace(req.Scope)
	if req.ServerID == "" || req.ToolName == "" || req.Scope == "" {
		writeErr(w, http.StatusBadRequest, tunnel.ErrCodeForbidden, "server_id, tool_name, and scope are required")
		return
	}
	if !strings.HasPrefix(req.Scope, "user:") && !strings.HasPrefix(req.Scope, "workspace:") && !strings.HasPrefix(req.Scope, "chat:") {
		writeErr(w, http.StatusBadRequest, tunnel.ErrCodeForbidden, "scope must start with user:, workspace:, or chat:")
		return
	}

	srv, tool, err := s.resolveServerAndTool(r.Context(), principal, req.ConnectorID, req.ServerID, req.ToolName, authz.MCPGrant)
	if err != nil {
		writeResolvedError(w, err, "")
		return
	}
	if srv.OwnerUserID != principal.UserID {
		writeErr(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "only the connector owner may grant tools")
		return
	}

	g, err := s.Store.CreateGrant(r.Context(), ToolGrant{
		ConnectorID:         srv.ConnectorID,
		OwnerUserID:         srv.OwnerUserID,
		ServerID:            srv.ServerID,
		ToolName:            tool.Name,
		Scope:               req.Scope,
		SchemaHash:          tool.SchemaHash,
		RequireConfirmation: req.RequireConfirmation || tool.RequireConfirmation,
		ExpiresAt:           req.ExpiresAt,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to create grant")
		return
	}
	if s.OnAudit != nil {
		s.OnAudit(r.Context(), principal.UserID, string(authz.MCPGrant), string(authz.UserScope), srv.OwnerUserID, "allowed", map[string]any{
			"grant_id": g.ID, "connector_id": srv.ConnectorID, "server_id": srv.ServerID, "tool_name": tool.Name, "scope": g.Scope,
		})
	}
	writeJSON(w, http.StatusCreated, g)
}

// HandleRevokeGrant serves DELETE /v1/mcp/grants/{grantId}.
func (s Service) HandleRevokeGrant(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireUser(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	grantID := strings.TrimSpace(mux.Vars(r)["grantId"])
	if grantID == "" {
		writeErr(w, http.StatusBadRequest, tunnel.ErrCodeNotFound, "grantId is required")
		return
	}
	ok, err := s.Store.RevokeGrant(r.Context(), grantID, principal.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to revoke grant")
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, tunnel.ErrCodeNotFound, "grant not found")
		return
	}
	if s.OnAudit != nil {
		s.OnAudit(r.Context(), principal.UserID, "mcp.grant.revoke", string(authz.UserScope), principal.UserID, "allowed", map[string]any{"grant_id": grantID})
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleSetToolPolicy serves PUT /v1/mcp/servers/{serverId}/tools/{toolName}/policy.
func (s Service) HandleSetToolPolicy(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireUser(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	vars := mux.Vars(r)
	serverID := strings.TrimSpace(vars["serverId"])
	toolName := strings.TrimSpace(vars["toolName"])

	var req struct {
		ConnectorID         string `json:"connector_id"`
		Allowed             bool   `json:"allowed"`
		RequireConfirmation bool   `json:"require_confirmation"`
		MaxTimeoutMS        int    `json:"max_timeout_ms"`
		MaxOutputBytes      int    `json:"max_output_bytes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, tunnel.ErrCodeForbidden, "invalid JSON body")
		return
	}
	srv, tool, err := s.resolveServerAndTool(r.Context(), principal, req.ConnectorID, serverID, toolName, authz.MCPGrant)
	if err != nil {
		writeResolvedError(w, err, "")
		return
	}
	if srv.OwnerUserID != principal.UserID {
		writeErr(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "only the connector owner may configure tool policy")
		return
	}
	if req.MaxTimeoutMS < 0 {
		req.MaxTimeoutMS = 0
	}
	if req.MaxTimeoutMS > int(MaxCallTimeout/time.Millisecond) {
		req.MaxTimeoutMS = int(MaxCallTimeout / time.Millisecond)
	}
	if req.MaxOutputBytes < 0 {
		req.MaxOutputBytes = 0
	}
	if req.MaxOutputBytes > HardMaxOutputBytes {
		req.MaxOutputBytes = HardMaxOutputBytes
	}

	pol := ToolPolicy{
		ConnectorID:         srv.ConnectorID,
		ServerID:            srv.ServerID,
		ToolName:            tool.Name,
		Allowed:             req.Allowed,
		RequireConfirmation: req.RequireConfirmation,
		MaxTimeoutMS:        req.MaxTimeoutMS,
		MaxOutputBytes:      req.MaxOutputBytes,
		UpdatedBy:           principal.UserID,
		UpdatedAt:           time.Now().UTC(),
	}
	if err := s.Store.UpsertToolPolicy(r.Context(), pol); err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to save tool policy")
		return
	}
	writeJSON(w, http.StatusOK, pol)
}

// HandleCreateApproval serves POST /v1/mcp/approvals.
func (s Service) HandleCreateApproval(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireUser(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	var req struct {
		ConnectorID string         `json:"connector_id"`
		ServerID    string         `json:"server_id"`
		ToolName    string         `json:"tool_name"`
		Arguments   map[string]any `json:"arguments"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, tunnel.ErrCodeForbidden, "invalid JSON body")
		return
	}
	srv, tool, err := s.resolveServerAndTool(r.Context(), principal, req.ConnectorID, strings.TrimSpace(req.ServerID), strings.TrimSpace(req.ToolName), authz.MCPCall)
	if err != nil {
		writeResolvedError(w, err, "")
		return
	}
	app, err := s.Store.CreateApproval(r.Context(), ToolApproval{
		UserID:        principal.UserID,
		ConnectorID:   srv.ConnectorID,
		ServerID:      srv.ServerID,
		ToolName:      tool.Name,
		SchemaHash:    tool.SchemaHash,
		ArgumentsHash: HashArguments(req.Arguments),
		ExpiresAt:     time.Now().UTC().Add(5 * time.Minute),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to create approval")
		return
	}
	writeJSON(w, http.StatusCreated, app)
}

// HandleListAudit serves GET /v1/mcp/audit returning metadata-only call audit records.
func (s Service) HandleListAudit(w http.ResponseWriter, r *http.Request) {
	principal, err := s.requireUser(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required")
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	items, err := s.Store.ListCallAudit(r.Context(), principal.UserID, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to load mcp audit")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// HandleCallTool serves POST /v1/mcp/servers/{serverId}/tools/{toolName}/call.
func (s Service) HandleCallTool(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	sensitive := isSensitiveCall(r.Context())

	if sensitive {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	reqID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
	if reqID == "" {
		reqID = uuid.NewString()
	}
	w.Header().Set("X-Request-ID", reqID)

	principal, err := s.requireMCPConsumer(r)
	if err != nil {
		writeErrReq(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required", reqID)
		return
	}
	vars := mux.Vars(r)
	serverID := strings.TrimSpace(vars["serverId"])
	toolName := strings.TrimSpace(vars["toolName"])

	var req struct {
		ConnectorID        string         `json:"connector_id,omitempty"`
		Arguments          map[string]any `json:"arguments"`
		ApprovalID         string         `json:"approval_id,omitempty"`
		ExpectedSchemaHash string         `json:"expected_schema_hash,omitempty"`
		TimeoutMS          int64          `json:"timeout_ms,omitempty"`
		ChatID             string         `json:"chat_id,omitempty"`
		WorkspaceID        string         `json:"workspace_id,omitempty"`
		ProjectID          string         `json:"project_id,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(&req); err != nil {
		writeErrReq(w, http.StatusBadRequest, tunnel.ErrCodeForbidden, "invalid JSON body", reqID)
		return
	}
	if req.ConnectorID == "" {
		req.ConnectorID = strings.TrimSpace(r.URL.Query().Get("connector_id"))
	}
	if req.ProjectID == "" {
		req.ProjectID = strings.TrimSpace(r.URL.Query().Get("project_id"))
	}

	recordAudit := func(connectorID, scope, outcome, errCode string) {
		durMS := time.Since(startedAt).Milliseconds()
		_ = s.Store.RecordCallAudit(r.Context(), CallAuditRecord{
			RequestID:   reqID,
			ActorUserID: principal.UserID,
			ConnectorID: connectorID,
			ServerID:    serverID,
			ToolName:    toolName,
			Scope:       scope,
			Origin:      callOrigin(r.Context()),
			Outcome:     outcome,
			ErrorCode:   errCode,
			DurationMS:  durMS,
			CreatedAt:   time.Now().UTC(),
		})
		if s.OnAudit != nil {
			s.OnAudit(r.Context(), principal.UserID, string(authz.MCPCall), string(authz.UserScope), principal.UserID, outcome, map[string]any{
				"request_id":   reqID,
				"connector_id": connectorID,
				"server_id":    serverID,
				"tool_name":    toolName,
				"error_code":   errCode,
				"duration_ms":  durMS,
				"origin":       callOrigin(r.Context()),
			})
		}
	}

	if req.ProjectID != "" && s.CheckProjectMCPServer != nil {
		if perr := s.CheckProjectMCPServer(r.Context(), principal.UserID, req.ProjectID, serverID); perr != nil {
			recordAudit(req.ConnectorID, "project", "denied", tunnel.ErrCodeForbidden)
			writeErrReq(w, http.StatusForbidden, tunnel.ErrCodeForbidden, perr.Error(), reqID)
			return
		}
	}

	srv, tool, err := s.resolveServerAndTool(r.Context(), principal, req.ConnectorID, serverID, toolName, authz.MCPCall)
	if err != nil {
		code := tunnel.ErrCodeToolUnavailable
		if te, ok := err.(*tunnel.TunnelError); ok {
			code = te.Code
		}
		recordAudit(req.ConnectorID, "user:"+principal.UserID, "denied", code)
		writeResolvedError(w, err, reqID)
		return
	}
	if sensitive &&
		(!tool.ReadOnlyHint ||
			tool.DestructiveHint ||
			tool.RequireConfirmation) {

		recordAudit(
			srv.ConnectorID,
			srv.OwnerScope,
			"denied",
			tunnel.ErrCodeForbidden,
		)

		writeErrReq(
			w,
			http.StatusForbidden,
			tunnel.ErrCodeForbidden,
			"sensitive execution requires a read-only tool",
			reqID,
		)
		return
	}
	// Rate limit per user + connector + server + tool.
	if s.RateLimiter != nil {
		rlKey := principal.UserID + "|" + srv.ConnectorID + "|" + srv.ServerID + "|" + tool.Name
		if ok, retryAfter := s.RateLimiter.Allow(rlKey, time.Now()); !ok {
			w.Header().Set(
				"Retry-After",
				strconv.Itoa(max(1, int(math.Ceil(retryAfter.Seconds())))),
			)
			recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", "rate_limited")
			writeErrReq(w, http.StatusTooManyRequests, "rate_limited", "tool call rate limit exceeded", reqID)
			return
		}
	}

	if !srv.Enabled {
		recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeForbidden)
		writeErrReq(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "mcp server is disabled", reqID)
		return
	}

	// Verify connector is online and server lease is active.
	connRec, err := s.Connectors.GetConnector(r.Context(), srv.ConnectorID)
	now := time.Now().UTC()
	if err != nil || !connRec.IsRoutable(now) || !srv.Healthy || !now.Before(srv.LeaseExpiresAt) {
		recordAudit(srv.ConnectorID, srv.OwnerScope, "error", tunnel.ErrCodeConnectorOffline)
		writeErrReq(w, http.StatusServiceUnavailable, tunnel.ErrCodeConnectorOffline, "mcp server or connector is offline", reqID)
		return
	}

	// Check per-tool policy (allowlist, confirmation, timeout/output limits).
	pol, err := s.Store.GetToolPolicy(r.Context(), srv.ConnectorID, srv.ServerID, tool.Name)
	if err != nil {
		writeErrReq(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to check tool policy", reqID)
		return
	}
	if pol != nil && !pol.Allowed {
		recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeForbidden)
		writeErrReq(w, http.StatusForbidden, tunnel.ErrCodeForbidden, fmt.Sprintf("tool %q is disabled by policy", tool.Name), reqID)
		return
	}

	// Check active grant for non-owner callers (or explicit scope grants).
	scopes := []string{"user:" + principal.UserID}
	if req.ChatID != "" {
		scopes = append(scopes, "chat:"+strings.TrimSpace(req.ChatID))
	}
	if req.WorkspaceID != "" {
		scopes = append(scopes, "workspace:"+strings.TrimSpace(req.WorkspaceID))
	}
	grant, err := s.Store.FindActiveGrant(r.Context(), srv.ConnectorID, srv.ServerID, tool.Name, scopes...)
	if err != nil {
		writeErrReq(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to check tool grant", reqID)
		return
	}
	if srv.OwnerUserID != principal.UserID && grant == nil {
		recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeForbidden)
		writeErrReq(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "explicit active tool grant required", reqID)
		return
	}

	// Enforce schema hash stability.
	if req.ExpectedSchemaHash != "" && req.ExpectedSchemaHash != tool.SchemaHash {
		recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeSchemaChanged)
		writeErrReq(w, http.StatusConflict, tunnel.ErrCodeSchemaChanged, fmt.Sprintf("tool %q schema changed; refresh catalog and re-approve", tool.Name), reqID)
		return
	}
	if grant != nil && grant.SchemaHash != "" && grant.SchemaHash != tool.SchemaHash {
		recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeSchemaChanged)
		writeErrReq(w, http.StatusConflict, tunnel.ErrCodeSchemaChanged, fmt.Sprintf("tool %q schema changed since grant was issued", tool.Name), reqID)
		return
	}

	// Validate arguments against the tool's JSON Schema BEFORE invoking the connector.
	if err := ValidateArguments(tool.InputSchema, req.Arguments); err != nil {
		recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", "invalid_arguments")
		writeErrReq(w, http.StatusBadRequest, "invalid_arguments", err.Error(), reqID)
		return
	}

	// Check Idempotency-Key BEFORE consuming approval or invoking the tool.
	idemKey := ""

	if !sensitive {
		idemKey = strings.TrimSpace(
			r.Header.Get("Idempotency-Key"),
		)
	}

	argsHash := HashArguments(req.Arguments)
	if idemKey != "" {
		if len(idemKey) > 128 {
			writeErrReq(w, http.StatusBadRequest, "invalid_arguments", "Idempotency-Key exceeds 128 characters", reqID)
			return
		}
		if prev, err := s.Store.GetIdempotency(r.Context(), principal.UserID, srv.ConnectorID, srv.ServerID, tool.Name, idemKey); err == nil && prev != nil {
			if prev.ArgumentsHash != argsHash {
				recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", "idempotency_conflict")
				writeErrReq(w, http.StatusConflict, "idempotency_conflict", "Idempotency-Key was already used with different arguments", reqID)
				return
			}
			w.Header().Set("X-Idempotent-Replay", "true")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(prev.StatusCode)
			_, _ = w.Write(prev.ResponseJSON)
			recordAudit(srv.ConnectorID, srv.OwnerScope, "replayed", "")
			return
		}
	}

	// Enforce confirmation for write/side-effectful tools.
	requireConfirm := tool.RequireConfirmation || tool.DestructiveHint || (pol != nil && pol.RequireConfirmation) || (grant != nil && grant.RequireConfirmation)
	if sensitive && requireConfirm {
		recordAudit(
			srv.ConnectorID,
			srv.OwnerScope,
			"denied",
			tunnel.ErrCodeApprovalRequired,
		)

		writeErrReq(
			w,
			http.StatusForbidden,
			tunnel.ErrCodeApprovalRequired,
			"sensitive execution cannot consume approvals",
			reqID,
		)
		return
	}
	if requireConfirm {
		if strings.TrimSpace(req.ApprovalID) == "" {
			recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeApprovalRequired)
			writeErrReq(w, http.StatusConflict, tunnel.ErrCodeApprovalRequired, fmt.Sprintf("tool %q requires explicit user approval", tool.Name), reqID)
			return
		}
		ok, err := s.Store.ConsumeApproval(r.Context(), req.ApprovalID, principal.UserID, srv.ConnectorID, srv.ServerID, tool.Name, tool.SchemaHash, argsHash)
		if err != nil {
			writeErrReq(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to verify approval", reqID)
			return
		}
		if !ok {
			recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeApprovalRequired)
			writeErrReq(w, http.StatusConflict, tunnel.ErrCodeApprovalRequired, "invalid, expired, or mismatched approval_id", reqID)
			return
		}
	}

	// Apply per-tool timeout and output limits.
	timeout := DefaultCallTimeout
	if pol != nil && pol.MaxTimeoutMS > 0 {
		polDur := time.Duration(pol.MaxTimeoutMS) * time.Millisecond
		if polDur < timeout {
			timeout = polDur
		}
	}
	if req.TimeoutMS > 0 {
		reqDur := time.Duration(req.TimeoutMS) * time.Millisecond
		if reqDur < timeout {
			timeout = reqDur
		}
	}
	maxOutput := HardMaxOutputBytes

	if sensitive {
		maxOutput = min(maxOutput, 16<<10)
	}
	if pol != nil && pol.MaxOutputBytes > 0 && pol.MaxOutputBytes < maxOutput {
		maxOutput = pol.MaxOutputBytes
	}

	// Resolve per-caller or owner OAuth2 credentials if advertised by the server.
	var callAuth *CallAuth
	if srv.Auth != nil && srv.Auth.Type == "oauth2" {
		intKey := strings.TrimSpace(srv.Auth.Provider)
		if intKey == "" {
			intKey = srv.ServerID
		}
		if strings.TrimSpace(srv.Auth.CredentialKey) != "" {
			intKey = srv.Auth.CredentialKey
		}
		switch srv.Auth.CredentialScope {
		case "caller":
			if s.OAuthResolver == nil {
				recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeAuthRequired)
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"code":            tunnel.ErrCodeAuthRequired,
					"message":         fmt.Sprintf("OAuth2 login required for %q", intKey),
					"integration_key": intKey,
					"provider":        srv.Auth.Provider,
					"connector_id":    srv.ConnectorID,
					"server_id":       srv.ServerID,
					"request_id":      reqID,
				})
				return
			}
			cred, oerr := s.OAuthResolver.ResolveValidToken(r.Context(), principal.UserID, intKey)
			if oerr != nil {
				if errors.Is(oerr, datastore.ErrConnectorOffline) {
					recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeConnectorOffline)
					writeErrReq(w, http.StatusServiceUnavailable, tunnel.ErrCodeConnectorOffline, "your local `lma data` connector is offline; start `lma data connect` to use your saved OAuth2 credentials", reqID)
					return
				}
				recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeAuthRequired)
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"code":            tunnel.ErrCodeAuthRequired,
					"message":         fmt.Sprintf("OAuth2 login required for %q", intKey),
					"integration_key": intKey,
					"provider":        srv.Auth.Provider,
					"connector_id":    srv.ConnectorID,
					"server_id":       srv.ServerID,
					"request_id":      reqID,
				})
				return
			}
			if !oauthOriginMatches(cred.ResourceURL, srv.Auth.ResourceURL) {
				recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeAuthRequired)
				writeErrReq(w, http.StatusUnauthorized, tunnel.ErrCodeAuthRequired, "OAuth credential is not bound to this integration origin; reconnect it", reqID)
				return
			}
			if terr := pluginoauth.CheckConnectorTrust(cred, principal.UserID, srv.OwnerUserID, srv.ConnectorID); terr != nil {
				recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeTrustRequired)
				writeJSON(w, http.StatusForbidden, map[string]any{
					"code":            tunnel.ErrCodeTrustRequired,
					"message":         fmt.Sprintf("explicit consent required before forwarding your %q OAuth2 token to shared connector %s", intKey, srv.ConnectorID),
					"integration_key": intKey,
					"connector_id":    srv.ConnectorID,
					"server_id":       srv.ServerID,
					"request_id":      reqID,
				})
				return
			}
			callAuth = &CallAuth{AccessToken: cred.AccessToken, TokenType: cred.TokenType}
		default: // "owner"
			if s.OAuthResolver == nil {
				recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeAuthRequired)
				writeErrReq(w, http.StatusUnauthorized, tunnel.ErrCodeAuthRequired, "owner OAuth2 credential required for this integration", reqID)
				return
			}
			cred, oerr := s.OAuthResolver.ResolveValidToken(r.Context(), srv.OwnerUserID, intKey)
			if errors.Is(oerr, datastore.ErrConnectorOffline) {
				recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeConnectorOffline)
				writeErrReq(w, http.StatusServiceUnavailable, tunnel.ErrCodeConnectorOffline, "owner credential storage is offline", reqID)
				return
			}
			if oerr != nil || strings.TrimSpace(cred.AccessToken) == "" {
				recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeAuthRequired)
				writeJSON(w, http.StatusUnauthorized, map[string]any{"code": tunnel.ErrCodeAuthRequired, "message": "owner OAuth2 credential required for this integration", "integration_key": intKey, "provider": srv.Auth.Provider, "connector_id": srv.ConnectorID, "server_id": srv.ServerID, "request_id": reqID})
				return
			}
			if !oauthOriginMatches(cred.ResourceURL, srv.Auth.ResourceURL) {
				recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", tunnel.ErrCodeAuthRequired)
				writeErrReq(w, http.StatusUnauthorized, tunnel.ErrCodeAuthRequired, "owner OAuth credential is not bound to this integration origin", reqID)
				return
			}
			callAuth = &CallAuth{AccessToken: cred.AccessToken, TokenType: cred.TokenType}
		}
	}
	if srv.Auth != nil && (srv.Auth.Type == "api_key" || srv.Auth.Type == "bearer" || srv.Auth.Type == "basic") {
		var credErr error
		callAuth, credErr = s.resolveStaticCallAuth(r.Context(), srv.Auth, principal.UserID, srv.OwnerUserID, srv.ConnectorID, req.ProjectID)
		if credErr != nil {
			status, code, message := http.StatusUnauthorized, tunnel.ErrCodeAuthRequired, "plugin credential required for this integration"
			if errors.Is(credErr, datastore.ErrConnectorOffline) {
				status, code, message = http.StatusServiceUnavailable, tunnel.ErrCodeConnectorOffline, "credential storage is offline"
			}
			if errors.Is(credErr, pluginoauth.ErrTrustRequired) {
				status, code, message = http.StatusForbidden, tunnel.ErrCodeTrustRequired, "explicit consent required before forwarding this credential to a shared connector"
			}
			recordAudit(srv.ConnectorID, srv.OwnerScope, "denied", code)
			writeErrReq(w, status, code, message, reqID)
			return
		}
	}

	callCtx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	wireBody, err := json.Marshal(CallRequest{
		ServerID:           srv.ServerID,
		ToolName:           tool.Name,
		Arguments:          req.Arguments,
		ExpectedSchemaHash: tool.SchemaHash,
		Auth:               callAuth,
		Sensitive:          isSensitiveCall(r.Context()),
	})
	if err != nil {
		writeErrReq(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to encode MCP call", reqID)
		return
	}
	requiredSensitiveVersion := 0

	if isSensitiveCall(r.Context()) {
		requiredSensitiveVersion =
			tunnel.SensitiveExecutionVersion
	}
	var outBuf bytes.Buffer
	err = s.Hub.RouteStream(
		callCtx,
		tunnel.RouteRequest{
			ConnectorID: srv.ConnectorID,
			Actor:       principal,
			Action:      authz.MCPCall,
			StreamType:  tunnel.StreamMCPCall,
			Envelope: tunnel.StreamEnvelope{
				RequiredSensitiveExecutionVersion: requiredSensitiveVersion,
				RequestID:                         reqID,
				Service:                           "mcp",
				TargetID:                          srv.ServerID + "/" + tool.Name,
				Method:                            "tools/call",
				ContentType:                       "application/json",
				Deadline:                          time.Now().UTC().Add(timeout),
				MaxPayloadBytes:                   int64(maxOutput),
			},
			Body: wireBody,
		},
		nil,
		func(chunk []byte) error {
			if outBuf.Len()+len(chunk) > maxOutput {
				return &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: fmt.Sprintf("tool response exceeded %d byte limit", maxOutput)}
			}
			outBuf.Write(chunk)
			return nil
		},
	)
	if err != nil {
		outcome := "error"
		code := tunnel.ErrCodeUpstreamError
		var te *tunnel.TunnelError
		if errors.As(err, &te) {
			code = te.Code
			if code == tunnel.ErrCodeDeadlineExceeded {
				outcome = "timeout"
			} else if code == tunnel.ErrCodeCancelled {
				outcome = "cancelled"
			}
		}
		recordAudit(srv.ConnectorID, srv.OwnerScope, outcome, code)

		if sensitive {
			writeErrReq(
				w,
				http.StatusBadGateway,
				tunnel.ErrCodeUpstreamError,
				"sensitive tool execution failed",
				reqID,
			)
			return
		}

		writeResolvedError(w, err, reqID)
		return
	}

	var callResp CallResponse
	if err := json.Unmarshal(outBuf.Bytes(), &callResp); err != nil {
		recordAudit(srv.ConnectorID, srv.OwnerScope, "error", tunnel.ErrCodeUpstreamError)
		writeErrReq(w, http.StatusBadGateway, tunnel.ErrCodeUpstreamError, "invalid response from MCP connector", reqID)
		return
	}
	if sensitive {
		if callResp.Truncated ||
			callResp.Result.IsError ||
			callResp.Result.StructuredContent == nil {

			recordAudit(
				srv.ConnectorID,
				srv.OwnerScope,
				"error",
				tunnel.ErrCodeUpstreamError,
			)

			writeErrReq(
				w,
				http.StatusBadGateway,
				tunnel.ErrCodeUpstreamError,
				"invalid sensitive tool result",
				reqID,
			)
			return
		}

		// Retain only structured output. Discard duplicate
		// text content and original HTTP response bodies.
		callResp.Result = CallToolResult{
			StructuredContent: callResp.Result.StructuredContent,
		}

		callResp.RawResponse = ""
	}
	respObj := map[string]any{
		"request_id":       reqID,
		"server_id":        callResp.ServerID,
		"tool_name":        callResp.ToolName,
		"connector_id":     srv.ConnectorID,
		"catalog_revision": callResp.CatalogRevision,
		"schema_hash":      callResp.SchemaHash,
		"result":           callResp.Result,
	}
	if callResp.RawResponse != "" {
		respObj["raw_response"] = callResp.RawResponse
	}

	if callResp.Truncated {
		respObj["truncated"] = true
	}
	respBytes, err := json.Marshal(respObj)
	if err != nil {
		recordAudit(
			srv.ConnectorID,
			srv.OwnerScope,
			"error",
			tunnel.ErrCodeUpstreamError,
		)
		writeErrReq(
			w,
			http.StatusBadGateway,
			tunnel.ErrCodeUpstreamError,
			"failed to encode MCP response",
			reqID,
		)
		return
	}
	if !sensitive && idemKey != "" {
		_ = s.Store.SaveIdempotency(r.Context(), principal.UserID, srv.ConnectorID, srv.ServerID, tool.Name, idemKey, IdempotencyRecord{
			ArgumentsHash: argsHash,
			RequestID:     reqID,
			StatusCode:    http.StatusOK,
			ResponseJSON:  respBytes,
		}, 10*time.Minute)
	}
	recordAudit(srv.ConnectorID, srv.OwnerScope, "allowed", "")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
}

// HandleGetPrompt serves POST /v1/mcp/servers/{serverId}/prompts/{promptName}
// and resolves an MCP server's prompt template (prompts/get) over the connector tunnel.
func (s Service) HandleGetPrompt(w http.ResponseWriter, r *http.Request) {
	reqID := uuid.NewString()
	principal, err := s.requireMCPConsumer(r)
	if err != nil {
		writeErrReq(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required", reqID)
		return
	}
	vars := mux.Vars(r)
	serverID := strings.TrimSpace(vars["serverId"])
	promptName := strings.TrimSpace(vars["promptName"])
	if serverID == "" || promptName == "" {
		writeErrReq(w, http.StatusBadRequest, "invalid_request", "serverId and promptName are required", reqID)
		return
	}

	var req struct {
		ConnectorID string            `json:"connector_id"`
		Arguments   map[string]string `json:"arguments"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req)
	}
	if strings.TrimSpace(req.ConnectorID) == "" {
		req.ConnectorID = strings.TrimSpace(r.URL.Query().Get("connector_id"))
	}

	srv, err := s.resolveServer(r.Context(), principal, req.ConnectorID, serverID, authz.MCPRead)
	if err != nil {
		writeResolvedError(w, err, reqID)
		return
	}

	timeout := DefaultCallTimeout
	callCtx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	wireBody, err := json.Marshal(PromptGetRequest{
		ServerID:   srv.ServerID,
		PromptName: promptName,
		Arguments:  req.Arguments,
	})
	if err != nil {
		writeErrReq(w, http.StatusInternalServerError, tunnel.ErrCodeUpstreamError, "failed to encode MCP prompt request", reqID)
		return
	}

	var outBuf bytes.Buffer
	err = s.Hub.RouteStream(
		callCtx,
		tunnel.RouteRequest{
			ConnectorID: srv.ConnectorID,
			Actor:       principal,
			Action:      authz.MCPRead,
			StreamType:  tunnel.StreamMCPCall,
			Envelope: tunnel.StreamEnvelope{
				RequestID:       reqID,
				Service:         "mcp",
				TargetID:        srv.ServerID + "/" + promptName,
				Method:          "prompts/get",
				ContentType:     "application/json",
				Deadline:        time.Now().UTC().Add(timeout),
				MaxPayloadBytes: int64(HardMaxOutputBytes),
			},
			Body: wireBody,
		},
		nil,
		func(chunk []byte) error {
			if outBuf.Len()+len(chunk) > HardMaxOutputBytes {
				return &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "prompt response exceeded size limit"}
			}
			outBuf.Write(chunk)
			return nil
		},
	)
	if err != nil {
		writeResolvedError(w, err, reqID)
		return
	}

	var promptResp PromptGetResponse
	if err := json.Unmarshal(outBuf.Bytes(), &promptResp); err != nil {
		writeErrReq(w, http.StatusBadGateway, tunnel.ErrCodeUpstreamError, "invalid prompt response from MCP connector", reqID)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"request_id":   reqID,
		"server_id":    promptResp.ServerID,
		"prompt_name":  promptResp.PromptName,
		"connector_id": srv.ConnectorID,
		"result":       promptResp.Result,
	})
}

func (s Service) resolveServer(
	ctx context.Context,
	principal authz.Principal,
	connectorID, serverID string,
	action authz.Action,
) (RegisteredServer, error) {
	if connectorID != "" {
		srv, err := s.Store.GetServer(ctx, connectorID, serverID)
		if err != nil {
			return RegisteredServer{}, err
		}
		if srv == nil {
			return RegisteredServer{}, &tunnel.TunnelError{Code: tunnel.ErrCodeToolUnavailable, Message: fmt.Sprintf("mcp server %q not found", SanitizeText(serverID, 64))}
		}
		if err := s.Policy.Check(ctx, principal, authz.Resource{
			ScopeKind: authz.UserScope, ScopeID: srv.OwnerUserID, ConnectorID: srv.ConnectorID,
		}, action); err != nil {
			return RegisteredServer{}, &tunnel.TunnelError{Code: tunnel.ErrCodeForbidden, Message: "forbidden"}
		}
		tools, err := s.Store.ListServerTools(ctx, srv.ConnectorID, srv.ServerID)
		if err != nil {
			return RegisteredServer{}, err
		}
		srv.Tools = tools
		return *srv, nil
	}

	ownerServers, err := s.Store.ListOwnerServers(ctx, principal.UserID)
	if err != nil {
		return RegisteredServer{}, err
	}
	for _, srv := range ownerServers {
		if srv.ServerID == serverID {
			return srv, nil
		}
	}
	grantedServers, err := s.Store.ListGrantedServers(ctx, principal.UserID, []string{"user:" + principal.UserID})
	if err != nil {
		return RegisteredServer{}, err
	}
	for _, srv := range grantedServers {
		if srv.ServerID == serverID {
			return srv, nil
		}
	}
	return RegisteredServer{}, &tunnel.TunnelError{Code: tunnel.ErrCodeToolUnavailable, Message: fmt.Sprintf("mcp server %q not found", SanitizeText(serverID, 64))}
}

func (s Service) resolveServerAndTool(
	ctx context.Context,
	principal authz.Principal,
	connectorID, serverID, toolName string,
	action authz.Action,
) (RegisteredServer, RegisteredTool, error) {
	srv, err := s.resolveServer(ctx, principal, connectorID, serverID, action)
	if err != nil {
		return RegisteredServer{}, RegisteredTool{}, err
	}
	for _, t := range srv.Tools {
		if t.Name != toolName {
			continue
		}

		if err := authorizeToolVisibility(
			ctx, t.InternalOnly,
		); err != nil {
			return RegisteredServer{}, RegisteredTool{}, err
		}
		if isSensitiveCall(ctx) {
			conn, err := s.Connectors.GetConnector(
				ctx,
				connectorID,
			)

			if err != nil ||
				!conn.Capabilities.MCP.SupportsSensitiveExecution() {
				return RegisteredServer{},
					RegisteredTool{},
					&tunnel.TunnelError{
						Code: tunnel.ErrCodeForbidden,
						Message: "connector does not support " +
							"the required sensitive execution protocol",
					}
			}
		}
		return srv, t, nil
	}
	return RegisteredServer{}, RegisteredTool{}, &tunnel.TunnelError{
		Code:    tunnel.ErrCodeToolUnavailable,
		Message: fmt.Sprintf("tool %q is not available on mcp server %q", SanitizeText(toolName, 64), srv.ServerID),
	}
}

func writeResolvedError(w http.ResponseWriter, err error, reqID string) {
	var te *tunnel.TunnelError
	if errors.As(err, &te) {
		switch te.Code {
		case tunnel.ErrCodeUnauthenticated, tunnel.ErrCodeAuthRequired:
			writeErrReq(w, http.StatusUnauthorized, te.Code, te.Message, reqID)
		case tunnel.ErrCodeForbidden, tunnel.ErrCodeTrustRequired:
			writeErrReq(w, http.StatusForbidden, te.Code, te.Message, reqID)
		case tunnel.ErrCodeNotFound, tunnel.ErrCodeToolUnavailable:
			writeErrReq(w, http.StatusNotFound, te.Code, te.Message, reqID)
		case tunnel.ErrCodeSchemaChanged, tunnel.ErrCodeApprovalRequired:
			writeErrReq(w, http.StatusConflict, te.Code, te.Message, reqID)
		case tunnel.ErrCodeConnectorOffline, tunnel.ErrCodeConnectionLost:
			writeErrReq(w, http.StatusServiceUnavailable, te.Code, te.Message, reqID)
		case tunnel.ErrCodeConnectorBusy:
			writeErrReq(w, http.StatusTooManyRequests, te.Code, te.Message, reqID)
		case tunnel.ErrCodeDeadlineExceeded:
			writeErrReq(w, http.StatusGatewayTimeout, te.Code, te.Message, reqID)
		case tunnel.ErrCodeCancelled:
			writeErrReq(w, 499, te.Code, te.Message, reqID)
		default:
			writeErrReq(w, http.StatusBadGateway, te.Code, te.Message, reqID)
		}
		return
	}
	writeErrReq(w, http.StatusBadGateway, tunnel.ErrCodeUpstreamError, err.Error(), reqID)
}

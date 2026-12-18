package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/pluginoauth"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

const maxUIResourceResponseBytes = 600 << 10

func (s Service) uiReferenceForTool(ctx context.Context, connectorID, serverID, toolName string) *tunnel.MCPUIReference {
	if !s.UIEnabled {
		return nil
	}
	rec, err := s.Connectors.GetConnector(ctx, connectorID)
	if err != nil || rec.Capabilities.MCP == nil || !rec.IsRoutable(time.Now().UTC()) {
		return nil
	}
	for _, server := range rec.Capabilities.MCP.Servers {
		if server.ID != serverID || !server.Healthy {
			continue
		}
		for _, tool := range server.Tools {
			if tool.Name == toolName && !tool.InternalOnly {
				return tool.UI
			}
		}
	}
	return nil
}

func (s Service) uiResourceAuth(ctx context.Context, principal authz.Principal, srv RegisteredServer, projectID string) (*CallAuth, error) {
	if srv.Auth == nil || srv.Auth.Type == "none" {
		return nil, nil
	}
	if srv.Auth.Type == "api_key" || srv.Auth.Type == "bearer" || srv.Auth.Type == "basic" {
		return s.resolveStaticCallAuth(ctx, srv.Auth, principal.UserID, srv.OwnerUserID, srv.ConnectorID, projectID)
	}
	if srv.Auth.Type != "oauth2" || s.OAuthResolver == nil {
		return nil, &tunnel.TunnelError{Code: tunnel.ErrCodeAuthRequired, Message: "MCP UI credential unavailable"}
	}
	key := srv.Auth.CredentialKey
	if key == "" {
		key = srv.Auth.Provider
	}
	if key == "" {
		key = srv.ServerID
	}
	ownerID := srv.OwnerUserID
	if srv.Auth.CredentialScope == "caller" {
		ownerID = principal.UserID
	}
	cred, err := s.OAuthResolver.ResolveValidToken(ctx, ownerID, key)
	if err != nil || cred.AccessToken == "" {
		if errors.Is(err, datastore.ErrConnectorOffline) {
			return nil, &tunnel.TunnelError{Code: tunnel.ErrCodeConnectorOffline, Message: "credential storage offline"}
		}
		return nil, &tunnel.TunnelError{Code: tunnel.ErrCodeAuthRequired, Message: "MCP UI credential unavailable"}
	}
	if !oauthOriginMatches(cred.ResourceURL, srv.Auth.ResourceURL) {
		return nil, &tunnel.TunnelError{Code: tunnel.ErrCodeAuthRequired, Message: "MCP UI credential origin mismatch"}
	}
	if srv.Auth.CredentialScope == "caller" {
		if err := pluginoauth.CheckConnectorTrust(cred, principal.UserID, srv.OwnerUserID, srv.ConnectorID); err != nil {
			return nil, &tunnel.TunnelError{Code: tunnel.ErrCodeTrustRequired, Message: "connector consent required"}
		}
	}
	return &CallAuth{AccessToken: cred.AccessToken, TokenType: cred.TokenType}, nil
}

// HandleReadToolUI returns only the UI resource advertised by an authorized tool.
// Arbitrary resource URIs are never accepted from the browser.
func (s Service) HandleReadToolUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	requestID := uuid.NewString()
	w.Header().Set("X-Request-ID", requestID)
	if !s.UIEnabled {
		writeErrReq(w, http.StatusNotFound, tunnel.ErrCodeToolUnavailable, "MCP UI disabled", requestID)
		return
	}
	principal, err := s.requireMCPConsumer(r)
	if err != nil {
		writeErrReq(w, http.StatusUnauthorized, tunnel.ErrCodeUnauthenticated, "authentication required", requestID)
		return
	}
	vars := mux.Vars(r)
	serverID, toolName := strings.TrimSpace(vars["serverId"]), strings.TrimSpace(vars["toolName"])
	var req struct {
		ConnectorID string `json:"connector_id"`
		ProjectID   string `json:"project_id"`
		Format      string `json:"format"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		writeErrReq(w, http.StatusBadRequest, tunnel.ErrCodeForbidden, "invalid JSON body", requestID)
		return
	}
	if req.ProjectID != "" && s.CheckProjectMCPServer != nil {
		if s.CheckProjectMCPServer(r.Context(), principal.UserID, req.ProjectID, serverID) != nil {
			writeErrReq(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "server unavailable in project", requestID)
			return
		}
	}
	srv, tool, err := s.resolveServerAndTool(r.Context(), principal, req.ConnectorID, serverID, toolName, authz.MCPRead)
	if err != nil {
		writeResolvedError(w, err, requestID)
		return
	}
	if policy, err := s.Store.GetToolPolicy(r.Context(), srv.ConnectorID, srv.ServerID, tool.Name); err != nil || (policy != nil && !policy.Allowed) {
		writeErrReq(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "tool is disabled", requestID)
		return
	}
	if srv.OwnerUserID != principal.UserID {
		grant, _ := s.Store.FindActiveGrant(r.Context(), srv.ConnectorID, srv.ServerID, tool.Name, "user:"+principal.UserID)
		if grant == nil {
			writeErrReq(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "tool not granted", requestID)
			return
		}
	}
	ui := s.uiReferenceForTool(r.Context(), srv.ConnectorID, srv.ServerID, tool.Name)
	if ui == nil || (req.Format == "app" && ui.AppResourceURI == "") || (req.Format == "a2ui" && ui.A2UIResourceURI == "") || (req.Format != "app" && req.Format != "a2ui") {
		writeErrReq(w, http.StatusNotFound, tunnel.ErrCodeToolUnavailable, "UI resource unavailable", requestID)
		return
	}
	auth, err := s.uiResourceAuth(r.Context(), principal, srv, req.ProjectID)
	if err != nil {
		writeResolvedError(w, err, requestID)
		return
	}
	body, _ := json.Marshal(UIResourceRequest{ServerID: srv.ServerID, ToolName: tool.Name, Format: req.Format, Auth: auth})
	ctx, cancel := context.WithTimeout(r.Context(), DefaultCallTimeout)
	defer cancel()
	var out bytes.Buffer
	err = s.Hub.RouteStream(ctx, tunnel.RouteRequest{ConnectorID: srv.ConnectorID, Actor: principal, Action: authz.MCPRead, StreamType: tunnel.StreamMCPCall, Envelope: tunnel.StreamEnvelope{RequestID: requestID, Service: "mcp", TargetID: srv.ServerID + "/" + tool.Name, Method: "resources/read", ContentType: "application/json", Deadline: time.Now().UTC().Add(DefaultCallTimeout), MaxPayloadBytes: maxUIResourceResponseBytes}, Body: body}, nil, func(chunk []byte) error {
		if out.Len()+len(chunk) > maxUIResourceResponseBytes {
			return &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "MCP UI resource too large"}
		}
		_, err := out.Write(chunk)
		return err
	})
	if err != nil {
		writeResolvedError(w, err, requestID)
		return
	}
	var resp UIResourceResponse
	if json.Unmarshal(out.Bytes(), &resp) != nil || resp.ServerID != srv.ServerID || resp.ToolName != tool.Name || resp.Format != req.Format || len(resp.Text) == 0 || len(resp.Text) > maxMCPUIResourceBytes {
		writeErrReq(w, http.StatusBadGateway, tunnel.ErrCodeUpstreamError, "invalid MCP UI resource response", requestID)
		return
	}
	if req.Format == "app" && (resp.URI != ui.AppResourceURI || resp.MIMEType != "text/html;profile=mcp-app") || req.Format == "a2ui" && (resp.URI != ui.A2UIResourceURI || resp.MIMEType != "application/a2ui+json") {
		writeErrReq(w, http.StatusBadGateway, tunnel.ErrCodeUpstreamError, "MCP UI resource identity changed", requestID)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

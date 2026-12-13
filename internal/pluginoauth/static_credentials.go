package pluginoauth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"encoding/json"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/gorilla/mux"
)

var credentialKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// CredentialRequirementSchema is public setup metadata. Secret values are
// deliberately absent; the browser only sends them on a write request.
type CredentialRequirementSchema struct {
	Version int              `json:"version"`
	Kinds   []string         `json:"kinds"`
	Fields  []map[string]any `json:"fields"`
}

func StaticCredentialSchema() CredentialRequirementSchema {
	return CredentialRequirementSchema{Version: 1, Kinds: []string{"api_key", "bearer", "basic"}, Fields: []map[string]any{
		{"name": "key", "label": "Credential key", "type": "text", "required": true},
		{"name": "kind", "label": "Credential type", "type": "select", "required": true, "options": []string{"api_key", "bearer", "basic"}},
		{"name": "account_label", "label": "Account label", "type": "text"},
		{"name": "username", "label": "Username", "type": "text", "when": "basic", "required": true},
		{"name": "secret", "label": "Secret", "type": "password", "required": true, "write_only": true},
		{"name": "allowed_origin", "label": "Allowed origin", "type": "url"},
		{"name": "project_id", "label": "Project override", "type": "text"},
		{"name": "connector_id", "label": "Connector override", "type": "text"},
		{"name": "trusted_connectors", "label": "Trusted shared connector IDs (comma separated)", "type": "text"},
	}}
}

func (s Service) HandleCredentialSchema(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireBrowserUser(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, StaticCredentialSchema())
}

func (s Service) HandleListStaticCredentials(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	backend, mode, err := s.Resolver.ResolveBackend(r.Context(), userID)
	if errors.Is(err, datastore.ErrConnectorOffline) {
		writeJSON(w, http.StatusOK, map[string]any{"credentials": []datastore.PluginCredentialSummary{}, "storage_mode": mode, "connector_offline": true})
		return
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "storage_unavailable", "credential storage unavailable")
		return
	}
	items, err := backend.ListPluginCredentials(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to list credentials")
		return
	}
	out := make([]datastore.PluginCredentialSummary, 0, len(items))
	for _, c := range items {
		out = append(out, c.Summary())
	}
	writeJSON(w, http.StatusOK, map[string]any{"credentials": out, "storage_mode": mode, "connector_offline": false})
}

func validateStaticCredential(c datastore.PluginCredential) bool {
	if !credentialKeyPattern.MatchString(c.Key) || len(c.Secret) < 4 || len(c.Secret) > 8192 || len(c.AccountLabel) > 80 || len(c.Username) > 256 {
		return false
	}
	if c.ProjectID != "" && !credentialKeyPattern.MatchString(c.ProjectID) {
		return false
	}
	if c.ConnectorID != "" && !credentialKeyPattern.MatchString(c.ConnectorID) {
		return false
	}
	if len(c.TrustedConnectors) > 32 {
		return false
	}
	for _, id := range c.TrustedConnectors {
		if !credentialKeyPattern.MatchString(id) {
			return false
		}
	}
	switch c.Kind {
	case "api_key", "bearer":
		if c.Username != "" {
			return false
		}
	case "basic":
		if c.Username == "" || strings.ContainsAny(c.Username, "\r\n") {
			return false
		}
	default:
		return false
	}
	if c.AllowedOrigin != "" {
		u, err := url.Parse(c.AllowedOrigin)
		if err != nil || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return false
		}
	}
	return true
}

func (s Service) HandleUpsertStaticCredential(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req struct {
		datastore.PluginCredential
		ExpectedVersion int64 `json:"expected_version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	req.UserID = userID
	if !validateStaticCredential(req.PluginCredential) || req.ExpectedVersion < 0 {
		writeErr(w, http.StatusBadRequest, "invalid_credential", "invalid credential fields")
		return
	}
	backend, _, err := s.Resolver.ResolveBackend(r.Context(), userID)
	if errors.Is(err, datastore.ErrConnectorOffline) {
		writeErr(w, http.StatusServiceUnavailable, "connector_offline", "local credential storage is offline")
		return
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "storage_unavailable", "credential storage unavailable")
		return
	}
	saved, err := backend.UpsertPluginCredential(r.Context(), req.PluginCredential, req.ExpectedVersion)
	if errors.Is(err, datastore.ErrVersionConflict) {
		writeErr(w, http.StatusConflict, "version_conflict", "credential changed; reload and retry")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_credential", "failed to save credential securely")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"credential": saved.Summary()})
}

func (s Service) HandleDeleteStaticCredential(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	key := mux.Vars(r)["key"]
	if !credentialKeyPattern.MatchString(key) {
		writeErr(w, http.StatusBadRequest, "invalid_key", "invalid credential key")
		return
	}
	projectID, connectorID := r.URL.Query().Get("project_id"), r.URL.Query().Get("connector_id")
	backend, _, err := s.Resolver.ResolveBackend(r.Context(), userID)
	if errors.Is(err, datastore.ErrConnectorOffline) {
		writeErr(w, http.StatusServiceUnavailable, "connector_offline", "local credential storage is offline")
		return
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "storage_unavailable", "credential storage unavailable")
		return
	}
	err = backend.DeletePluginCredential(r.Context(), userID, key, projectID, connectorID)
	if errors.Is(err, datastore.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not_found", "credential not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to delete credential")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ResolveStaticCredential selects the most specific account owned by userID.
// A failed storage lookup is never treated as permission to call without auth.
func ResolveStaticCredential(ctx context.Context, backend datastore.Backend, userID, key, projectID, connectorID string) (datastore.PluginCredential, error) {
	if backend == nil || userID == "" || key == "" {
		return datastore.PluginCredential{}, datastore.ErrInvalidInput
	}
	scopes := make([][2]string, 0, 4)
	if projectID != "" && connectorID != "" {
		scopes = append(scopes, [2]string{projectID, connectorID})
	}
	if projectID != "" {
		scopes = append(scopes, [2]string{projectID, ""})
	}
	if connectorID != "" {
		scopes = append(scopes, [2]string{"", connectorID})
	}
	scopes = append(scopes, [2]string{"", ""})
	for _, scope := range scopes {
		cred, err := backend.GetPluginCredential(ctx, userID, key, scope[0], scope[1])
		if err == nil {
			return cred, nil
		}
		if !errors.Is(err, datastore.ErrNotFound) {
			return datastore.PluginCredential{}, err
		}
	}
	return datastore.PluginCredential{}, datastore.ErrNotFound
}

package pluginoauth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/gorilla/mux"
)

const stateTTL = 10 * time.Minute

// PendingState stores short-lived PKCE + OAuth2 parameters between /start and /callback.
type PendingState struct {
	StateHash      string    `json:"state_hash"`
	UserID         string    `json:"user_id"`
	IntegrationKey string    `json:"integration_key"`
	Provider       string    `json:"provider"`
	AccountLabel   string    `json:"account_label,omitempty"`
	AuthURL        string    `json:"auth_url"`
	TokenURL       string    `json:"token_url"`
	ResourceURL    string    `json:"resource_url,omitempty"`
	ClientID       string    `json:"client_id,omitempty"`
	ClientSecret   string    `json:"client_secret,omitempty"`
	RedirectURI    string    `json:"redirect_uri"`
	CodeVerifier   string    `json:"code_verifier"`
	Scopes         []string  `json:"scopes,omitempty"`
	TrustConnector string    `json:"trust_connector,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// StateStore persists short-lived OAuth2 PKCE state across API pods (MySQL) or
// in memory for single-process/unit tests.
type StateStore struct {
	DB *sql.DB

	mu  sync.Mutex
	mem map[string]PendingState
}

func Migrate(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS lma_plugin_oauth_states (
			state_hash CHAR(64) PRIMARY KEY,
			user_id VARCHAR(36) NOT NULL,
			payload_json MEDIUMTEXT NOT NULL,
			expires_at DATETIME(6) NOT NULL,
			used_at DATETIME(6) NULL,
			INDEX idx_plugin_oauth_exp (expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_oauth_providers (
			id VARCHAR(64) PRIMARY KEY,
			name VARCHAR(128) NOT NULL,
			auth_url VARCHAR(512) NOT NULL,
			token_url VARCHAR(512) NOT NULL,
			client_id VARCHAR(256) NOT NULL,
			client_secret_enc MEDIUMBLOB NULL,
			default_scopes_json TEXT NULL,
			extra_auth_params_json TEXT NULL,
			enabled TINYINT(1) NOT NULL DEFAULT 1,
			updated_by VARCHAR(36) NOT NULL DEFAULT '',
			updated_at DATETIME(6) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate plugin oauth schema: %w", err)
		}
	}
	return nil
}

func hashState(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *StateStore) Save(ctx context.Context, rawState string, st PendingState) error {
	st.StateHash = hashState(rawState)
	if st.ExpiresAt.IsZero() {
		st.ExpiresAt = time.Now().UTC().Add(stateTTL)
	}
	if s.DB == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.mem == nil {
			s.mem = make(map[string]PendingState)
		}
		s.mem[st.StateHash] = st
		return nil
	}
	payload, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_plugin_oauth_states (state_hash, user_id, payload_json, expires_at)
		 VALUES (?,?,?,?)`,
		st.StateHash, st.UserID, string(payload), st.ExpiresAt,
	)
	return err
}

func (s *StateStore) Consume(ctx context.Context, rawState, userID string) (PendingState, error) {
	sh := hashState(rawState)
	now := time.Now().UTC()
	if s.DB == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		st, ok := s.mem[sh]
		if !ok || st.UserID != userID || now.After(st.ExpiresAt) {
			delete(s.mem, sh)
			return PendingState{}, ErrInvalidState
		}
		delete(s.mem, sh)
		return st, nil
	}
	var payload string
	var expiresAt time.Time
	var usedAt sql.NullTime
	err := s.DB.QueryRowContext(ctx,
		`SELECT payload_json, expires_at, used_at
		 FROM lma_plugin_oauth_states WHERE state_hash=? AND user_id=?`,
		sh, userID,
	).Scan(&payload, &expiresAt, &usedAt)
	if errors.Is(err, sql.ErrNoRows) || usedAt.Valid || now.After(expiresAt) {
		return PendingState{}, ErrInvalidState
	}
	if err != nil {
		return PendingState{}, err
	}
	res, err := s.DB.ExecContext(ctx,
		`UPDATE lma_plugin_oauth_states SET used_at=? WHERE state_hash=? AND used_at IS NULL`,
		now, sh,
	)
	if err != nil {
		return PendingState{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return PendingState{}, ErrInvalidState
	}
	var st PendingState
	if err := json.Unmarshal([]byte(payload), &st); err != nil {
		return PendingState{}, err
	}
	return st, nil
}

// ServerAuthLookup resolves advertised MCPAuthMetadata for (connectorID, serverID).
type ServerAuthLookup func(ctx context.Context, connectorID, serverID string) (*tunnel.MCPAuthMetadata, error)

// Service serves browser-authenticated HTTP endpoints for per-user plugin/MCP OAuth2.
type Service struct {
	Resolver     *Resolver
	States       *StateStore
	Providers    *ProviderStore
	PublicAPIURL string // e.g. https://lma.darlinggoose.com/api
	SessionUser  func(*http.Request) (*session.UserSessionData, error)
	IsAdmin      func(ctx context.Context, userID string) bool
	LookupAuth   ServerAuthLookup
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error_code": code, "error": msg})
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

// HandleList serves GET /v1/integrations/oauth.
func (s Service) HandleList(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	backend, mode, err := s.Resolver.ResolveBackend(r.Context(), userID)
	if err != nil {
		if errors.Is(err, datastore.ErrConnectorOffline) {
			writeJSON(w, http.StatusOK, map[string]any{
				"credentials":       []datastore.OAuthCredentialSummary{},
				"storage_mode":      mode,
				"connector_offline": true,
				"offline_notice":    "Your local `lma data` connector is offline; saved OAuth credentials remain encrypted on your device.",
			})
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to resolve storage backend")
		return
	}
	creds, err := backend.ListOAuthCredentials(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to list oauth credentials")
		return
	}
	out := make([]datastore.OAuthCredentialSummary, 0, len(creds))
	for _, c := range creds {
		out = append(out, c.Summary())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"credentials":       out,
		"storage_mode":      mode,
		"connector_offline": false,
	})
}

// HandleStart serves POST /v1/integrations/oauth/start.
func (s Service) HandleStart(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req struct {
		IntegrationKey string   `json:"integration_key"`
		Provider       string   `json:"provider"`
		AccountLabel   string   `json:"account_label"`
		ConnectorID    string   `json:"connector_id"`
		ServerID       string   `json:"server_id"`
		AuthURL        string   `json:"auth_url"`
		TokenURL       string   `json:"token_url"`
		ResourceURL    string   `json:"resource_url"`
		ClientID       string   `json:"client_id"`
		ClientSecret   string   `json:"client_secret"`
		Scopes         []string `json:"scopes"`
		RedirectURI    string   `json:"redirect_uri"`
		TrustConnector bool     `json:"trust_connector"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	// If connector_id + server_id are supplied, hydrate defaults from advertised MCPAuthMetadata.
	if req.ConnectorID != "" && req.ServerID != "" && s.LookupAuth != nil {
		if meta, err := s.LookupAuth(r.Context(), req.ConnectorID, req.ServerID); err == nil && meta != nil && meta.Type == "oauth2" {
			if req.IntegrationKey == "" {
				req.IntegrationKey = meta.CredentialKey
			}
			if req.Provider == "" {
				req.Provider = meta.Provider
			}
			if req.AuthURL == "" {
				req.AuthURL = meta.AuthURL
			}
			if req.TokenURL == "" {
				req.TokenURL = meta.TokenURL
			}
			if req.ResourceURL == "" {
				req.ResourceURL = meta.ResourceURL
			}
			if req.ClientID == "" {
				req.ClientID = meta.ClientID
			}
			if len(req.Scopes) == 0 && len(meta.Scopes) > 0 {
				req.Scopes = append([]string(nil), meta.Scopes...)
			}
		}
	}

	// Hydrate from admin-configured OAuth Provider Registry if this provider is enabled.
	var extraAuthParams map[string]string
	provLookupKey := strings.ToLower(strings.TrimSpace(req.Provider))
	if provLookupKey == "" {
		provLookupKey = strings.ToLower(strings.TrimSpace(req.IntegrationKey))
	}
	if s.Providers != nil && provLookupKey != "" {
		if pcfg, perr := s.Providers.Get(r.Context(), provLookupKey); perr == nil && pcfg.Enabled {
			if req.AuthURL == "" {
				req.AuthURL = pcfg.AuthURL
			}
			if req.TokenURL == "" {
				req.TokenURL = pcfg.TokenURL
			}
			if req.ClientID == "" {
				req.ClientID = pcfg.ClientID
			}
			if len(req.Scopes) == 0 && len(pcfg.DefaultScopes) > 0 {
				req.Scopes = append([]string(nil), pcfg.DefaultScopes...)
			}
			extraAuthParams = pcfg.ExtraAuthParams
		}
	}

	// Auto-discover RFC 9728 / RFC 8414 metadata if auth_url or token_url is missing.
	if (strings.TrimSpace(req.AuthURL) == "" || strings.TrimSpace(req.TokenURL) == "") && strings.TrimSpace(req.ResourceURL) != "" {
		meta, err := DiscoverMetadata(r.Context(), s.Resolver.HTTPClient, req.ResourceURL)
		if err != nil {
			writeErr(w, http.StatusBadGateway, "discovery_failed", err.Error())
			return
		}
		if req.AuthURL == "" {
			req.AuthURL = meta.AuthorizationEndpoint
		}
		if req.TokenURL == "" {
			req.TokenURL = meta.TokenEndpoint
		}
		if len(req.Scopes) == 0 && len(meta.ScopesSupported) > 0 {
			req.Scopes = meta.ScopesSupported
		}
	}

	intKey := strings.TrimSpace(req.IntegrationKey)
	if intKey == "" {
		intKey = strings.TrimSpace(req.Provider)
	}
	if intKey == "" {
		intKey = strings.TrimSpace(req.ServerID)
	}
	if intKey == "" || strings.TrimSpace(req.AuthURL) == "" || strings.TrimSpace(req.TokenURL) == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "integration_key (or provider/server_id), auth_url, and token_url (or discoverable resource_url) are required")
		return
	}
	if req.Provider == "" {
		req.Provider = intKey
	}
	if len([]rune(req.AccountLabel)) > 80 {
		writeErr(w, http.StatusBadRequest, "invalid_request", "account_label must be 80 characters or fewer")
		return
	}

	redirectURI := strings.TrimSpace(req.RedirectURI)
	if redirectURI == "" {
		base := strings.TrimRight(strings.TrimSpace(s.PublicAPIURL), "/")
		if base == "" {
			scheme := "http"
			if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
				scheme = "https"
			}
			base = scheme + "://" + r.Host
		}
		redirectURI = base + "/v1/integrations/oauth/callback"
	}

	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to generate PKCE challenge")
		return
	}
	rawState, err := RandomToken(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to generate oauth state")
		return
	}

	authURL, err := BuildAuthorizeURLWithParams(req.AuthURL, req.ClientID, redirectURI, rawState, challenge, req.Scopes, req.ResourceURL, extraAuthParams)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	trustConn := ""
	if req.TrustConnector && strings.TrimSpace(req.ConnectorID) != "" {
		trustConn = strings.TrimSpace(req.ConnectorID)
	}
	if err := s.States.Save(r.Context(), rawState, PendingState{
		UserID:         userID,
		IntegrationKey: intKey,
		Provider:       req.Provider,
		AccountLabel:   strings.TrimSpace(req.AccountLabel),
		AuthURL:        req.AuthURL,
		TokenURL:       req.TokenURL,
		ResourceURL:    req.ResourceURL,
		ClientID:       req.ClientID,
		ClientSecret:   req.ClientSecret,
		RedirectURI:    redirectURI,
		CodeVerifier:   verifier,
		Scopes:         req.Scopes,
		TrustConnector: trustConn,
		ExpiresAt:      time.Now().UTC().Add(stateTTL),
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to persist oauth state")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"authorize_url":   authURL,
		"state":           rawState,
		"integration_key": intKey,
		"redirect_uri":    redirectURI,
	})
}

// HandleCallback serves GET /v1/integrations/oauth/callback.
func (s Service) HandleCallback(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	if oauthErr := strings.TrimSpace(r.URL.Query().Get("error")); oauthErr != "" {
		desc := strings.TrimSpace(r.URL.Query().Get("error_description"))
		writeErr(w, http.StatusBadRequest, "oauth_denied", strings.TrimSpace(oauthErr+" "+desc))
		return
	}
	rawState := strings.TrimSpace(r.URL.Query().Get("state"))
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if rawState == "" || code == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "state and code query parameters are required")
		return
	}

	pending, err := s.States.Consume(r.Context(), rawState, userID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_state", err.Error())
		return
	}

	backend, mode, err := s.Resolver.ResolveBackend(r.Context(), userID)
	if err != nil {
		if errors.Is(err, datastore.ErrConnectorOffline) {
			writeErr(w, http.StatusServiceUnavailable, "connector_offline", "local `lma data` connector is offline; start `lma data connect` and retry")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to resolve credential storage backend")
		return
	}

	exchangeSecret := pending.ClientSecret
	if exchangeSecret == "" && s.Providers != nil && strings.TrimSpace(pending.Provider) != "" {
		if pcfg, perr := s.Providers.Get(r.Context(), pending.Provider); perr == nil && pcfg.Enabled {
			exchangeSecret = pcfg.ClientSecret
		}
	}

	tr, err := ExchangeCode(
		r.Context(),
		s.Resolver.HTTPClient,
		pending.TokenURL,
		pending.ClientID,
		exchangeSecret,
		pending.RedirectURI,
		code,
		pending.CodeVerifier,
		pending.ResourceURL,
	)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "token_exchange_failed", err.Error())
		return
	}

	// Preserve any existing TrustedConnectors on re-auth.
	var trusted []string
	if existing, err := backend.GetOAuthCredential(r.Context(), userID, pending.IntegrationKey); err == nil {
		trusted = append(trusted, existing.TrustedConnectors...)
		if pending.AccountLabel == "" {
			pending.AccountLabel = existing.AccountLabel
		}
	}
	if pending.TrustConnector != "" && !containsString(trusted, pending.TrustConnector) {
		trusted = append(trusted, pending.TrustConnector)
	}

	scopes := pending.Scopes
	if strings.TrimSpace(tr.Scope) != "" {
		scopes = strings.Fields(tr.Scope)
	}
	var exp *time.Time
	if tr.ExpiresIn > 0 {
		t := time.Now().UTC().Add(time.Duration(tr.ExpiresIn) * time.Second)
		exp = &t
	}
	saved, err := backend.UpsertOAuthCredential(r.Context(), datastore.OAuthCredential{
		UserID:            userID,
		IntegrationKey:    pending.IntegrationKey,
		Provider:          pending.Provider,
		AccountLabel:      pending.AccountLabel,
		AccessToken:       tr.AccessToken,
		RefreshToken:      tr.RefreshToken,
		TokenType:         tr.TokenType,
		Scopes:            scopes,
		ExpiresAt:         exp,
		AuthURL:           pending.AuthURL,
		TokenURL:          pending.TokenURL,
		ClientID:          pending.ClientID,
		ClientSecret:      pending.ClientSecret,
		ResourceURL:       pending.ResourceURL,
		TrustedConnectors: trusted,
	}, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to save oauth credential")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"connected":    true,
		"storage_mode": mode,
		"credential":   saved.Summary(),
	})
}

func integrationKeyParam(r *http.Request) string {
	if v := strings.TrimSpace(mux.Vars(r)["integrationKey"]); v != "" {
		return v
	}
	return strings.TrimSpace(r.PathValue("integrationKey"))
}

// HandleSetTrust serves PUT /v1/integrations/oauth/{integrationKey}/trust.
func (s Service) HandleSetTrust(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	intKey := integrationKeyParam(r)
	if intKey == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "integrationKey is required")
		return
	}
	var req struct {
		ConnectorID string `json:"connector_id"`
		Trusted     bool   `json:"trusted"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil || strings.TrimSpace(req.ConnectorID) == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "connector_id and trusted boolean are required")
		return
	}

	backend, mode, err := s.Resolver.ResolveBackend(r.Context(), userID)
	if err != nil {
		if errors.Is(err, datastore.ErrConnectorOffline) {
			writeErr(w, http.StatusServiceUnavailable, "connector_offline", "local `lma data` connector is offline")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to resolve storage backend")
		return
	}
	cred, err := backend.GetOAuthCredential(r.Context(), userID, intKey)
	if err != nil {
		if errors.Is(err, datastore.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not_found", "oauth credential not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to load oauth credential")
		return
	}

	connID := strings.TrimSpace(req.ConnectorID)
	if req.Trusted {
		if !containsString(cred.TrustedConnectors, connID) {
			cred.TrustedConnectors = append(cred.TrustedConnectors, connID)
		}
	} else {
		filtered := make([]string, 0, len(cred.TrustedConnectors))
		for _, id := range cred.TrustedConnectors {
			if id != connID {
				filtered = append(filtered, id)
			}
		}
		cred.TrustedConnectors = filtered
	}
	saved, err := backend.UpsertOAuthCredential(r.Context(), cred, cred.Version)
	if err != nil {
		writeErr(w, http.StatusConflict, "version_conflict", "failed to update connector trust; please retry")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"storage_mode": mode,
		"credential":   saved.Summary(),
	})
}

// HandleDelete serves DELETE /v1/integrations/oauth/{integrationKey}.
func (s Service) HandleDelete(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	intKey := integrationKeyParam(r)
	if intKey == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "integrationKey is required")
		return
	}
	backend, _, err := s.Resolver.ResolveBackend(r.Context(), userID)
	if err != nil {
		if errors.Is(err, datastore.ErrConnectorOffline) {
			writeErr(w, http.StatusServiceUnavailable, "connector_offline", "local `lma data` connector is offline")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to resolve storage backend")
		return
	}
	if err := backend.DeleteOAuthCredential(r.Context(), userID, intKey); err != nil {
		if errors.Is(err, datastore.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not_found", "oauth credential not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to delete oauth credential")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "integration_key": intKey})
}

func (s Service) callbackURL(r *http.Request) string {
	base := strings.TrimRight(strings.TrimSpace(s.PublicAPIURL), "/")
	if base == "" && r != nil {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/v1/integrations/oauth/callback"
}

func (s Service) requireAdminUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return "", false
	}
	if s.IsAdmin == nil || !s.IsAdmin(r.Context(), userID) {
		writeErr(w, http.StatusForbidden, "forbidden", "administrator access required")
		return "", false
	}
	return userID, true
}

// HandleListPublicProviders serves GET /v1/integrations/oauth/providers
// returning non-secret readiness status for built-in and admin-configured providers.
func (s Service) HandleListPublicProviders(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireBrowserUser(w, r); !ok {
		return
	}
	configured := map[string]ProviderConfig{}
	if s.Providers != nil {
		if list, err := s.Providers.List(r.Context()); err == nil {
			for _, p := range list {
				configured[p.ID] = p
			}
		}
	}
	seen := map[string]bool{}
	out := make([]ProviderPublicInfo, 0, len(BuiltinProviderTemplates())+len(configured))
	for _, tpl := range BuiltinProviderTemplates() {
		seen[tpl.ID] = true
		info := ProviderPublicInfo{
			ID:            tpl.ID,
			Name:          tpl.Name,
			DefaultScopes: tpl.DefaultScopes,
		}
		if c, ok := configured[tpl.ID]; ok {
			info.Name = c.Name
			info.Configured = true
			info.Enabled = c.Enabled
			if len(c.DefaultScopes) > 0 {
				info.DefaultScopes = c.DefaultScopes
			}
		}
		out = append(out, info)
	}
	for id, c := range configured {
		if seen[id] {
			continue
		}
		out = append(out, ProviderPublicInfo{
			ID:            c.ID,
			Name:          c.Name,
			Configured:    true,
			Enabled:       c.Enabled,
			DefaultScopes: c.DefaultScopes,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"providers":    out,
		"callback_url": s.callbackURL(r),
	})
}

// HandleAdminListProviders serves GET /v1/admin/oauth-providers.
func (s Service) HandleAdminListProviders(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminUser(w, r); !ok {
		return
	}
	var list []ProviderConfig
	if s.Providers != nil {
		var err error
		list, err = s.Providers.List(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal_error", "failed to load oauth providers")
			return
		}
	}
	if list == nil {
		list = []ProviderConfig{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"providers":    list,
		"templates":    BuiltinProviderTemplates(),
		"callback_url": s.callbackURL(r),
	})
}

// HandleAdminUpsertProvider serves PUT /v1/admin/oauth-providers/{providerId}.
func (s Service) HandleAdminUpsertProvider(w http.ResponseWriter, r *http.Request) {
	adminID, ok := s.requireAdminUser(w, r)
	if !ok {
		return
	}
	if s.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, "unavailable", "oauth provider registry unavailable")
		return
	}
	providerID := strings.TrimSpace(mux.Vars(r)["providerId"])
	if providerID == "" {
		providerID = strings.TrimSpace(r.PathValue("providerId"))
	}
	var req struct {
		Name            string            `json:"name"`
		AuthURL         string            `json:"auth_url"`
		TokenURL        string            `json:"token_url"`
		ClientID        string            `json:"client_id"`
		ClientSecret    string            `json:"client_secret"`
		DefaultScopes   []string          `json:"default_scopes"`
		ExtraAuthParams map[string]string `json:"extra_auth_params"`
		Enabled         *bool             `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	saved, err := s.Providers.Upsert(r.Context(), ProviderConfig{
		ID:              providerID,
		Name:            req.Name,
		AuthURL:         req.AuthURL,
		TokenURL:        req.TokenURL,
		ClientID:        req.ClientID,
		ClientSecret:    req.ClientSecret,
		DefaultScopes:   req.DefaultScopes,
		ExtraAuthParams: req.ExtraAuthParams,
		Enabled:         enabled,
		UpdatedBy:       adminID,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":     saved,
		"callback_url": s.callbackURL(r),
	})
}

// HandleAdminDeleteProvider serves DELETE /v1/admin/oauth-providers/{providerId}.
func (s Service) HandleAdminDeleteProvider(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminUser(w, r); !ok {
		return
	}
	if s.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, "unavailable", "oauth provider registry unavailable")
		return
	}
	providerID := strings.TrimSpace(mux.Vars(r)["providerId"])
	if providerID == "" {
		providerID = strings.TrimSpace(r.PathValue("providerId"))
	}
	if err := s.Providers.Delete(r.Context(), providerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not_found", "oauth provider not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to delete oauth provider")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": providerID})
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

package pluginoauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
)

var (
	ErrAuthRequired  = errors.New("oauth2 login required for this integration")
	ErrTrustRequired = errors.New("explicit user consent required before forwarding OAuth token to this shared connector")
	ErrInvalidState  = errors.New("invalid, expired, or already-used oauth2 state")
)

const (
	tokenRefreshSkew     = 60 * time.Second
	maxMetadataBodyBytes = 128 << 10
	maxTokenBodyBytes    = 128 << 10
)

// AuthServerMetadata holds discovered OAuth 2.1 / RFC 8414 endpoints.
type AuthServerMetadata struct {
	Issuer                string   `json:"issuer,omitempty"`
	AuthorizationEndpoint string   `json:"authorization_endpoint,omitempty"`
	TokenEndpoint         string   `json:"token_endpoint,omitempty"`
	RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
	ScopesSupported       []string `json:"scopes_supported,omitempty"`
}

type protectedResourceMetadata struct {
	Resource             string   `json:"resource,omitempty"`
	AuthorizationServers []string `json:"authorization_servers,omitempty"`
	ScopesSupported      []string `json:"scopes_supported,omitempty"`
}

// DiscoverMetadata discovers OAuth2 authorization/token endpoints for a remote
// MCP resource URL using RFC 9728 (/.well-known/oauth-protected-resource) and
// RFC 8414 (/.well-known/oauth-authorization-server).
func DiscoverMetadata(ctx context.Context, httpClient *http.Client, resourceURL string) (AuthServerMetadata, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	u, err := url.Parse(strings.TrimSpace(resourceURL))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return AuthServerMetadata{}, errors.New("invalid resource URL for OAuth discovery")
	}

	origin := u.Scheme + "://" + u.Host
	authServerBase := origin
	var defaultScopes []string

	// Step 1: RFC 9728 Protected Resource Metadata (best-effort).
	prmURL := origin + "/.well-known/oauth-protected-resource"
	if p := strings.TrimRight(u.Path, "/"); p != "" && p != "/" {
		// Try path-specific PRM first, then root PRM.
		if prm, ok := fetchPRM(ctx, httpClient, origin+"/.well-known/oauth-protected-resource"+p); ok {
			if len(prm.AuthorizationServers) > 0 {
				authServerBase = strings.TrimRight(prm.AuthorizationServers[0], "/")
			}
			defaultScopes = prm.ScopesSupported
		} else if prm, ok := fetchPRM(ctx, httpClient, prmURL); ok {
			if len(prm.AuthorizationServers) > 0 {
				authServerBase = strings.TrimRight(prm.AuthorizationServers[0], "/")
			}
			defaultScopes = prm.ScopesSupported
		}
	} else if prm, ok := fetchPRM(ctx, httpClient, prmURL); ok {
		if len(prm.AuthorizationServers) > 0 {
			authServerBase = strings.TrimRight(prm.AuthorizationServers[0], "/")
		}
		defaultScopes = prm.ScopesSupported
	}

	// Step 2: RFC 8414 Authorization Server Metadata (with OpenID fallback).
	candidates := []string{
		authServerBase + "/.well-known/oauth-authorization-server",
		authServerBase + "/.well-known/openid-configuration",
	}
	for _, metaURL := range candidates {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "application/json")
		resp, err := httpClient.Do(req)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBodyBytes))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		var meta AuthServerMetadata
		if err := json.Unmarshal(body, &meta); err != nil {
			continue
		}
		if meta.AuthorizationEndpoint != "" && meta.TokenEndpoint != "" {
			if len(meta.ScopesSupported) == 0 {
				meta.ScopesSupported = defaultScopes
			}
			return meta, nil
		}
	}
	return AuthServerMetadata{}, fmt.Errorf("oauth2 metadata discovery failed for %s", origin)
}

func fetchPRM(ctx context.Context, httpClient *http.Client, target string) (protectedResourceMetadata, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return protectedResourceMetadata{}, false
	}
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return protectedResourceMetadata{}, false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBodyBytes))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return protectedResourceMetadata{}, false
	}
	var prm protectedResourceMetadata
	if err := json.Unmarshal(body, &prm); err != nil {
		return protectedResourceMetadata{}, false
	}
	return prm, true
}

// GeneratePKCE creates a high-entropy PKCE verifier and its S256 challenge.
func GeneratePKCE() (verifier, challenge string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// RandomToken returns a URL-safe random token with n random bytes.
func RandomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// BuildAuthorizeURL constructs an OAuth 2.1 + PKCE S256 authorization URL.
func BuildAuthorizeURL(authURL, clientID, redirectURI, state, codeChallenge string, scopes []string, resourceURL string) (string, error) {
	return BuildAuthorizeURLWithParams(authURL, clientID, redirectURI, state, codeChallenge, scopes, resourceURL, nil)
}

// BuildAuthorizeURLWithParams constructs an OAuth 2.1 + PKCE S256 authorization
// URL with optional provider-specific query parameters (such as Google's
// access_type=offline and prompt=consent).
func BuildAuthorizeURLWithParams(authURL, clientID, redirectURI, state, codeChallenge string, scopes []string, resourceURL string, extraParams map[string]string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(authURL))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("invalid authorization_endpoint URL")
	}
	q := u.Query()
	for k, v := range extraParams {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			q.Set(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
	q.Set("response_type", "code")
	if strings.TrimSpace(clientID) != "" {
		q.Set("client_id", strings.TrimSpace(clientID))
	}
	q.Set("redirect_uri", strings.TrimSpace(redirectURI))
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	if strings.TrimSpace(resourceURL) != "" {
		q.Set("resource", strings.TrimSpace(resourceURL))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// TokenResponse represents a standard OAuth2 token endpoint response.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	TokenType    string `json:"token_type,omitempty"`
	ExpiresIn    int64  `json:"expires_in,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

// ExchangeCode exchanges an authorization code + PKCE verifier at tokenURL.
func ExchangeCode(ctx context.Context, httpClient *http.Client, tokenURL, clientID, clientSecret, redirectURI, code, codeVerifier, resourceURL string) (TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", strings.TrimSpace(code))
	form.Set("redirect_uri", strings.TrimSpace(redirectURI))
	form.Set("code_verifier", strings.TrimSpace(codeVerifier))
	if strings.TrimSpace(clientID) != "" {
		form.Set("client_id", strings.TrimSpace(clientID))
	}
	if strings.TrimSpace(clientSecret) != "" {
		form.Set("client_secret", strings.TrimSpace(clientSecret))
	}
	if strings.TrimSpace(resourceURL) != "" {
		form.Set("resource", strings.TrimSpace(resourceURL))
	}
	return postTokenForm(ctx, httpClient, tokenURL, form)
}

// RefreshAccessToken exchanges a refresh token for a fresh access token.
func RefreshAccessToken(ctx context.Context, httpClient *http.Client, tokenURL, clientID, clientSecret, refreshToken, resourceURL string) (TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", strings.TrimSpace(refreshToken))
	if strings.TrimSpace(clientID) != "" {
		form.Set("client_id", strings.TrimSpace(clientID))
	}
	if strings.TrimSpace(clientSecret) != "" {
		form.Set("client_secret", strings.TrimSpace(clientSecret))
	}
	if strings.TrimSpace(resourceURL) != "" {
		form.Set("resource", strings.TrimSpace(resourceURL))
	}
	return postTokenForm(ctx, httpClient, tokenURL, form)
}

func postTokenForm(ctx context.Context, httpClient *http.Client, tokenURL string, form url.Values) (TokenResponse, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	u, err := url.Parse(strings.TrimSpace(tokenURL))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return TokenResponse{}, errors.New("invalid token_endpoint URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return TokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("oauth2 token request failed: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxTokenBodyBytes))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		if json.Unmarshal(body, &errBody) == nil && errBody.Error != "" {
			if errBody.ErrorDescription != "" {
				return TokenResponse{}, fmt.Errorf("oauth2 token error: %s (%s)", errBody.Error, errBody.ErrorDescription)
			}
			return TokenResponse{}, fmt.Errorf("oauth2 token error: %s", errBody.Error)
		}
		return TokenResponse{}, fmt.Errorf("oauth2 token endpoint returned HTTP %d", resp.StatusCode)
	}
	var tr TokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return TokenResponse{}, fmt.Errorf("invalid oauth2 token response JSON: %w", err)
	}
	if strings.TrimSpace(tr.AccessToken) == "" {
		return TokenResponse{}, errors.New("oauth2 token response missing access_token")
	}
	if strings.TrimSpace(tr.TokenType) == "" {
		tr.TokenType = "Bearer"
	}
	return tr, nil
}

// BackendResolver returns the active datastore.Backend for a user (HostedStore
// or RemoteStore backed by their `lma data` connector, or a direct LocalStore).
type BackendResolver func(ctx context.Context, userID string) (datastore.Backend, datastore.StorageMode, error)

// Resolver resolves, validates, and atomically refreshes per-user OAuth2 tokens
// stored in either HostedStore or `lma data` (LocalStore / RemoteStore).
type Resolver struct {
	ResolveBackend BackendResolver
	Providers      *ProviderStore
	HTTPClient     *http.Client

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func NewResolver(resolve BackendResolver, httpClient *http.Client) *Resolver {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Resolver{
		ResolveBackend: resolve,
		HTTPClient:     httpClient,
		locks:          make(map[string]*sync.Mutex),
	}
}

func (r *Resolver) lockFor(userID, integrationKey string) *sync.Mutex {
	k := userID + "|" + integrationKey
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.locks == nil {
		r.locks = make(map[string]*sync.Mutex)
	}
	m, ok := r.locks[k]
	if !ok {
		m = &sync.Mutex{}
		r.locks[k] = m
	}
	return m
}

// ResolveValidToken loads the user's OAuthCredential for integrationKey,
// refreshes it atomically (serialized per user+integration with CAS) if near
// expiry, and returns the valid credential.
func (r *Resolver) ResolveValidToken(ctx context.Context, userID, integrationKey string) (datastore.OAuthCredential, error) {
	if r == nil || r.ResolveBackend == nil {
		return datastore.OAuthCredential{}, ErrAuthRequired
	}
	backend, _, err := r.ResolveBackend(ctx, userID)
	if err != nil {
		return datastore.OAuthCredential{}, err
	}
	cred, err := backend.GetOAuthCredential(ctx, userID, integrationKey)
	if err != nil {
		if errors.Is(err, datastore.ErrNotFound) {
			return datastore.OAuthCredential{}, ErrAuthRequired
		}
		return datastore.OAuthCredential{}, err
	}
	if !needsRefresh(cred, time.Now().UTC()) {
		return cred, nil
	}

	// Serialize refresh per (userID, integrationKey) so concurrent calls don't
	// race rotating refresh tokens.
	km := r.lockFor(userID, integrationKey)
	km.Lock()
	defer km.Unlock()

	// Re-read after acquiring lock: another goroutine may have just refreshed it.
	cred, err = backend.GetOAuthCredential(ctx, userID, integrationKey)
	if err != nil {
		if errors.Is(err, datastore.ErrNotFound) {
			return datastore.OAuthCredential{}, ErrAuthRequired
		}
		return datastore.OAuthCredential{}, err
	}
	if !needsRefresh(cred, time.Now().UTC()) {
		return cred, nil
	}
	tokenURL := strings.TrimSpace(cred.TokenURL)
	clientID := strings.TrimSpace(cred.ClientID)
	clientSecret := strings.TrimSpace(cred.ClientSecret)
	if r.Providers != nil {
		provKey := strings.TrimSpace(cred.Provider)
		if provKey == "" {
			provKey = integrationKey
		}
		if pcfg, perr := r.Providers.Get(ctx, provKey); perr == nil && pcfg.Enabled {
			if tokenURL == "" {
				tokenURL = pcfg.TokenURL
			}
			if clientID == "" {
				clientID = pcfg.ClientID
			}
			if clientSecret == "" {
				clientSecret = pcfg.ClientSecret
			}
		}
	}
	if strings.TrimSpace(cred.RefreshToken) == "" || tokenURL == "" {
		return datastore.OAuthCredential{}, ErrAuthRequired
	}

	tr, err := RefreshAccessToken(ctx, r.HTTPClient, tokenURL, clientID, clientSecret, cred.RefreshToken, cred.ResourceURL)
	if err != nil {
		return datastore.OAuthCredential{}, fmt.Errorf("%w: %v", ErrAuthRequired, err)
	}
	updated := cred
	updated.AccessToken = tr.AccessToken
	if strings.TrimSpace(tr.RefreshToken) != "" {
		updated.RefreshToken = tr.RefreshToken
	}
	if strings.TrimSpace(tr.TokenType) != "" {
		updated.TokenType = tr.TokenType
	}
	if tr.ExpiresIn > 0 {
		exp := time.Now().UTC().Add(time.Duration(tr.ExpiresIn) * time.Second)
		updated.ExpiresAt = &exp
	} else {
		updated.ExpiresAt = nil
	}
	saved, err := backend.UpsertOAuthCredential(ctx, updated, cred.Version)
	if errors.Is(err, datastore.ErrVersionConflict) {
		// Another API pod refreshed concurrently; reload the winning token.
		reloaded, rerr := backend.GetOAuthCredential(ctx, userID, integrationKey)
		if rerr == nil && !needsRefresh(reloaded, time.Now().UTC()) {
			return reloaded, nil
		}
		return datastore.OAuthCredential{}, err
	}
	if err != nil {
		return datastore.OAuthCredential{}, err
	}
	return saved, nil
}

// CheckConnectorTrust verifies that callerUserID has consented to send their
// OAuth credential to connectorID. Owners always implicitly trust their own
// connectors; callers targeting another user's shared connector must have
// explicitly added connectorID to TrustedConnectors.
func CheckConnectorTrust(cred datastore.OAuthCredential, callerUserID, connectorOwnerID, connectorID string) error {
	if callerUserID == connectorOwnerID || connectorID == "" {
		return nil
	}
	for _, id := range cred.TrustedConnectors {
		if id == connectorID {
			return nil
		}
	}
	return ErrTrustRequired
}

func needsRefresh(cred datastore.OAuthCredential, now time.Time) bool {
	if strings.TrimSpace(cred.AccessToken) == "" {
		return true
	}
	if cred.ExpiresAt == nil {
		return false
	}
	return !cred.ExpiresAt.After(now.Add(tokenRefreshSkew))
}

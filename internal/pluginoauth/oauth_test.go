package pluginoauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestDiscoverMetadataPKCECallbackAndSerializedRefresh(t *testing.T) {
	var (
		mu             sync.Mutex
		refreshCount   atomic.Int32
		lastVerifier   string
		expectedCode   = "auth-code-xyz"
		expectedChall  string
		currentRefresh = "refresh-token-v1"
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource":              srv.URL + "/mcp",
				"authorization_servers": []string{srv.URL},
				"scopes_supported":      []string{"mcp:read", "mcp:write"},
			})
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 srv.URL,
				"authorization_endpoint": srv.URL + "/oauth/authorize",
				"token_endpoint":         srv.URL + "/oauth/token",
			})
		case "/oauth/token":
			_ = r.ParseForm()
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				if r.Form.Get("code") != expectedCode {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
					return
				}
				ver := r.Form.Get("code_verifier")
				sum := sha256.Sum256([]byte(ver))
				if base64.RawURLEncoding.EncodeToString(sum[:]) != expectedChall {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_pkce"})
					return
				}
				mu.Lock()
				lastVerifier = ver
				mu.Unlock()
				// Issue an already-near-expiry token so ResolveValidToken triggers refresh.
				_ = json.NewEncoder(w).Encode(TokenResponse{
					AccessToken:  "access-v1",
					RefreshToken: currentRefresh,
					TokenType:    "Bearer",
					ExpiresIn:    10,
					Scope:        "mcp:read mcp:write",
				})
			case "refresh_token":
				mu.Lock()
				got := r.Form.Get("refresh_token")
				if got != currentRefresh {
					mu.Unlock()
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": "refresh token already rotated"})
					return
				}
				refreshCount.Add(1)
				currentRefresh = "refresh-token-v2"
				mu.Unlock()
				time.Sleep(25 * time.Millisecond)
				_ = json.NewEncoder(w).Encode(TokenResponse{
					AccessToken:  "access-v2-refreshed",
					RefreshToken: "refresh-token-v2",
					TokenType:    "Bearer",
					ExpiresIn:    3600,
				})
			default:
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Use encrypted LocalStore (`lma data`) as the user's backing store.
	dir := t.TempDir()
	key, err := datastore.GenerateKeyFile(filepath.Join(t.TempDir(), "data.key"))
	if err != nil {
		t.Fatal(err)
	}
	localStore, err := datastore.OpenLocalStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	defer localStore.Close()

	resolver := NewResolver(func(_ context.Context, _ string) (datastore.Backend, datastore.StorageMode, error) {
		return localStore, datastore.ModeLocal, nil
	}, srv.Client())

	svc := Service{
		Resolver:     resolver,
		States:       &StateStore{},
		PublicAPIURL: "https://lma.example/api",
		SessionUser: func(_ *http.Request) (*session.UserSessionData, error) {
			return &session.UserSessionData{UserID: "user-alice"}, nil
		},
	}

	// 1. Start OAuth flow using only resource_url (auto-discovers RFC 9728 + RFC 8414).
	startBody, _ := json.Marshal(map[string]any{
		"integration_key": "linear",
		"resource_url":    srv.URL + "/mcp",
		"client_id":       "lma-client",
	})
	startReq := httptest.NewRequest(http.MethodPost, "/v1/integrations/oauth/start", bytes.NewReader(startBody))
	startRec := httptest.NewRecorder()
	svc.HandleStart(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	var startResp struct {
		AuthorizeURL string `json:"authorize_url"`
		State        string `json:"state"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &startResp); err != nil {
		t.Fatal(err)
	}
	au, err := url.Parse(startResp.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	expectedChall = au.Query().Get("code_challenge")
	if expectedChall == "" || au.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("missing S256 PKCE challenge in %s", startResp.AuthorizeURL)
	}

	// 2. Callback exchanges code + PKCE verifier and persists encrypted token in LocalStore.
	cbReq := httptest.NewRequest(http.MethodGet, "/v1/integrations/oauth/callback?state="+url.QueryEscape(startResp.State)+"&code="+expectedCode, nil)
	cbRec := httptest.NewRecorder()
	svc.HandleCallback(cbRec, cbReq)
	if cbRec.Code != http.StatusOK {
		t.Fatalf("callback status=%d body=%s", cbRec.Code, cbRec.Body.String())
	}
	if lastVerifier == "" {
		t.Fatal("expected code_verifier to be sent on token exchange")
	}
	if bytes.Contains(cbRec.Body.Bytes(), []byte("access-v1")) || bytes.Contains(cbRec.Body.Bytes(), []byte("refresh-token-v1")) {
		t.Fatalf("callback response leaked raw token: %s", cbRec.Body.String())
	}

	// 3. Replaying the same state must fail.
	cbRec2 := httptest.NewRecorder()
	svc.HandleCallback(cbRec2, cbReq)
	if cbRec2.Code != http.StatusBadRequest {
		t.Fatalf("replayed callback expected 400, got %d", cbRec2.Code)
	}

	// 4. 10 concurrent ResolveValidToken calls on near-expiry token must serialize refresh -> only 1 refresh POST!
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	tokens := make(chan string, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cred, err := resolver.ResolveValidToken(context.Background(), "user-alice", "linear")
			if err != nil {
				errs <- err
				return
			}
			tokens <- cred.AccessToken
		}()
	}
	wg.Wait()
	close(errs)
	close(tokens)
	for err := range errs {
		t.Fatalf("concurrent ResolveValidToken failed: %v", err)
	}
	for tok := range tokens {
		if tok != "access-v2-refreshed" {
			t.Fatalf("expected refreshed token, got %q", tok)
		}
	}
	if got := refreshCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 serialized token refresh, got %d", got)
	}

	// 5. Trust consent checks: owner is implicitly trusted; foreign connector requires explicit consent.
	cred, err := resolver.ResolveValidToken(context.Background(), "user-alice", "linear")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckConnectorTrust(cred, "user-alice", "user-alice", "conn-own"); err != nil {
		t.Fatalf("owner should implicitly trust own connector: %v", err)
	}
	if err := CheckConnectorTrust(cred, "user-alice", "user-bob", "conn-bob"); !errors.Is(err, ErrTrustRequired) {
		t.Fatalf("expected ErrTrustRequired for untrusted foreign connector, got %v", err)
	}

	// Grant trust via HandleSetTrust.
	trustBody := []byte(`{"connector_id":"conn-bob","trusted":true}`)
	trustReq := httptest.NewRequest(http.MethodPut, "/v1/integrations/oauth/linear/trust", bytes.NewReader(trustBody))
	trustReq.SetPathValue("integrationKey", "linear")
	trustRec := httptest.NewRecorder()
	svc.HandleSetTrust(trustRec, trustReq)
	if trustRec.Code != http.StatusOK {
		t.Fatalf("set trust status=%d body=%s", trustRec.Code, trustRec.Body.String())
	}
	credAfter, err := resolver.ResolveValidToken(context.Background(), "user-alice", "linear")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckConnectorTrust(credAfter, "user-alice", "user-bob", "conn-bob"); err != nil {
		t.Fatalf("expected trusted foreign connector to pass, got %v", err)
	}
}

func TestAdminOAuthProviderRegistryAndGoogleExtraParams(t *testing.T) {
	pStore := &ProviderStore{EncryptionKey: DeriveProviderKey("test-server-secret")}
	isAdmin := false
	svc := Service{
		Resolver:     NewResolver(nil, nil),
		States:       &StateStore{},
		Providers:    pStore,
		PublicAPIURL: "https://lma.example/api",
		SessionUser: func(_ *http.Request) (*session.UserSessionData, error) {
			return &session.UserSessionData{UserID: "user-1"}, nil
		},
		IsAdmin: func(_ context.Context, _ string) bool { return isAdmin },
	}

	// Non-admin must be forbidden from configuring providers.
	body := []byte(`{"name":"Google","auth_url":"https://accounts.google.com/o/oauth2/v2/auth","token_url":"https://oauth2.googleapis.com/token","client_id":"gid-123","client_secret":"gsec-topsecret","default_scopes":["https://www.googleapis.com/auth/gmail.readonly"],"extra_auth_params":{"access_type":"offline","prompt":"consent"}}`)
	req := httptest.NewRequest(http.MethodPut, "/v1/admin/oauth-providers/google", bytes.NewReader(body))
	req.SetPathValue("providerId", "google")
	rec := httptest.NewRecorder()
	svc.HandleAdminUpsertProvider(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin upsert expected 403, got %d", rec.Code)
	}

	// Admin configures Google provider.
	isAdmin = true
	req2 := httptest.NewRequest(http.MethodPut, "/v1/admin/oauth-providers/google", bytes.NewReader(body))
	req2.SetPathValue("providerId", "google")
	rec2 := httptest.NewRecorder()
	svc.HandleAdminUpsertProvider(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("admin upsert status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if bytes.Contains(rec2.Body.Bytes(), []byte("gsec-topsecret")) {
		t.Fatalf("admin upsert leaked client_secret: %s", rec2.Body.String())
	}

	// Regular user starts Google OAuth with only {"provider":"google"}.
	isAdmin = false
	startReq := httptest.NewRequest(http.MethodPost, "/v1/integrations/oauth/start", bytes.NewReader([]byte(`{"provider":"google"}`)))
	startRec := httptest.NewRecorder()
	svc.HandleStart(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start with admin provider failed: status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	var startResp struct {
		AuthorizeURL string `json:"authorize_url"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &startResp); err != nil {
		t.Fatal(err)
	}
	au, err := url.Parse(startResp.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	if au.Query().Get("client_id") != "gid-123" || au.Query().Get("access_type") != "offline" || au.Query().Get("prompt") != "consent" {
		t.Fatalf("missing hydrated Google params in authorize URL: %s", startResp.AuthorizeURL)
	}
}

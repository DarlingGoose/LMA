package apiserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
)

func TestExternalAppsOAuthPKCESharedIntersectionAndJPNLearningFixture(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("k", 48)
	peerSecret := strings.Repeat("m", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "apps-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "apps-pod-b", sessionSecret, peerSecret, 60)

	_, aliceConn1, aliceTok1, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_apps", "AliceAppsPass!2026")
	aliceConn2, _ := issueExtraDeviceToken(t, urlA, aliceCookies)
	_, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_apps", "BobAppsPass!2026")

	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.6.0"}`))
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest","digest":"sha256:app1","size":1024},{"name":"qwen2.5:7b","digest":"sha256:app2","size":1024}]}`))
		case "/api/ps":
			_, _ = w.Write([]byte(`{"models":[]}`))
		case "/api/chat":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"JPN_LEARNING_VIA_LMA_OK"},"done":true}` + "\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeOllama.Close()

	connected := make(chan int64, 2)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       aliceConn1,
		Token:             aliceTok1,
		DeviceName:        "alice-gpu-app",
		EnableOllama:      true,
		OllamaURL:         fakeOllama.URL,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(g int64) { connected <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = agent.Run(ctx) }()
	<-connected
	time.Sleep(250 * time.Millisecond)

	httpClient := &http.Client{Timeout: 15 * time.Second}
	doJSON := func(method, target string, cookies []*http.Cookie, bearer string, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, target, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		} else {
			req.Header.Set("Origin", "https://lma.darlinggoose.com")
			for _, c := range cookies {
				req.AddCookie(c)
			}
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	// 1. Register jpn-learning as a confidential OAuth app on Pod A.
	status, body := doJSON(http.MethodPost, urlA+"/v1/apps", aliceCookies, "", map[string]any{
		"name":          "jpn-learning",
		"publisher":     "DarlingGoose",
		"client_type":   "confidential",
		"redirect_uris": []string{"https://jpn.darlinggoose.com/oauth/callback"},
	})
	if status != http.StatusCreated {
		t.Fatalf("register app status=%d body=%s", status, string(body))
	}
	var regResp struct {
		App struct {
			ID string `json:"id"`
		} `json:"app"`
		ClientSecret string `json:"client_secret"`
	}
	_ = json.Unmarshal(body, &regResp)
	if regResp.App.ID == "" || regResp.ClientSecret == "" {
		t.Fatalf("missing app id or secret: %s", string(body))
	}

	// 2. Alice consents to jpn-learning for aliceConn1 + ONLY llama3:latest with S256 PKCE.
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	// Redirect URI mismatch must be rejected!
	status, _ = doJSON(http.MethodPost, urlA+"/v1/oauth/authorize", aliceCookies, "", map[string]any{
		"app_id":                regResp.App.ID,
		"redirect_uri":          "https://evil.example.com/cb",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"connector_id":          aliceConn1,
		"model_allowlist":       []string{"llama3:latest"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("redirect mismatch expected 400, got %d", status)
	}

	// Valid consent.
	status, body = doJSON(http.MethodPost, urlA+"/v1/oauth/authorize", aliceCookies, "", map[string]any{
		"app_id":                regResp.App.ID,
		"redirect_uri":          "https://jpn.darlinggoose.com/oauth/callback",
		"state":                 "state-123",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"connector_id":          aliceConn1,
		"model_allowlist":       []string{"llama3:latest"},
		"daily_runtime_minutes": 10,
	})
	if status != http.StatusOK {
		t.Fatalf("authorize status=%d body=%s", status, string(body))
	}
	var authResp struct {
		Code  string `json:"code"`
		Grant struct {
			ID string `json:"id"`
		} `json:"grant"`
	}
	_ = json.Unmarshal(body, &authResp)

	// Wrong PKCE verifier fails and consumes the single-use code!
	status, _ = doJSON(http.MethodPost, urlB+"/v1/oauth/token", nil, "", map[string]any{
		"grant_type":    "authorization_code",
		"client_id":     regResp.App.ID,
		"client_secret": regResp.ClientSecret,
		"code":          authResp.Code,
		"redirect_uri":  "https://jpn.darlinggoose.com/oauth/callback",
		"code_verifier": strings.Repeat("x", 50),
	})
	if status != http.StatusBadRequest {
		t.Fatalf("PKCE mismatch expected 400, got %d", status)
	}
	// Reusing the already-consumed code also fails!
	status, _ = doJSON(http.MethodPost, urlB+"/v1/oauth/token", nil, "", map[string]any{
		"grant_type":    "authorization_code",
		"client_id":     regResp.App.ID,
		"client_secret": regResp.ClientSecret,
		"code":          authResp.Code,
		"redirect_uri":  "https://jpn.darlinggoose.com/oauth/callback",
		"code_verifier": verifier,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("reused code expected 400, got %d", status)
	}

	// Issue fresh valid code & exchange on Pod B.
	status, body = doJSON(http.MethodPost, urlA+"/v1/oauth/authorize", aliceCookies, "", map[string]any{
		"app_id":                regResp.App.ID,
		"redirect_uri":          "https://jpn.darlinggoose.com/oauth/callback",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"connector_id":          aliceConn1,
		"model_allowlist":       []string{"llama3:latest"},
		"daily_runtime_minutes": 10,
	})
	_ = json.Unmarshal(body, &authResp)
	status, body = doJSON(http.MethodPost, urlB+"/v1/oauth/token", nil, "", map[string]any{
		"grant_type":    "authorization_code",
		"client_id":     regResp.App.ID,
		"client_secret": regResp.ClientSecret,
		"code":          authResp.Code,
		"redirect_uri":  "https://jpn.darlinggoose.com/oauth/callback",
		"code_verifier": verifier,
	})
	if status != http.StatusOK {
		t.Fatalf("token exchange status=%d body=%s", status, string(body))
	}
	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.Unmarshal(body, &tokResp)

	// 3. CLI device token MUST NOT be accepted as an external app bearer token!
	status, _ = doJSON(http.MethodGet, urlB+"/v1/ext/connectors", nil, aliceTok1, nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("CLI device token on /v1/ext/connectors expected 401, got %d", status)
	}

	// 4. jpn-learning discovers ONLY aliceConn1 + llama3:latest on Pod B and streams inference!
	status, body = doJSON(http.MethodGet, urlB+"/v1/ext/connectors", nil, tokResp.AccessToken, nil)
	if status != http.StatusOK || !strings.Contains(string(body), "llama3:latest") || strings.Contains(string(body), "qwen2.5:7b") || strings.Contains(string(body), aliceConn2) {
		t.Fatalf("ext connector discovery leaked/missed: status=%d body=%s", status, string(body))
	}
	status, body = doJSON(http.MethodPost, urlB+"/v1/ext/inference/stream", nil, tokResp.AccessToken, map[string]any{
		"connector_id": aliceConn1,
		"model":        "llama3:latest",
		"messages":     []map[string]string{{"role": "user", "content": "Konnichiwa"}},
	})
	if status != http.StatusOK || !strings.Contains(string(body), "JPN_LEARNING_VIA_LMA_OK") {
		t.Fatalf("ext inference stream failed: status=%d body=%s", status, string(body))
	}

	// Unlisted model & second connector are rejected (403).
	status, _ = doJSON(http.MethodPost, urlB+"/v1/ext/inference/stream", nil, tokResp.AccessToken, map[string]any{
		"connector_id": aliceConn1,
		"model":        "qwen2.5:7b",
		"messages":     []map[string]string{{"role": "user", "content": "no"}},
	})
	if status != http.StatusForbidden {
		t.Fatalf("unlisted model expected 403, got %d", status)
	}
	status, _ = doJSON(http.MethodPost, urlB+"/v1/ext/inference/stream", nil, tokResp.AccessToken, map[string]any{
		"connector_id": aliceConn2,
		"model":        "llama3:latest",
		"messages":     []map[string]string{{"role": "user", "content": "no"}},
	})
	if status != http.StatusForbidden {
		t.Fatalf("ungranted second connector expected 403, got %d", status)
	}

	// 5. Refresh token rotation: succeeds once, replaying old refresh token fails (401)!
	status, body = doJSON(http.MethodPost, urlA+"/v1/oauth/token", nil, "", map[string]any{
		"grant_type":    "refresh_token",
		"client_id":     regResp.App.ID,
		"client_secret": regResp.ClientSecret,
		"refresh_token": tokResp.RefreshToken,
	})
	if status != http.StatusOK {
		t.Fatalf("refresh rotation status=%d body=%s", status, string(body))
	}
	status, _ = doJSON(http.MethodPost, urlB+"/v1/oauth/token", nil, "", map[string]any{
		"grant_type":    "refresh_token",
		"client_id":     regResp.App.ID,
		"client_secret": regResp.ClientSecret,
		"refresh_token": tokResp.RefreshToken, // replay old rotated token
	})
	if status != http.StatusUnauthorized {
		t.Fatalf("replayed refresh token expected 401, got %d", status)
	}

	// 6. Shared connector + app delegation: Alice shares aliceConn1 with Bob with allow_app_use=true;
	// Bob authorizes jpn-learning -> succeeds; Alice revokes share -> Bob's app token immediately fails!
	status, body = doJSON(http.MethodPost, urlA+"/v1/shares", aliceCookies, "", map[string]any{
		"connector_id":       aliceConn1,
		"recipient_username": "bob_apps",
		"model_allowlist":    []string{"llama3:latest"},
		"capabilities": map[string]any{
			"model.use": map[string]bool{"enabled": true, "allow_app_use": true},
		},
		"daily_runtime_minutes": 10,
	})
	if status != http.StatusCreated {
		t.Fatalf("alice share with allow_app_use failed: status=%d body=%s", status, string(body))
	}
	var shareResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &shareResp)
	status, _ = doJSON(http.MethodPost, urlB+"/v1/shares/"+shareResp.ID+"/respond", bobCookies, "", map[string]string{"decision": "accept"})
	if status != http.StatusOK {
		t.Fatalf("bob accept share status=%d", status)
	}
	status, body = doJSON(http.MethodPost, urlB+"/v1/oauth/authorize", bobCookies, "", map[string]any{
		"app_id":                regResp.App.ID,
		"redirect_uri":          "https://jpn.darlinggoose.com/oauth/callback",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"connector_id":          aliceConn1,
		"model_allowlist":       []string{"llama3:latest"},
		"daily_runtime_minutes": 10,
	})
	if status != http.StatusOK {
		t.Fatalf("bob authorize app on shared connector status=%d body=%s", status, string(body))
	}
	var bobAuth struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &bobAuth)
	status, body = doJSON(http.MethodPost, urlA+"/v1/oauth/token", nil, "", map[string]any{
		"grant_type":    "authorization_code",
		"client_id":     regResp.App.ID,
		"client_secret": regResp.ClientSecret,
		"code":          bobAuth.Code,
		"redirect_uri":  "https://jpn.darlinggoose.com/oauth/callback",
		"code_verifier": verifier,
	})
	var bobTok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(body, &bobTok)
	status, body = doJSON(http.MethodPost, urlB+"/v1/ext/inference/stream", nil, bobTok.AccessToken, map[string]any{
		"connector_id": aliceConn1,
		"model":        "llama3:latest",
		"messages":     []map[string]string{{"role": "user", "content": "Hi via Bob's app"}},
	})
	if status != http.StatusOK || !strings.Contains(string(body), "JPN_LEARNING_VIA_LMA_OK") {
		t.Fatalf("bob app inference on shared connector failed: status=%d body=%s", status, string(body))
	}

	// Alice revokes share on Pod A -> Bob's app token immediately rejected (403) on Pod B!
	status, _ = doJSON(http.MethodDelete, urlA+"/v1/shares/"+shareResp.ID, aliceCookies, "", nil)
	if status != http.StatusOK {
		t.Fatalf("revoke share status=%d", status)
	}
	status, _ = doJSON(http.MethodPost, urlB+"/v1/ext/inference/stream", nil, bobTok.AccessToken, map[string]any{
		"connector_id": aliceConn1,
		"model":        "llama3:latest",
		"messages":     []map[string]string{{"role": "user", "content": "Should fail after share revoke"}},
	})
	if status != http.StatusForbidden {
		t.Fatalf("bob app after owner share revoke expected 403, got %d", status)
	}
}

package apiserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/mcp"
)

// TestHelperMCPGatewayStdio runs as a real subprocess launched by an MCP stdio
// client, executing mcp.Gateway.ServeStdio against the live LMA API pod.
func TestHelperMCPGatewayStdio(t *testing.T) {
	if os.Getenv("LMA_APISERVER_TEST_GATEWAY") != "1" {
		return
	}
	gw, err := mcp.NewGateway(mcp.GatewayConfig{
		ServerURL:     os.Getenv("LMA_TEST_GW_SERVER"),
		AccessToken:   os.Getenv("LMA_TEST_GW_TOKEN"),
		Scope:         os.Getenv("LMA_TEST_GW_SCOPE"),
		ConnectorID:   os.Getenv("LMA_TEST_GW_CONNECTOR"),
		ClientVersion: "test-gateway-1.0",
		Timeout:       10 * time.Second,
		Logger:        slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := gw.ServeStdio(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestLocalMCPGatewayEndToEndPolicyAndRevocation(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "gw-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "gw-pod-b", sessionSecret, peerSecret, 60)

	// Alice has a publishing connector (devA) AND a separate gateway device token (devGW).
	_, devA, tokA, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_gw", "AliceGwPass!2026")
	// Issue a second device token for Alice's desktop MCP gateway (distinct from the connector token).
	_, gwToken := issueExtraDeviceToken(t, urlA, aliceCookies)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := mcp.NewManager(mcp.Config{
		Servers: []mcp.ServerConfig{
			{
				ID:        "remote-calc",
				Name:      "Remote Calc MCP",
				Transport: mcp.TransportStdio,
				Command:   exe,
				Args:      []string{"-test.run=TestHelperApiserverMCPStdio"},
				Env: map[string]string{
					"LMA_APISERVER_TEST_MCP": "1",
				},
			},
		},
	}, "test-1.0", slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	// Connector connects to Pod A.
	connected := make(chan int64, 2)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       devA,
		Token:             tokA,
		DeviceName:        "alice-remote-host",
		MCPManager:        mgr,
		Capacity:          4,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(g int64) { connected <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	agentCtx, cancelAgent := context.WithCancel(context.Background())
	defer cancelAgent()
	go func() { _ = agent.Run(agentCtx) }()
	<-connected

	// 1. A real MCP stdio client launches the gateway talking to Pod B (cross-pod forwarding!).
	client := mcp.NewClient(mcp.ServerConfig{
		ID:        "lma-local-gw",
		Name:      "LMA Local Gateway",
		Transport: mcp.TransportStdio,
		Command:   exe,
		Args:      []string{"-test.run=TestHelperMCPGatewayStdio"},
		Env: map[string]string{
			"LMA_APISERVER_TEST_GATEWAY": "1",
			"LMA_TEST_GW_SERVER":         urlB,
			"LMA_TEST_GW_TOKEN":          gwToken,
			"LMA_TEST_GW_CONNECTOR":      devA,
		},
	}, "desktop-client-1.0", slog.New(slog.NewJSONHandler(io.Discard, nil)), nil)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := client.Start(ctx); err != nil {
		t.Fatalf("gateway Start: %v", err)
	}
	if protoVer := client.ProtocolVersion(); protoVer != mcp.PinnedProtocolVersion {
		t.Fatalf("gateway protocolVersion = %q, want %q", protoVer, mcp.PinnedProtocolVersion)
	}

	// 2. Discover remote tools through the local MCP gateway.
	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("gateway ListTools: %v", err)
	}
	foundSum := false
	for _, tool := range tools {
		if tool.Name == "remote-calc__sum" {
			foundSum = true
			if !strings.Contains(string(tool.InputSchema), `"number"`) {
				t.Fatalf("tool inputSchema not preserved: %s", string(tool.InputSchema))
			}
		}
	}
	if !foundSum {
		t.Fatalf("expected remote-calc__sum in discovered tools, got %+v", tools)
	}

	// 3. Invoke remote tool through the local MCP gateway and verify structured result.
	res, err := client.CallTool(ctx, "remote-calc__sum", map[string]any{"x": 19, "y": 23})
	if err != nil {
		t.Fatalf("gateway CallTool sum: %v", err)
	}
	if res.IsError || res.StructuredContent["total"] != float64(42) {
		t.Fatalf("unexpected tool result: %+v", res)
	}

	// 4. Server-side policy still applies even when local client has a cached/stale schema:
	//    a) Invalid arguments rejected server-side.
	if _, err := client.CallTool(ctx, "remote-calc__sum", map[string]any{"x": "not-a-number", "y": 1}); err == nil || !strings.Contains(err.Error(), "invalid arguments") {
		t.Fatalf("expected server-side invalid arguments error, got %v", err)
	}

	//    b) Owner disables the tool via server policy -> cached local call immediately denied.
	httpClient := &http.Client{Timeout: 10 * time.Second}
	setPolicy := func(allowed bool) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"connector_id": devA, "allowed": allowed})
		req, _ := http.NewRequest(http.MethodPut, urlA+"/v1/mcp/servers/remote-calc/tools/sum/policy", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		for _, c := range aliceCookies {
			req.AddCookie(c)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("set policy allowed=%v status=%d", allowed, resp.StatusCode)
		}
	}
	setPolicy(false)
	if _, err := client.CallTool(ctx, "remote-calc__sum", map[string]any{"x": 1, "y": 2}); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("expected forbidden after server policy disabled tool, got %v", err)
	}
	setPolicy(true)

	//    c) Verify gateway token CANNOT access browser-only management routes (/user, /v1/mcp/grants).
	for _, path := range []string{"/user", "/v1/mcp/grants", "/v1/mcp/audit"} {
		req, _ := http.NewRequest(http.MethodGet, urlB+path, nil)
		req.Header.Set("Authorization", "Bearer "+gwToken)
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("gateway token on browser route %s: status=%d, want 401", path, resp.StatusCode)
		}
	}

	// 5. Logout / revocation immediately prevents new calls from the already-running gateway.
	revReq, _ := http.NewRequest(http.MethodDelete, urlA+"/v1/auth/cli/token", nil)
	revReq.Header.Set("Authorization", "Bearer "+gwToken)
	revResp, err := httpClient.Do(revReq)
	if err != nil {
		t.Fatal(err)
	}
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke gateway token status = %d, want 204", revResp.StatusCode)
	}

	if _, err := client.CallTool(ctx, "remote-calc__sum", map[string]any{"x": 5, "y": 5}); err == nil || !strings.Contains(err.Error(), "authentication failed or token revoked") {
		t.Fatalf("expected auth revoked error after logout, got %v", err)
	}
	if _, err := client.ListTools(ctx); err == nil || !strings.Contains(err.Error(), "authentication failed or token revoked") {
		t.Fatalf("expected auth revoked error on ListTools after logout, got %v", err)
	}
}

func issueExtraDeviceToken(t *testing.T, baseURL string, cookies []*http.Cookie) (string, string) {
	t.Helper()
	// Reuse the same PKCE flow as registerUserAndDevice to mint a second device token.
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	verifier := strings.Repeat("b", 43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	redirectURI := "http://127.0.0.1:41234/callback"
	authURL := fmt.Sprintf("%s/v1/auth/cli/authorize?client_id=lma-cli&redirect_uri=%s&state=0123456789abcdef&code_challenge=%s&code_challenge_method=S256",
		baseURL, redirectURI, challenge)
	getReq, _ := http.NewRequest(http.MethodGet, authURL, nil)
	for _, c := range cookies {
		getReq.AddCookie(c)
	}
	getResp, err := client.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	htmlBody, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET authorize status=%d body=%s", getResp.StatusCode, string(htmlBody))
	}
	reqID := extractInputValue(t, string(htmlBody), "request_id")
	csrf := extractInputValue(t, string(htmlBody), "csrf")

	form := fmt.Sprintf("request_id=%s&csrf=%s&decision=allow", reqID, csrf)
	postReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/auth/cli/authorize", strings.NewReader(form))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Origin", "https://lma.darlinggoose.com")
	for _, c := range cookies {
		postReq.AddCookie(c)
	}
	postResp, err := client.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST authorize status=%d", postResp.StatusCode)
	}
	loc := postResp.Header.Get("Location")
	idx := strings.Index(loc, "code=")
	if idx < 0 {
		t.Fatalf("missing code in redirect %q", loc)
	}
	code := loc[idx+5:]
	if amp := strings.IndexByte(code, '&'); amp >= 0 {
		code = code[:amp]
	}

	tokBody, _ := json.Marshal(map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "lma-cli",
		"code":          code,
		"code_verifier": verifier,
		"redirect_uri":  redirectURI,
	})
	tokResp, err := client.Post(baseURL+"/v1/auth/cli/token", "application/json", bytes.NewReader(tokBody))
	if err != nil {
		t.Fatal(err)
	}
	defer tokResp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
		ConnectorID string `json:"connector_id"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&tok); err != nil {
		t.Fatal(err)
	}
	if tokResp.StatusCode != http.StatusOK || tok.AccessToken == "" {
		t.Fatalf("token exchange failed: status=%d", tokResp.StatusCode)
	}
	return tok.ConnectorID, tok.AccessToken
}

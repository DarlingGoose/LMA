package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/mcp"
)

func startMCPRegistryPod(t *testing.T, dsn, podID, sessionSecret, peerSecret string, rateLimit int) (*Runtime, string) {
	t.Helper()
	port := freePort(t)
	origin, _ := url.Parse("https://lma.darlinggoose.com")
	peerURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	rt, err := Build(ctx, Config{
		Listen:             fmt.Sprintf("0.0.0.0:%d", port),
		Port:               port,
		PublicURL:          origin,
		DSN:                dsn,
		RBACDatabase:       "lma_rbac",
		OAuthDatabase:      "lma_oauth",
		SessionSecret:      sessionSecret,
		PeerSecret:         peerSecret,
		PodID:              podID,
		PeerURL:            peerURL,
		HeartbeatInterval:  200 * time.Millisecond,
		LeaseTTL:           1500 * time.Millisecond,
		MCPRateLimitPerMin: rateLimit,
		RegistrationMode:   RegistrationModeOpen,
		Logger:             slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("Build pod %s: %v", podID, err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	go func() { _ = rt.Server.Run(ctx) }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(peerURL + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return rt, peerURL
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pod %s did not become ready", podID)
	return nil, ""
}

func TestSharedMCPRegistryGrantsSchemaIdempotencyAuditAndExpiry(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "reg-pod-a", sessionSecret, peerSecret, 20)
	_, urlB := startMCPRegistryPod(t, dsn, "reg-pod-b", sessionSecret, peerSecret, 20)

	_, devID, devToken, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_reg", "AliceRegPass!2026")
	bobUserID, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_reg", "BobRegPass!2026")

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := mcp.NewManager(mcp.Config{
		Servers: []mcp.ServerConfig{
			{
				ID:        "shared-calc",
				Name:      "Shared Calc MCP",
				Transport: mcp.TransportStdio,
				Command:   exe,
				Args:      []string{"-test.run=TestHelperApiserverMCPStdio"},
				Env: map[string]string{
					"LMA_APISERVER_TEST_MCP": "1",
					"SUPER_SECRET_KEY":       "never-in-audit-secret-999",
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

	connected := make(chan int64, 2)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       devID,
		Token:             devToken,
		DeviceName:        "alice-mcp-box",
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

	client := &http.Client{Timeout: 10 * time.Second}
	doReq := func(method, target string, cookies []*http.Cookie, body any, headers map[string]string) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, target, rdr)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("Origin", "https://lma.darlinggoose.com")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, target, err)
		}
		return resp
	}

	// 1. Consistent catalog on both Pod A and Pod B for Alice; empty for Bob.
	for _, base := range []string{urlA, urlB} {
		r := doReq(http.MethodGet, base+"/v1/mcp/servers", aliceCookies, nil, nil)
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK || !strings.Contains(string(body), "shared-calc") {
			t.Fatalf("alice list on %s: status=%d body=%s", base, r.StatusCode, string(body))
		}
		br := doReq(http.MethodGet, base+"/v1/mcp/servers", bobCookies, nil, nil)
		bbody, _ := io.ReadAll(br.Body)
		br.Body.Close()
		if br.StatusCode != http.StatusOK || strings.Contains(string(bbody), "shared-calc") {
			t.Fatalf("bob should not see alice's servers on %s: %s", base, string(bbody))
		}
	}

	// 2. JSON Schema validation rejects invalid argument types BEFORE hitting connector.
	badArgs := doReq(http.MethodPost, urlB+"/v1/mcp/servers/shared-calc/tools/sum/call", aliceCookies, map[string]any{
		"arguments": map[string]any{"x": "not-a-number", "y": 5},
	}, nil)
	badBody, _ := io.ReadAll(badArgs.Body)
	badArgs.Body.Close()
	if badArgs.StatusCode != http.StatusBadRequest || !strings.Contains(string(badBody), "invalid_arguments") {
		t.Fatalf("invalid schema args: status=%d body=%s", badArgs.StatusCode, string(badBody))
	}

	// 3. Explicit grant from Alice to Bob for ONLY the "sum" tool.
	grantResp := doReq(http.MethodPost, urlA+"/v1/mcp/grants", aliceCookies, map[string]any{
		"connector_id": devID,
		"server_id":    "shared-calc",
		"tool_name":    "sum",
		"scope":        "user:" + bobUserID,
	}, nil)
	var grant mcp.ToolGrant
	_ = json.NewDecoder(grantResp.Body).Decode(&grant)
	grantResp.Body.Close()
	if grantResp.StatusCode != http.StatusCreated || grant.ID == "" {
		t.Fatalf("create grant failed: status=%d", grantResp.StatusCode)
	}

	// Bob now discovers ONLY "sum" (not "danger_delete") on Pod B!
	bobList := doReq(http.MethodGet, urlB+"/v1/mcp/servers", bobCookies, nil, nil)
	bobListBody, _ := io.ReadAll(bobList.Body)
	bobList.Body.Close()
	if !strings.Contains(string(bobListBody), `"sum"`) || strings.Contains(string(bobListBody), `"danger_delete"`) {
		t.Fatalf("bob should see only granted tool sum: %s", string(bobListBody))
	}

	// Bob calls "sum" through Pod B with Idempotency-Key -> succeeds and replays!
	call1 := doReq(http.MethodPost, urlB+"/v1/mcp/servers/shared-calc/tools/sum/call", bobCookies, map[string]any{
		"connector_id": devID,
		"arguments":    map[string]any{"x": 10, "y": 32},
	}, map[string]string{"Idempotency-Key": "idem-bob-1"})
	c1Body, _ := io.ReadAll(call1.Body)
	call1.Body.Close()
	if call1.StatusCode != http.StatusOK || call1.Header.Get("X-Request-ID") == "" || !strings.Contains(string(c1Body), `"total":42`) {
		t.Fatalf("bob granted call1 failed: status=%d reqID=%q body=%s", call1.StatusCode, call1.Header.Get("X-Request-ID"), string(c1Body))
	}

	// Replay same Idempotency-Key + same args -> cached replay.
	call2 := doReq(http.MethodPost, urlB+"/v1/mcp/servers/shared-calc/tools/sum/call", bobCookies, map[string]any{
		"connector_id": devID,
		"arguments":    map[string]any{"x": 10, "y": 32},
	}, map[string]string{"Idempotency-Key": "idem-bob-1"})
	call2.Body.Close()
	if call2.StatusCode != http.StatusOK || call2.Header.Get("X-Idempotent-Replay") != "true" {
		t.Fatalf("expected idempotent replay, got status=%d hdr=%q", call2.StatusCode, call2.Header.Get("X-Idempotent-Replay"))
	}

	// Same Idempotency-Key with DIFFERENT args -> 409 idempotency_conflict.
	conflict := doReq(http.MethodPost, urlB+"/v1/mcp/servers/shared-calc/tools/sum/call", bobCookies, map[string]any{
		"connector_id": devID,
		"arguments":    map[string]any{"x": 99, "y": 1},
	}, map[string]string{"Idempotency-Key": "idem-bob-1"})
	conflict.Body.Close()
	if conflict.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 idempotency_conflict, got %d", conflict.StatusCode)
	}

	// 4. Alice revokes Bob's grant while connector remains online -> Bob is immediately blocked!
	revResp := doReq(http.MethodDelete, urlA+"/v1/mcp/grants/"+grant.ID, aliceCookies, nil, nil)
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke grant status = %d", revResp.StatusCode)
	}
	bobAfterRevoke := doReq(http.MethodPost, urlB+"/v1/mcp/servers/shared-calc/tools/sum/call", bobCookies, map[string]any{
		"connector_id": devID,
		"arguments":    map[string]any{"x": 1, "y": 2},
	}, nil)
	bobAfterRevoke.Body.Close()
	if bobAfterRevoke.StatusCode != http.StatusForbidden {
		t.Fatalf("bob call after grant revoke status = %d, want 403", bobAfterRevoke.StatusCode)
	}

	// 5. Audit records who requested what, where it ran, outcome, and duration WITHOUT secrets/bodies.
	auditResp := doReq(http.MethodGet, urlB+"/v1/mcp/audit", bobCookies, nil, nil)
	auditBody, _ := io.ReadAll(auditResp.Body)
	auditResp.Body.Close()
	if auditResp.StatusCode != http.StatusOK || !strings.Contains(string(auditBody), `"shared-calc"`) || !strings.Contains(string(auditBody), `"sum"`) {
		t.Fatalf("audit response missing expected metadata: status=%d body=%s", auditResp.StatusCode, string(auditBody))
	}
	if strings.Contains(string(auditBody), "never-in-audit-secret-999") || strings.Contains(string(auditBody), `"total":42`) {
		t.Fatalf("audit leaked secret or result body: %s", string(auditBody))
	}

	// 6. Server disable/enable and deletion.
	disResp := doReq(http.MethodPatch, urlB+"/v1/mcp/servers/shared-calc", aliceCookies, map[string]any{"enabled": false}, nil)
	disResp.Body.Close()
	if disResp.StatusCode != http.StatusOK {
		t.Fatalf("disable server status = %d", disResp.StatusCode)
	}
	disCall := doReq(http.MethodPost, urlB+"/v1/mcp/servers/shared-calc/tools/sum/call", aliceCookies, map[string]any{
		"arguments": map[string]any{"x": 1, "y": 1},
	}, nil)
	disCall.Body.Close()
	if disCall.StatusCode != http.StatusForbidden {
		t.Fatalf("call to disabled server status = %d, want 403", disCall.StatusCode)
	}
	enResp := doReq(http.MethodPatch, urlB+"/v1/mcp/servers/shared-calc", aliceCookies, map[string]any{"enabled": true}, nil)
	enResp.Body.Close()

	// 7. Connector disconnect / lease expiry marks server offline on both pods.
	cancelAgent()
	time.Sleep(400 * time.Millisecond)
	afterDisc := doReq(http.MethodGet, urlB+"/v1/mcp/servers", aliceCookies, nil, nil)
	var discList struct {
		Items []mcp.APIServerView `json:"items"`
	}
	_ = json.NewDecoder(afterDisc.Body).Decode(&discList)
	afterDisc.Body.Close()
	if len(discList.Items) != 1 || discList.Items[0].Healthy {
		t.Fatalf("expected server to be marked offline after disconnect: %+v", discList.Items)
	}

	// 8. Delete server removes it from catalog.
	delResp := doReq(http.MethodDelete, urlB+"/v1/mcp/servers/shared-calc", aliceCookies, nil, nil)
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete server status = %d", delResp.StatusCode)
	}
	afterDel := doReq(http.MethodGet, urlA+"/v1/mcp/servers", aliceCookies, nil, nil)
	afterDelBody, _ := io.ReadAll(afterDel.Body)
	afterDel.Body.Close()
	if strings.Contains(string(afterDelBody), "shared-calc") {
		t.Fatalf("deleted server still listed on Pod A: %s", string(afterDelBody))
	}
}

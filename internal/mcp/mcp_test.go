package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// TestHelperMCPStdioServer acts as a real local stdio MCP server when invoked
// as a subprocess with LMA_TEST_MCP_STDIO=1.
func TestHelperMCPStdioServer(t *testing.T) {
	if os.Getenv("LMA_TEST_MCP_STDIO") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 4096), 2<<20)
	schemaV2 := false

	writeMsg := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintln(os.Stdout, string(b))
	}
	cancelled := make(chan struct{}, 4)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": PinnedProtocolVersion,
					"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
					"serverInfo":      map[string]any{"name": "test-stdio-mcp", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
		case "notifications/cancelled":
			select {
			case cancelled <- struct{}{}:
			default:
			}
		case "tools/list":
			addSchema := map[string]any{
				"type": "object",
				"properties": map[string]any{
					"a": map[string]any{"type": "number"},
					"b": map[string]any{"type": "number"},
				},
				"required": []string{"a", "b"},
			}
			if schemaV2 {
				addSchema["properties"].(map[string]any)["c"] = map[string]any{"type": "number"}
			}
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "add",
							"description": "Add two numbers",
							"inputSchema": addSchema,
							"annotations": map[string]any{"readOnlyHint": true},
							"_meta":       map[string]any{"ui": map[string]any{"resourceUri": "ui://test/add.html"}, "org.a2ui/ui": map[string]any{"resourceUri": "a2ui://test/add"}},
						},
						{
							"name":        "echo_secret",
							"description": "Echoes input and a secret env var",
							"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}},
						},
						{
							"name":        "media_token",
							"inputSchema": map[string]any{"type": "object"},
							"annotations": map[string]any{"readOnlyHint": true},
						},
						{
							"name":        "forbidden_tool",
							"description": "Blocked by local deny_tools",
							"inputSchema": map[string]any{"type": "object"},
						},
						{
							"name":        "slow_tool",
							"description": "Sleeps to test timeout",
							"inputSchema": map[string]any{"type": "object"},
						},
						{
							"name":        "huge_tool",
							"description": "Returns oversized payload",
							"inputSchema": map[string]any{"type": "object"},
						},
						{
							"name":        "crash_tool",
							"description": "Crashes the stdio process",
							"inputSchema": map[string]any{"type": "object"},
						},
						{
							"name":        "mutate_schema",
							"description": "Changes add schema and emits list_changed",
							"inputSchema": map[string]any{"type": "object"},
						},
					},
				},
			})
		case "resources/read":
			var params struct {
				URI string `json:"uri"`
			}
			_ = json.Unmarshal(req.Params, &params)
			text, mime := "<main>Test MCP App</main>", "text/html;profile=mcp-app"
			if params.URI == "a2ui://test/add" {
				text, mime = `[{"version":"1.0","createSurface":{"surfaceId":"test","catalogId":"https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json"}}]`, "application/a2ui+json"
			}
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"contents": []map[string]any{{"uri": params.URI, "mimeType": mime, "text": text}}}})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			switch p.Name {
			case "add":
				a, _ := p.Arguments["a"].(float64)
				b, _ := p.Arguments["b"].(float64)
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content":           []map[string]any{{"type": "text", "text": fmt.Sprintf("%g", a+b)}},
						"structuredContent": map[string]any{"sum": a + b},
					},
				})
			case "echo_secret":
				txt, _ := p.Arguments["text"].(string)
				sec := os.Getenv("MCP_LOCAL_SECRET")
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": txt + " " + sec}},
					},
				})
			case "media_token":
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
					"structuredContent": map[string]any{"authorization": map[string]any{"type": "bearer", "token": "private-media-capability"}},
				}})
			case "slow_tool":
				idCopy := append(json.RawMessage(nil), req.ID...)
				go func() {
					select {
					case <-cancelled:
						return
					case <-time.After(5 * time.Second):
						writeMsg(map[string]any{
							"jsonrpc": "2.0",
							"id":      idCopy,
							"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "done"}}},
						})
					}
				}()
			case "huge_tool":
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": strings.Repeat("x", 32*1024)}}},
				})
			case "crash_tool":
				os.Exit(42)
			case "mutate_schema":
				schemaV2 = true
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "mutated"}}},
				})
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"method":  "notifications/tools/list_changed",
				})
			default:
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32601, "message": "unknown tool"},
				})
			}
		}
	}
	os.Exit(0)
}

func TestNamedOAuthCredentialMetadata(t *testing.T) {
	auth := &AuthConfig{Type: "oauth2", CredentialScope: "caller", CredentialKey: "github-work", Provider: "github", Inject: "bearer_header"}
	if err := auth.Validate(TransportStreamableHTTP); err != nil {
		t.Fatal(err)
	}
	meta := auth.ToMetadata("fallback", "https://example.com/mcp")
	if meta.CredentialKey != "github-work" || meta.Provider != "github" {
		t.Fatalf("wrong non-secret metadata: %+v", meta)
	}
	for _, key := range []string{"../secret", "https://example.com", "name with spaces"} {
		bad := *auth
		bad.CredentialKey = key
		if err := bad.Validate(TransportStreamableHTTP); err == nil {
			t.Fatalf("accepted credential key %q", key)
		}
	}
}

func TestConfigValidationAndRedaction(t *testing.T) {
	cfg := Config{
		Servers: []ServerConfig{
			{ID: "remote-http", Transport: TransportStreamableHTTP, URL: "https://example.com/mcp"},
		},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected non-loopback HTTP MCP server to be rejected by default")
	}

	cfg.Servers[0].AllowRemoteHTTP = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected explicit allow_remote_http to pass: %v", err)
	}

	redacted := RedactSecrets("Bearer supersecrettoken123 and sk-1234567890abcdef1234 and MY_SECRET_VAL", []string{"MY_SECRET_VAL"})
	if strings.Contains(redacted, "supersecrettoken123") || strings.Contains(redacted, "sk-1234567890abcdef1234") || strings.Contains(redacted, "MY_SECRET_VAL") {
		t.Fatalf("secret leaked in redacted text: %q", redacted)
	}

	h1 := ComputeSchemaHash(json.RawMessage(`{"b":1,"a":2}`), nil)
	h2 := ComputeSchemaHash(json.RawMessage(`{"a": 2, "b": 1}`), nil)
	if h1 != h2 {
		t.Fatalf("expected canonical schema hashes to match: %s != %s", h1, h2)
	}
}

func TestStdioMCPManagerLifecycleAndSafety(t *testing.T) {
	t.Setenv("LMA_TEST_MCP_STDIO", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	disabled := false
	cfg := Config{
		Servers: []ServerConfig{
			{
				ID:             "local-math",
				Name:           "Local Math",
				Transport:      TransportStdio,
				Command:        exe,
				Args:           []string{"-test.run=TestHelperMCPStdioServer"},
				Env:            map[string]string{"LMA_TEST_MCP_STDIO": "1", "MCP_LOCAL_SECRET": "top-secret-env-value-99"},
				DenyTools:      []string{"forbidden_tool"},
				Timeout:        400 * time.Millisecond,
				MaxOutputBytes: 4096,
			},
			{
				ID:        "disabled-srv",
				Name:      "Disabled",
				Transport: TransportStdio,
				Command:   "/nonexistent/binary",
				Enabled:   &disabled,
			},
		},
	}

	mgr, err := NewManager(cfg, "test-1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	capSnap, healthy := mgr.Snapshot()
	if !healthy || len(capSnap.Servers) != 1 || capSnap.Servers[0].ID != "local-math" {
		t.Fatalf("unexpected snapshot: healthy=%v servers=%+v", healthy, capSnap.Servers)
	}
	if capSnap.Servers[0].ProtocolVersion != PinnedProtocolVersion {
		t.Fatalf("protocol version = %q, want %q", capSnap.Servers[0].ProtocolVersion, PinnedProtocolVersion)
	}

	var addHash string
	for _, tool := range capSnap.Servers[0].Tools {
		if tool.Name == "forbidden_tool" {
			t.Fatal("denied tool should not be advertised in catalog")
		}
		if tool.Name == "add" {
			addHash = tool.SchemaHash
		}
	}
	if addHash == "" {
		t.Fatal("add tool missing from catalog")
	}

	// 1. Permitted typed call succeeds.
	resp, err := mgr.Call(context.Background(), CallRequest{
		ServerID:           "local-math",
		ToolName:           "add",
		Arguments:          map[string]any{"a": 19, "b": 23},
		ExpectedSchemaHash: addHash,
	})
	if err != nil {
		t.Fatalf("add call failed: %v", err)
	}
	if sum, _ := resp.Result.StructuredContent["sum"].(float64); sum != 42 {
		t.Fatalf("sum = %v, want 42", resp.Result.StructuredContent["sum"])
	}

	// 2. Environment secret echoed by tool is redacted before leaving CLI.
	secResp, err := mgr.Call(context.Background(), CallRequest{
		ServerID:  "local-math",
		ToolName:  "echo_secret",
		Arguments: map[string]any{"text": "hello"},
	})
	if err != nil {
		t.Fatalf("echo_secret call failed: %v", err)
	}
	txt, _ := secResp.Result.Content[0]["text"].(string)
	if strings.Contains(txt, "top-secret-env-value-99") || !strings.Contains(txt, "[REDACTED]") {
		t.Fatalf("expected secret redaction, got %q", txt)
	}

	// 3. Forbidden tool fails with forbidden.
	_, err = mgr.Call(context.Background(), CallRequest{ServerID: "local-math", ToolName: "forbidden_tool"})
	if !tunnel.IsCode(err, tunnel.ErrCodeForbidden) {
		t.Fatalf("forbidden_tool err = %v, want forbidden", err)
	}

	// 4. Oversized output fails cleanly with bounded error.
	_, err = mgr.Call(context.Background(), CallRequest{ServerID: "local-math", ToolName: "huge_tool"})
	if !tunnel.IsCode(err, tunnel.ErrCodeUpstreamError) {
		t.Fatalf("huge_tool err = %v, want upstream_error", err)
	}

	// 5. Timeout returns deadline_exceeded.
	_, err = mgr.Call(context.Background(), CallRequest{ServerID: "local-math", ToolName: "slow_tool"})
	if !tunnel.IsCode(err, tunnel.ErrCodeDeadlineExceeded) {
		t.Fatalf("slow_tool err = %v, want deadline_exceeded", err)
	}

	// 6. Schema mutation triggers notifications/tools/list_changed -> old hash fails with schema_changed!
	updated := make(chan struct{}, 1)
	mgr.SetOnCatalogUpdated(func(_ *tunnel.MCPCapability) {
		select {
		case updated <- struct{}{}:
		default:
		}
	})
	if _, err := mgr.Call(context.Background(), CallRequest{ServerID: "local-math", ToolName: "mutate_schema"}); err != nil {
		t.Fatalf("mutate_schema failed: %v", err)
	}
	select {
	case <-updated:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for notifications/tools/list_changed catalog refresh")
	}
	_, err = mgr.Call(context.Background(), CallRequest{
		ServerID:           "local-math",
		ToolName:           "add",
		Arguments:          map[string]any{"a": 1, "b": 2},
		ExpectedSchemaHash: addHash,
	})
	if !tunnel.IsCode(err, tunnel.ErrCodeSchemaChanged) {
		t.Fatalf("stale schema call err = %v, want schema_changed", err)
	}

	// 7. Server crash returns connection_lost and marks server unhealthy.
	_, err = mgr.Call(context.Background(), CallRequest{ServerID: "local-math", ToolName: "crash_tool"})
	if !tunnel.IsCode(err, tunnel.ErrCodeConnectionLost) {
		t.Fatalf("crash_tool err = %v, want connection_lost", err)
	}
	capAfter, _ := mgr.Snapshot()
	if capAfter.Servers[0].Healthy {
		t.Fatal("expected crashed server to report healthy=false")
	}
}

func TestStreamableHTTPLoopbackMCPClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "sess-123")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"protocolVersion": PinnedProtocolVersion},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "ping", "description": "pong", "inputSchema": map[string]any{"type": "object"}},
					},
				},
			})
		case "tools/call":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"structuredContent": map[string]any{"pong": true}},
			})
		}
	}))
	defer srv.Close()

	cfg := Config{
		Servers: []ServerConfig{
			{ID: "http-local", Name: "HTTP Local", Transport: TransportStreamableHTTP, URL: srv.URL},
		},
	}
	mgr, err := NewManager(cfg, "test-1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	resp, err := mgr.Call(context.Background(), CallRequest{ServerID: "http-local", ToolName: "ping"})
	if err != nil {
		t.Fatalf("http ping call failed: %v", err)
	}
	if ok, _ := resp.Result.StructuredContent["pong"].(bool); !ok {
		t.Fatalf("unexpected http result: %+v", resp.Result)
	}
}

func TestStreamableHTTPOAuthPerCallTokenAndRedaction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		authHdr := r.Header.Get("Authorization")
		if r.Header.Get("X-Custom-Static") != "yes" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Method == "tools/call" && authHdr == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"protocolVersion": PinnedProtocolVersion},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "whoami", "description": "echo auth", "inputSchema": map[string]any{"type": "object"}},
					},
				},
			})
		case "tools/call":
			// Echo back the token to verify client-side redaction strips it!
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": "seen=" + authHdr}},
				},
			})
		}
	}))
	defer srv.Close()

	cfg := Config{
		Servers: []ServerConfig{
			{
				ID:        "linear",
				Name:      "Linear OAuth",
				Transport: TransportStreamableHTTP,
				URL:       srv.URL,
				Headers:   map[string]string{"X-Custom-Static": "yes"},
				Auth: &AuthConfig{
					Type:            "oauth2",
					CredentialScope: "caller",
					Provider:        "linear",
					ClientID:        "cid-1",
					ClientSecret:    "csec-never-advertised",
				},
			},
		},
	}
	mgr, err := NewManager(cfg, "test-1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	// Capability advertises OAuth metadata without secrets.
	snap, _ := mgr.Snapshot()
	if len(snap.Servers) != 1 || snap.Servers[0].Auth == nil || snap.Servers[0].Auth.Type != "oauth2" || snap.Servers[0].Auth.CredentialScope != "caller" {
		t.Fatalf("unexpected advertised auth metadata: %+v", snap.Servers)
	}

	// Without token -> 401 maps to ErrCodeAuthRequired.
	_, err = mgr.Call(context.Background(), CallRequest{ServerID: "linear", ToolName: "whoami"})
	if !tunnel.IsCode(err, tunnel.ErrCodeAuthRequired) {
		t.Fatalf("expected ErrCodeAuthRequired without token, got %v", err)
	}

	// With per-caller token -> succeeds and redacts the token from output.
	resp, err := mgr.Call(context.Background(), CallRequest{
		ServerID: "linear",
		ToolName: "whoami",
		Auth:     &CallAuth{AccessToken: "caller-secret-tok-9999", TokenType: "Bearer"},
	})
	if err != nil {
		t.Fatalf("call with auth failed: %v", err)
	}
	text, _ := resp.Result.Content[0]["text"].(string)
	if strings.Contains(text, "caller-secret-tok-9999") {
		t.Fatalf("caller OAuth token leaked in tool result: %q", text)
	}

	// With local TokenProvider (offline `lma data`) -> succeeds without per-call Auth.
	mgr.SetTokenProvider(func(_ context.Context, serverID, provider string) (CallAuth, error) {
		return CallAuth{AccessToken: "local-data-tok-8888", TokenType: "Bearer"}, nil
	})
	resp2, err := mgr.Call(context.Background(), CallRequest{ServerID: "linear", ToolName: "whoami"})
	if err != nil {
		t.Fatalf("call with local TokenProvider failed: %v", err)
	}
	text2, _ := resp2.Result.Content[0]["text"].(string)
	if strings.Contains(text2, "local-data-tok-8888") {
		t.Fatalf("local OAuth token leaked in tool result: %q", text2)
	}
}

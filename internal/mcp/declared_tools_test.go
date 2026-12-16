package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// newAuthMCPTestServer serves a minimal streamable HTTP MCP endpoint that
// rejects every request without the expected bearer token.
func newAuthMCPTestServer(t *testing.T, token string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": PinnedProtocolVersion,
				"capabilities":    map[string]any{},
				"serverInfo":      map[string]any{"name": "auth-mcp", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{
				"name":        "search_books",
				"description": "Search books",
				"inputSchema": map[string]any{"type": "object"},
			}}}
		case "tools/call":
			result = map[string]any{
				"content":           []map[string]any{{"type": "text", "text": "ok"}},
				"structuredContent": map[string]any{"ok": true},
			}
		default:
			result = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
}

func TestDeclaredToolsBridgeCallerOAuth(t *testing.T) {
	srv := newAuthMCPTestServer(t, "caller-token")
	defer srv.Close()

	scope := "caller"
	cfg := Config{Servers: []ServerConfig{{
		ID:              "library",
		Name:            "Library",
		Transport:       TransportStreamableHTTP,
		URL:             srv.URL,
		AllowRemoteHTTP: true,
		Auth:            &AuthConfig{Type: "oauth2", CredentialScope: scope, Provider: "library", Inject: "bearer_header"},
		DeclaredTools: []DeclaredTool{{
			Name:         "search_books",
			Description:  "Search books",
			InputSchema:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`),
			ReadOnlyHint: true,
		}},
	}}}
	mgr, err := NewManager(cfg, "test-1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	// The unauthenticated probe fails, but the declared catalog is still served.
	snap, healthy := mgr.Snapshot()
	if !healthy || len(snap.Servers) != 1 {
		t.Fatalf("snapshot = %+v healthy=%v", snap, healthy)
	}
	srvSummary := snap.Servers[0]
	if !srvSummary.Healthy || len(srvSummary.Tools) != 1 || srvSummary.Tools[0].Name != "search_books" {
		t.Fatalf("declared catalog missing: %+v", srvSummary)
	}
	if srvSummary.Tools[0].SchemaHash == "" {
		t.Fatal("declared tool should carry a schema hash for grant approval")
	}

	// Without caller credentials the connector refuses the call clearly.
	_, err = mgr.Call(context.Background(), CallRequest{ServerID: "library", ToolName: "search_books"})
	if !tunnel.IsCode(err, tunnel.ErrCodeAuthRequired) {
		t.Fatalf("unauthenticated call err = %v, want auth_required", err)
	}

	// With the API-brokered caller token the call initializes ephemerally and succeeds.
	resp, err := mgr.Call(context.Background(), CallRequest{
		ServerID:           "library",
		ToolName:           "search_books",
		Arguments:          map[string]any{"query": "fantasy"},
		ExpectedSchemaHash: srvSummary.Tools[0].SchemaHash,
		Auth:               &CallAuth{AccessToken: "caller-token"},
	})
	if err != nil {
		t.Fatalf("authenticated call failed: %v", err)
	}
	if ok, _ := resp.Result.StructuredContent["ok"].(bool); !ok {
		t.Fatalf("unexpected tool result: %+v", resp.Result)
	}

	// The caller credential must not be retained on the connector.
	if mgr.servers["library"].client.Healthy() {
		t.Fatal("ephemeral caller session should not be reused for the shared manager client")
	}
}

func TestDeclaredToolSchemaHashMatchesAdminStore(t *testing.T) {
	// The connector advertises declared-tool hashes; the API stores the same
	// hash from the same schema. They must agree or every call fails as
	// schema_changed.
	schema := json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)
	declared := &ServerConfig{
		ID:        "library",
		Transport: TransportStreamableHTTP,
		URL:       "https://example.com/mcp",
		DeclaredTools: []DeclaredTool{{
			Name:        "get_book",
			InputSchema: schema,
		}},
	}
	declared.AllowRemoteHTTP = true
	if err := declared.NormalizeAndValidate(); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(Config{}, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ms := &managedServer{cfg: *declared, byName: map[string]tunnel.MCPToolSummary{}}
	mgr.applyDeclaredTools(ms)
	if len(ms.tools) != 1 {
		t.Fatalf("declared tools = %+v", ms.tools)
	}
	want := ComputeSchemaHash(schema, nil)
	if !strings.EqualFold(ms.tools[0].SchemaHash, want) {
		t.Fatalf("schema hash = %q, want %q", ms.tools[0].SchemaHash, want)
	}
}

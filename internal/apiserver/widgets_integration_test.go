package apiserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
)

func TestWidgetRoutesThroughMCPAndAudit(t *testing.T) {
	dsn := startTempMariaDB(t)
	secret := strings.Repeat("w", 48)
	peer := strings.Repeat("q", 48)
	pod, url := startModelsPod(t, dsn, "widget-pod", secret, peer, nil)
	ownerUserID, connectorID, token, cookies := registerUserAndDevice(t, pod, url, "widget_owner", "WidgetPass!2026")
	_, _, _, otherCookies := registerUserAndDevice(t, pod, url, "widget_other", "WidgetOtherPass!2026")
	resourceCatalog := filepath.Join(t.TempDir(), "resource-catalog.json")
	if err := os.WriteFile(resourceCatalog, []byte(`{"items":[{"id":"one","url":"https://assets.example.com/one.png"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	fixture := plugins.Plugin{
		Version: 1, ID: "widget-fixture", Name: "Widget fixture", Kind: "command", Enabled: true,
		Tools: []plugins.CommandToolSpec{
			{Name: "choices", Description: "Read choices", Command: "/bin/echo", Args: []string{`{"items":[{"id":"one","name":"One"}]}`}, ReadOnly: true},
			{Name: "search", Description: "Read sample search", Command: "/bin/echo", Args: []string{`{"query":"{{query}}"}`}, ReadOnly: true, Parameters: map[string]plugins.ParamSpec{"query": {Type: "string", Required: true, MaxLength: 20}}},
			{Name: "summary", Description: "Read sample summary", Command: "/bin/echo", Args: []string{"{{query}}"}, ReadOnly: true, Parameters: map[string]plugins.ParamSpec{"query": {Type: "string", Required: true, MaxLength: 20}}},
			{Name: "choose", Description: "Choose one", Command: "/bin/echo", Args: []string{"{{output}}"}, Parameters: map[string]plugins.ParamSpec{"output": {Type: "string", Required: true, Enum: []string{"one"}}}},
			{Name: "inspect", Description: "Inspect one", Command: "/bin/echo", Args: []string{"{{item_id}}", "{{item_name}}"}, ReadOnly: true, Parameters: map[string]plugins.ParamSpec{"item_id": {Type: "string", Required: true}, "item_name": {Type: "string", Required: true}}},
			{Name: "resource_catalog", Description: "Read resource catalog", Command: "/bin/cat", Args: []string{resourceCatalog}, ReadOnly: true},
			{Name: "private_pdf_ref", Description: "Read a private file reference", Command: "/bin/echo", Args: []string{`{"path":"docs/private.pdf"}`}, ReadOnly: true},
			{Name: "document_info", Description: "Inspect a bounded document", Command: "/bin/echo", Args: []string{"{{content}}"}, ReadOnly: true, Parameters: map[string]plugins.ParamSpec{"content": {Type: "string", Required: true, MaxLength: 100}}},
		},
		Widgets: []plugins.WidgetDefinition{{
			ID: "picker", Name: "Picker", Revision: 1,
			Sources: []plugins.WidgetSource{{ID: "choices", Tool: "choices", Decoder: "json", Refresh: "polling", IntervalSeconds: 2}},
			Actions: []plugins.WidgetAction{{ID: "choose", Tool: "choose", Confirm: true, Arguments: map[string]any{"output": "$event.value"}}},
			Root:    plugins.WidgetNode{Type: "select", ActionID: "choose", Options: "$sources.choices.items", OptionLabel: "name", OptionValue: "id"},
		}, {
			ID: "search", Name: "Search", Revision: 1,
			State: map[string]plugins.ParamSpec{"query": {Type: "string", MaxLength: 20}},
			Sources: []plugins.WidgetSource{
				{ID: "results", Tool: "search", Decoder: "json", Arguments: map[string]any{"query": "$state.query"}, When: "$state.query"},
				{ID: "summary", Tool: "summary", Decoder: "text", Arguments: map[string]any{"query": "$sources.results.query"}, When: "$state.query"},
			},
			Root: plugins.WidgetNode{Type: "column", Children: []plugins.WidgetNode{{Type: "input", ID: "query", Label: "Search"}, {Type: "text", Value: "$sources.summary"}}},
		}, {
			ID: "collection", Name: "Collection", Revision: 1,
			Sources: []plugins.WidgetSource{{ID: "choices", Tool: "choices", Decoder: "json"}},
			Actions: []plugins.WidgetAction{{ID: "open", Tool: "inspect", Arguments: map[string]any{"item_id": "$event.value", "item_name": "$item.name"}}},
			Root:    plugins.WidgetNode{Type: "list", Items: "$sources.choices.items", ItemKey: "id", ActionID: "open"},
		}, {
			ID: "resources", Name: "Resources", Revision: 1,
			Sources:   []plugins.WidgetSource{{ID: "catalog", Tool: "resource_catalog", Decoder: "json"}},
			Resources: []plugins.WidgetResource{{ID: "cover", Origin: "https://assets.example.com", Source: "catalog", Path: "items", ItemKey: "id", URLField: "url", MIMETypes: []string{"image/png"}}},
			Actions: []plugins.WidgetAction{
				{ID: "open", Tool: "inspect", Arguments: map[string]any{"item_id": "$event.value", "item_name": "$item.url"}},
				{ID: "download", Kind: "download", Target: "cover", Value: "$item.id"},
			},
			Root: plugins.WidgetNode{Type: "list", Items: "$sources.catalog.items", ItemKey: "id", ActionID: "open", Children: []plugins.WidgetNode{{Type: "image", ResourceID: "cover", Value: "$item.id"}}},
		}, {
			ID: "private-pdf", Name: "Private PDF", Revision: 1,
			Sources:   []plugins.WidgetSource{{ID: "reference", Tool: "private_pdf_ref", Decoder: "json", Internal: true}},
			Resources: []plugins.WidgetResource{{ID: "pdf", Kind: "connector_file", Source: "reference", Path: "path", MIMETypes: []string{"application/pdf"}, MaxBytes: 1 << 20}},
			Root:      plugins.WidgetNode{Type: "pdf", MediaVersion: 1, ResourceID: "pdf"},
		}, {
			ID: "document", Name: "Document", Revision: 1,
			Actions: []plugins.WidgetAction{{ID: "inspect_canvas", Tool: "document_info", HostButton: true, Label: "Inspect Canvas", DocumentInput: true, Confirm: true, ConfirmText: "Inspect this document?", Arguments: map[string]any{"content": "$document.content"}}},
			Root:    plugins.WidgetNode{Type: "text", Text: "Document action"},
		}},
	}
	resolverMarker := filepath.Join(
		t.TempDir(),
		"private-resolver-executions",
	)
	fixture.Tools = append(
		fixture.Tools,
		plugins.CommandToolSpec{
			Name:        "resolve_private_cover",
			Description: "Resolve private cover",
			Command:     "/bin/sh",
			Args: []string{
				"-c",
				`printf '%s\n' "$2" >> "$1"; printf '%s\n' '{"url":"https://assets.example.com/one.png?capability=private-test-secret"}'`,
				"resolver",
				resolverMarker,
				"{{id}}",
			},
			ReadOnly:     true,
			InternalOnly: true,
			Parameters: map[string]plugins.ParamSpec{
				"id": {
					Type:      "string",
					Required:  true,
					MaxLength: 128,
				},
			},
		},
	)

	fixture.Widgets = append(
		fixture.Widgets,
		plugins.WidgetDefinition{
			ID:       "private-resources",
			Name:     "Private resources",
			Revision: 1,
			Sources: []plugins.WidgetSource{
				{
					ID:      "catalog",
					Tool:    "choices",
					Decoder: "json",
				},
			},
			Resources: []plugins.WidgetResource{
				{
					ID:        "cover",
					Origin:    "https://assets.example.com",
					Source:    "catalog",
					Path:      "items",
					ItemKey:   "id",
					MIMETypes: []string{"image/png"},
					MaxBytes:  512 << 10,
					Resolver: &plugins.WidgetResourceResolver{
						Tool: "resolve_private_cover",
						Arguments: map[string]any{
							"id": "$item.id",
						},
						URLField: "url",
					},
				},
			},
			Root: plugins.WidgetNode{
				Type:    "list",
				Items:   "$sources.catalog.items",
				ItemKey: "id",
				Children: []plugins.WidgetNode{
					{
						Type:       "image",
						ResourceID: "cover",
						Value:      "$item.id",
					},
					{
						Type:  "text",
						Value: "$item.name",
					},
				},
			},
		},
	)
	fixture.Widgets = append(
		fixture.Widgets,
		plugins.WidgetDefinition{
			ID:       "parameter-picker",
			Name:     "Parameter picker",
			Revision: 1,
			Parameters: map[string]plugins.ParamSpec{
				"id": {
					Type:      "string",
					Required:  true,
					MaxLength: 128,
				},
			},
			ParameterSelectors: map[string]plugins.WidgetParameterSelector{
				"id": {
					Label:      "Item",
					Tool:       "choices",
					Items:      "$result.items",
					Value:      "$item.id",
					LabelField: "$item.name",
				},
			},
			Root: plugins.WidgetNode{
				Type:  "text",
				Value: "$params.id",
			},
		},
	)

	var upstreamEvents atomic.Int64
	var socketEvents atomic.Int64
	var sampleReads atomic.Int64
	upgrader := websocket.Upgrader{}
	largeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sample" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"value":%d}`, sampleReads.Add(1))
			return
		}
		if r.URL.Path == "/socket.io/" {
			if r.URL.Query().Get("EIO") != "4" || r.URL.Query().Get("transport") != "websocket" {
				http.Error(w, "bad Socket.IO request", http.StatusBadRequest)
				return
			}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`0{"sid":"fixture","pingInterval":25000,"pingTimeout":20000}`))
			_, connect, err := conn.ReadMessage()
			if err != nil || string(connect) != "40" {
				return
			}
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`40`))
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`42["API:Playback",{"type":"playerStatus.playbackTimeDidChange"}]`))
			socketEvents.Add(1)
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}
		if r.URL.Path == "/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "id: %d\nevent: sample\ndata: {\"value\":2}\n\n", upstreamEvents.Add(1))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		items := make([]map[string]string, 2500)
		for i := range items {
			items[i] = map[string]string{"id": fmt.Sprintf("item-%04d", i), "name": "Example"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	}))
	defer largeServer.Close()
	largeFixture := plugins.Plugin{
		Version: 1, ID: "large-fixture", Name: "Large HTTP fixture", Kind: "http", Enabled: true, BaseURL: largeServer.URL,
		Tools: []plugins.CommandToolSpec{{Name: "large", Description: "Read a large catalog", Method: "GET", Path: "/items", ReadOnly: true}, {Name: "sample", Description: "Read event sample", Method: "GET", Path: "/sample", ReadOnly: true}},
		Widgets: []plugins.WidgetDefinition{{ID: "catalog", Name: "Large catalog", Revision: 1,
			Sources: []plugins.WidgetSource{{ID: "items", Tool: "large", Decoder: "json"}},
			Root:    plugins.WidgetNode{Type: "list", Items: "$sources.items.items", Children: []plugins.WidgetNode{{Type: "text", Value: "$item.name"}}},
		}, {ID: "live", Name: "Live", Revision: 1,
			Sources: []plugins.WidgetSource{{ID: "sample", Tool: "sample", Decoder: "json", Refresh: "event", IntervalSeconds: 2, Event: &plugins.WidgetEvent{Version: 1, Adapter: "http_sse", Path: "/events", Types: []string{"sample"}}, OutputSchema: map[string]any{"type": "object", "required": []string{"value"}, "properties": map[string]any{"value": map[string]any{"type": "number"}}}}},
			Root:    plugins.WidgetNode{Type: "statistic", Value: "$sources.sample.value"},
		}, {ID: "socket", Name: "Socket live", Revision: 1,
			Sources: []plugins.WidgetSource{{ID: "sample", Tool: "sample", Decoder: "json", Refresh: "event", IntervalSeconds: 2, Event: &plugins.WidgetEvent{Version: 1, Adapter: "socketio", Path: "/socket.io/", Types: []string{"API:Playback"}, Delivery: "snapshot"}}},
			Root:    plugins.WidgetNode{Type: "statistic", Value: "$sources.sample.value"},
		}},
	}
	packageAsset := []byte("<div>Packaged player</div><script>window.LMAWidget.getParameters()</script>")
	packageHash := sha256.Sum256(packageAsset)
	packageDigest := hex.EncodeToString(packageHash[:])
	fixture.Widgets[0].View = &plugins.WidgetView{PackageID: fixture.ID, Entry: "index.html", Version: "1.0.0", Digest: packageDigest, Capabilities: []string{"snapshot", "subscribe", "invoke", "resize"}}
	pluginDir := t.TempDir()
	packageDir := filepath.Join(pluginDir, "packages", fixture.ID, "1.0.0")
	if err := os.MkdirAll(packageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageDir, "index.html"), packageAsset, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := plugins.SaveFile(filepath.Join(pluginDir, fixture.ID+".yaml"), fixture); err != nil {
		t.Fatal(err)
	}
	if err := plugins.SaveFile(filepath.Join(pluginDir, largeFixture.ID+".yaml"), largeFixture); err != nil {
		t.Fatal(err)
	}
	routeMarker := filepath.Join(t.TempDir(), "routed")
	audioFixture := plugins.Plugin{
		Version: 1, ID: "audio", Name: "Audio safety fixture", Kind: "command", Enabled: true,
		Tools: []plugins.CommandToolSpec{
			{Name: "list_outputs", Description: "Read outputs", Command: "/bin/echo", Args: []string{`{"items":[{"id":"one","name":"One"}]}`}, ReadOnly: true},
			{Name: "get_volume", Description: "Fail safety check", Command: "/bin/false", ReadOnly: true, Parameters: map[string]plugins.ParamSpec{"sink": {Type: "string", Required: true}}},
			{Name: "set_volume", Description: "Lower volume", Command: "/bin/echo", Args: []string{"{{volume}}"}, Parameters: map[string]plugins.ParamSpec{"sink": {Type: "string", Required: true}, "volume": {Type: "string", Required: true}}},
			{Name: "set_default_output", Description: "Mark routed output", Command: "/usr/bin/touch", Args: []string{routeMarker}, Parameters: map[string]plugins.ParamSpec{"sink": {Type: "string", Required: true}}},
		},
		Widgets: []plugins.WidgetDefinition{{
			ID: "outputs", Name: "Outputs", Revision: 1,
			Sources: []plugins.WidgetSource{{ID: "available", Tool: "list_outputs", Decoder: "json"}},
			Actions: []plugins.WidgetAction{{ID: "route", Tool: "set_default_output", Confirm: true, Arguments: map[string]any{"sink": "$event.value"}}},
			Root:    plugins.WidgetNode{Type: "select", ActionID: "route", Options: "$sources.available.items", OptionLabel: "name", OptionValue: "id"},
		}},
	}
	connected := make(chan int64, 1)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL: url, ConnectorID: connectorID, Token: token, DeviceName: "widget-fixture-device",
		PluginRunner: plugins.NewCommandRunner([]plugins.Plugin{fixture, audioFixture, largeFixture}, nil), PluginsDir: pluginDir,
		HeartbeatInterval: 200 * time.Millisecond, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected: func(g int64) { connected <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = agent.Run(ctx) }()
	select {
	case <-connected:
	case <-time.After(10 * time.Second):
		t.Fatal("connector did not connect")
	}

	client := &http.Client{Timeout: 10 * time.Second}
	request := func(method, path string, session []*http.Cookie, body any) (int, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			encoded, _ := json.Marshal(body)
			reader = bytes.NewReader(encoded)
		}
		req, _ := http.NewRequest(method, url+path, reader)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("Origin", "https://lma.darlinggoose.com")
		}
		for _, cookie := range session {
			req.AddCookie(cookie)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		payload, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, payload
	}

	t.Run("playback authorization uses current MCP policies", func(t *testing.T) {
		svc := &widgetRuntime{
			db:         pod.DB,
			connectors: tunnel.Store{DB: pod.DB},
			mcp:        pod.MCP,
		}

		svc.mcp.SessionUser = func(
			*http.Request,
		) (*session.UserSessionData, error) {
			return &session.UserSessionData{
				UserID: ownerUserID,
			}, nil
		}

		req := httptest.NewRequest(
			http.MethodGet,
			"/playback-authorization-test",
			nil,
		)

		req = mux.SetURLVars(req, map[string]string{
			"connectorId": connectorID,
			"pluginId":    "widget-fixture",
			"widgetId":    "private-resources",
		})

		definition := plugins.WidgetDefinition{
			ID:       "private-resources",
			Revision: 1,
			Sources: []plugins.WidgetSource{
				{
					ID:      "dependency",
					Tool:    "choices",
					Decoder: "json",
				},
				{
					ID:      "catalog",
					Tool:    "search",
					Decoder: "json",
					Arguments: map[string]any{
						"query": "$sources.dependency.items",
					},
				},
			},
		}

		resource := plugins.WidgetResource{
			ID:     "video",
			Source: "catalog",
			Resolver: &plugins.WidgetResourceResolver{
				Tool: "resolve_private_cover",
			},
		}

		ctx := context.Background()
		store := svc.mcp.Store

		tools := []string{
			"choices",
			"search",
			"resolve_private_cover",
		}

		// Restore policies even if a subtest fails.
		for _, name := range tools {
			name := name

			previous, err := store.GetToolPolicy(
				ctx, connectorID, "widget-fixture", name,
			)
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() {
				if previous != nil {
					if err := store.UpsertToolPolicy(
						ctx, *previous,
					); err != nil {
						t.Error(err)
					}
					return
				}

				_, err := pod.DB.ExecContext(ctx, `
					DELETE FROM lma_mcp_tool_policies
					WHERE connector_id = ?
					  AND server_id = ?
					  AND tool_name = ?
				`, connectorID, "widget-fixture", name)

				if err != nil {
					t.Error(err)
				}
			})
		}

		setPolicy := func(
			t *testing.T,
			name string,
			allowed bool,
			confirmation bool,
		) {
			t.Helper()

			err := store.UpsertToolPolicy(ctx, mcp.ToolPolicy{
				ConnectorID:         connectorID,
				ServerID:            "widget-fixture",
				ToolName:            name,
				Allowed:             allowed,
				RequireConfirmation: confirmation,
				UpdatedBy:           ownerUserID,
			})

			if err != nil {
				t.Fatal(err)
			}
		}

		authorize := func() error {
			return svc.authorizePlaybackTools(
				req, definition, resource,
			)
		}

		auditCount := func(t *testing.T) int {
			t.Helper()

			var count int

			err := pod.DB.QueryRowContext(ctx, `
				SELECT COUNT(*)
				FROM lma_mcp_call_audit
				WHERE connector_id = ?
				  AND server_id = ?
				  AND tool_name IN (?, ?, ?)
			`,
				connectorID,
				"widget-fixture",
				tools[0],
				tools[1],
				tools[2],
			).Scan(&count)

			if err != nil {
				t.Fatal(err)
			}

			return count
		}

		before := auditCount(t)

		t.Run("authorized baseline", func(t *testing.T) {
			if err := authorize(); err != nil {
				t.Fatal(err)
			}
		})

		for _, name := range tools {
			name := name

			t.Run(name+"/disabled", func(t *testing.T) {
				setPolicy(t, name, false, false)
				defer setPolicy(t, name, true, false)

				if err := authorize(); err == nil {
					t.Fatal("disabled tool remained authorized")
				}
			})

			t.Run(name+"/confirmation", func(t *testing.T) {
				setPolicy(t, name, true, true)
				defer setPolicy(t, name, true, false)

				if err := authorize(); err == nil {
					t.Fatal("confirmation requirement bypassed")
				}
			})

			t.Run(name+"/restored", func(t *testing.T) {
				if err := authorize(); err != nil {
					t.Fatal(err)
				}
			})
		}

		t.Run("repeated checks do not execute tools", func(t *testing.T) {
			for i := 0; i < 10; i++ {
				if err := authorize(); err != nil {
					t.Fatal(err)
				}
			}

			if after := auditCount(t); after != before {
				t.Fatalf(
					"authorization generated execution audits: before=%d after=%d",
					before, after,
				)
			}

			if _, err := os.Stat(resolverMarker); !os.IsNotExist(err) {
				t.Fatalf(
					"authorization executed private resolver: %v",
					err,
				)
			}
		})
	})

	selectorPath := fmt.Sprintf(
		"/v1/widgets/%s/widget-fixture/parameter-picker/parameters/id/options",
		connectorID,
	)
	t.Run("internal resource resolver rejects direct calls", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			"/v1/mcp/servers/widget-fixture/tools/resolve_private_cover/call",
			cookies,
			map[string]any{
				"connector_id": connectorID,
				"arguments": map[string]any{
					"id": "one",
				},
			},
		)

		if status != http.StatusForbidden {
			t.Fatalf(
				"expected forbidden, got %d: %s",
				status, body,
			)
		}

		if bytes.Contains(body, []byte("private-test-secret")) {
			t.Fatal("private capability leaked")
		}
	})
	t.Run("client cannot request sensitive execution", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			"/v1/mcp/servers/widget-fixture/tools/resolve_private_cover/call",
			cookies,
			map[string]any{
				"connector_id": connectorID,
				"sensitive":    true,
				"arguments": map[string]any{
					"id": "one",
				},
			},
		)

		if status != http.StatusForbidden &&
			status != http.StatusBadRequest {
			t.Fatalf(
				"unexpected status %d: %s",
				status, body,
			)
		}

		if bytes.Contains(body, []byte("private-test-secret")) {
			t.Fatal("private capability leaked")
		}
	})
	privateResourcePath := fmt.Sprintf(
		"/v1/widgets/%s/widget-fixture/private-resources/resources/cover",
		connectorID,
	)

	t.Run("private resource rejects another user", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			privateResourcePath,
			otherCookies,
			map[string]any{
				"revision": 1,
				"event":    "one",
			},
		)

		if status != http.StatusNotFound {
			t.Fatalf(
				"expected not found, got %d: %s",
				status, body,
			)
		}
	})

	t.Run("private resource rejects unknown item", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			privateResourcePath,
			cookies,
			map[string]any{
				"revision": 1,
				"event":    "missing-item",
			},
		)

		if status != http.StatusNotFound {
			t.Fatalf(
				"expected not found, got %d: %s",
				status, body,
			)
		}

		if bytes.Contains(body, []byte("private-test-secret")) {
			t.Fatal("private capability leaked")
		}
	})
	if _, err := os.Stat(resolverMarker); !os.IsNotExist(err) {
		t.Fatalf(
			"resolver executed during rejected requests: %v",
			err,
		)
	}
	t.Run("authorized private resource delivery", func(t *testing.T) {
		const capability = "private-test-secret"

		image := []byte{
			137, 80, 78, 71, 13, 10, 26, 10,
			0, 0, 0, 0, 0, 0, 0, 0,
		}

		var fetches atomic.Int64
		var revoked atomic.Bool

		svc := &widgetRuntime{
			db:         pod.DB,
			connectors: tunnel.Store{DB: pod.DB},
			mcp:        pod.MCP,
		}

		svc.mcp.SessionUser = func(
			*http.Request,
		) (*session.UserSessionData, error) {
			return &session.UserSessionData{
				UserID: ownerUserID,
			}, nil
		}

		svc.resourceFetcher = func(
			ctx context.Context,
			resource plugins.WidgetResource,
			rawURL string,
		) ([]byte, string, error) {
			fetches.Add(1)

			if resource.ID != "cover" ||
				resource.Resolver == nil {
				return nil, "", fmt.Errorf(
					"unexpected resource",
				)
			}

			expected := "https://assets.example.com/one.png" +
				"?capability=" + capability

			if rawURL != expected {
				return nil, "", fmt.Errorf(
					"unexpected resolved URL",
				)
			}

			if revoked.Load() {
				return nil, "", fmt.Errorf(
					"upstream authorization denied",
				)
			}

			return image, "image/png", nil
		}

		fetch := func(itemID string) *httptest.ResponseRecorder {
			t.Helper()

			payload, err := json.Marshal(map[string]any{
				"revision": 1,
				"event":    itemID,
			})
			if err != nil {
				t.Fatal(err)
			}

			req := httptest.NewRequest(
				http.MethodPost,
				privateResourcePath,
				bytes.NewReader(payload),
			)

			req.Header.Set(
				"Content-Type",
				"application/json",
			)

			for _, cookie := range cookies {
				req.AddCookie(cookie)
			}

			req = mux.SetURLVars(req, map[string]string{
				"connectorId": connectorID,
				"pluginId":    "widget-fixture",
				"widgetId":    "private-resources",
				"resourceId":  "cover",
			})

			recorder := httptest.NewRecorder()
			svc.HandleResource(recorder, req)

			if bytes.Contains(
				recorder.Body.Bytes(),
				[]byte(capability),
			) {
				t.Fatal("capability leaked into response body")
			}

			for _, values := range recorder.Header() {
				for _, value := range values {
					if strings.Contains(value, capability) {
						t.Fatal("capability leaked into headers")
					}
				}
			}

			return recorder
		}

		for i := 0; i < 2; i++ {
			response := fetch("one")

			if response.Code != http.StatusOK {
				t.Fatalf(
					"private resource request failed: %d",
					response.Code,
				)
			}

			if !bytes.Equal(response.Body.Bytes(), image) {
				t.Fatal("unexpected image bytes")
			}

			if response.Header().Get("Content-Type") != "image/png" {
				t.Fatal("incorrect content type")
			}

			if !strings.Contains(
				response.Header().Get("Cache-Control"),
				"no-store",
			) {
				t.Fatal("private response permits caching")
			}

			if response.Header().Get(
				"X-Content-Type-Options",
			) != "nosniff" {
				t.Fatal("missing nosniff header")
			}
		}

		if fetches.Load() != 2 {
			t.Fatal("private resource unexpectedly cached")
		}

		revoked.Store(true)

		response := fetch("one")

		if response.Code != http.StatusBadGateway {
			t.Fatalf(
				"revoked resource returned %d",
				response.Code,
			)
		}

		if fetches.Load() != 3 {
			t.Fatal("revocation bypassed upstream fetch")
		}

		executions, err := os.ReadFile(resolverMarker)
		if err != nil {
			t.Fatal(err)
		}

		if string(executions) != "one\none\none\n" {
			t.Fatal("incorrect resolver execution count or arguments")
		}

		if len(svc.resourceCache) != 0 {
			t.Fatal("private resource entered shared cache")
		}
		var persisted int

		err = pod.DB.QueryRowContext(
			context.Background(),
			`SELECT COUNT(*)
     FROM lma_mcp_idempotency
     WHERE connector_id = ?
       AND server_id = ?
       AND tool_name = ?`,
			connectorID,
			"widget-fixture",
			"resolve_private_cover",
		).Scan(&persisted)

		if err != nil {
			t.Fatal(err)
		}

		if persisted != 0 {
			t.Fatal("sensitive resolver entered idempotency storage")
		}

		var allowedCalls int

		err = pod.DB.QueryRowContext(
			context.Background(),
			`SELECT COUNT(*)
     FROM lma_mcp_call_audit
     WHERE actor_user_id = ?
       AND connector_id = ?
       AND server_id = ?
       AND tool_name = ?
       AND origin = ?
       AND outcome = 'allowed'`,
			ownerUserID,
			connectorID,
			"widget-fixture",
			"resolve_private_cover",
			"widget:widget-fixture/private-resources/resource/cover",
		).Scan(&allowedCalls)

		if err != nil {
			t.Fatal(err)
		}

		if allowedCalls != 3 {
			t.Fatalf(
				"expected 3 authorized resolver audit records, got %d",
				allowedCalls,
			)
		}
		var leakedArtifacts int

		err = pod.DB.QueryRowContext(
			context.Background(),
			`SELECT COUNT(*)
     FROM lma_widget_artifacts
     WHERE connector_id = ?
       AND LOCATE(?, content) > 0`,
			connectorID,
			capability,
		).Scan(&leakedArtifacts)

		if err != nil {
			t.Fatal(err)
		}

		if leakedArtifacts != 0 {
			t.Fatal("private capability persisted in widget artifacts")
		}
	})
	t.Run("selector discovers required parameter", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			selectorPath,
			cookies,
			map[string]any{
				"revision": 1,
				"query":    "",
			},
		)

		if status != http.StatusOK {
			t.Fatalf("selector status=%d body=%s", status, body)
		}

		var result widgetSelectorResponse

		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}

		if len(result.Options) != 1 ||
			result.Options[0].Value != "one" ||
			result.Options[0].Label != "One" {
			t.Fatalf("unexpected options: %+v", result)
		}
	})

	t.Run("selector rejects other user", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			selectorPath,
			otherCookies,
			map[string]any{
				"revision": 1,
				"query":    "",
			},
		)

		if status != http.StatusNotFound {
			t.Fatalf("selector status=%d body=%s", status, body)
		}
	})

	t.Run("selector rejects unauthenticated request", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			selectorPath,
			nil,
			map[string]any{
				"revision": 1,
				"query":    "",
			},
		)

		if status != http.StatusUnauthorized {
			t.Fatalf("selector status=%d body=%s", status, body)
		}
	})

	t.Run("selector rejects unknown revision", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			selectorPath,
			cookies,
			map[string]any{
				"revision": 999,
				"query":    "",
			},
		)

		if status != http.StatusNotFound {
			t.Fatalf("selector status=%d body=%s", status, body)
		}
	})

	t.Run("selector rejects tool injection", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			selectorPath,
			cookies,
			map[string]any{
				"revision": 1,
				"query":    "",
				"tool":     "choose",
				"arguments": map[string]any{
					"output": "one",
				},
			},
		)

		if status != http.StatusBadRequest {
			t.Fatalf("selector status=%d body=%s", status, body)
		}
	})

	t.Run("selector rejects oversized query", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			selectorPath,
			cookies,
			map[string]any{
				"revision": 1,
				"query":    strings.Repeat("x", 257),
			},
		)

		if status != http.StatusBadRequest {
			t.Fatalf("selector status=%d body=%s", status, body)
		}
	})

	t.Run("selector filters available options", func(t *testing.T) {
		status, body := request(
			http.MethodPost,
			selectorPath,
			cookies,
			map[string]any{
				"revision": 1,
				"query":    "does-not-exist",
			},
		)

		if status != http.StatusOK {
			t.Fatalf("selector status=%d body=%s", status, body)
		}

		var result widgetSelectorResponse

		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}

		if len(result.Options) != 0 {
			t.Fatalf("unexpected options: %+v", result)
		}
	})

	base := "/v1/widgets/" + connectorID + "/widget-fixture/picker"
	widgetReq := map[string]any{"revision": 1}
	status, body := request(http.MethodPost, base+"/sources/choices/snapshot", cookies, widgetReq)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"id":"one"`)) {
		t.Fatalf("snapshot: %d %s", status, body)
	}
	privateBase := "/v1/widgets/" + connectorID + "/widget-fixture/private-pdf"
	status, body = request(http.MethodPost, privateBase+"/sources/reference/snapshot", cookies, widgetReq)
	if status != http.StatusNotFound || bytes.Contains(body, []byte("docs/private.pdf")) {
		t.Fatalf("private file source leaked: %d %s", status, body)
	}
	eventBase := "/v1/widgets/" + connectorID + "/large-fixture/live"
	status, body = request(http.MethodPost, eventBase+"/sources/sample/subscriptions", cookies, map[string]any{"revision": 1})
	var eventSubscription struct {
		ID string `json:"subscription_id"`
	}
	if status != http.StatusCreated || json.Unmarshal(body, &eventSubscription) != nil || eventSubscription.ID == "" {
		t.Fatalf("event subscribe: %d %s", status, body)
	}
	eventDeadline := time.Now().Add(8 * time.Second)
	for upstreamEvents.Load() < 2 && time.Now().Before(eventDeadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if upstreamEvents.Load() < 2 {
		t.Fatalf("API-to-connector SSE stream did not reconnect, opens = %d", upstreamEvents.Load())
	}
	status, body = request(http.MethodGet, "/v1/widgets/subscriptions/"+eventSubscription.ID, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"value":2`)) {
		t.Fatalf("API-to-connector event was not published: %d %s", status, body)
	}
	status, _ = request(http.MethodDelete, "/v1/widgets/subscriptions/"+eventSubscription.ID, cookies, nil)
	if status != http.StatusNoContent {
		t.Fatalf("event cancellation status = %d", status)
	}
	socketBaseline := sampleReads.Load()
	socketBase := "/v1/widgets/" + connectorID + "/large-fixture/socket"
	status, body = request(http.MethodPost, socketBase+"/sources/sample/subscriptions", cookies, map[string]any{"revision": 1})
	var socketSubscription struct {
		ID string `json:"subscription_id"`
	}
	if status != http.StatusCreated || json.Unmarshal(body, &socketSubscription) != nil || socketSubscription.ID == "" {
		t.Fatalf("Socket.IO subscribe: %d %s", status, body)
	}
	socketDeadline := time.Now().Add(5 * time.Second)
	for (socketEvents.Load() == 0 || sampleReads.Load() < socketBaseline+2) && time.Now().Before(socketDeadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if socketEvents.Load() == 0 || sampleReads.Load() < socketBaseline+2 {
		t.Fatalf("Socket.IO event did not refresh the authorized source: events=%d reads=%d", socketEvents.Load(), sampleReads.Load()-socketBaseline)
	}
	status, _ = request(http.MethodDelete, "/v1/widgets/subscriptions/"+socketSubscription.ID, cookies, nil)
	if status != http.StatusNoContent {
		t.Fatalf("Socket.IO cancellation status = %d", status)
	}
	jobInput := map[string]any{"connector_id": connectorID, "plugin_id": "widget-fixture", "widget_id": "picker", "source_id": "choices", "revision": 1, "interval_seconds": 60}
	status, body = request(http.MethodGet, "/v1/widgets/background-jobs", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"items":[]`)) {
		t.Fatalf("background jobs must start empty: %d %s", status, body)
	}
	status, _ = request(http.MethodPost, "/v1/widgets/background-jobs", otherCookies, jobInput)
	if status != http.StatusNotFound {
		t.Fatalf("other owner background job status = %d", status)
	}
	jobInput["interval_seconds"] = 1
	status, _ = request(http.MethodPost, "/v1/widgets/background-jobs", cookies, jobInput)
	if status != http.StatusBadRequest {
		t.Fatalf("short background interval status = %d", status)
	}
	jobInput["interval_seconds"] = 60
	status, body = request(http.MethodPost, "/v1/widgets/background-jobs", cookies, jobInput)
	var createdJob struct {
		ID string `json:"id"`
	}
	if status != http.StatusCreated || json.Unmarshal(body, &createdJob) != nil || createdJob.ID == "" {
		t.Fatalf("create background job: %d %s", status, body)
	}
	status, _ = request(http.MethodDelete, "/v1/widgets/background-jobs/"+createdJob.ID, otherCookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("other owner cancel status = %d", status)
	}
	if _, err := pod.DB.Exec(`UPDATE lma_widget_background_jobs SET next_run_at=?,lease_token=?,lease_until=? WHERE job_id=?`, time.Now().UTC().Add(-time.Second), uuid.NewString(), time.Now().UTC().Add(time.Minute), createdJob.ID); err != nil {
		t.Fatal(err)
	}
	(&widgetRuntime{db: pod.DB, connectors: tunnel.Store{DB: pod.DB}, mcp: pod.MCP}).runOneBackgroundJob(context.Background())
	var stillPending string
	if err := pod.DB.QueryRow(`SELECT status FROM lma_widget_background_jobs WHERE job_id=?`, createdJob.ID).Scan(&stillPending); err != nil || stillPending != "pending" {
		t.Fatalf("active lease was stolen: %q %v", stillPending, err)
	}
	if _, err := pod.DB.Exec(`UPDATE lma_widget_background_jobs SET next_run_at=? WHERE job_id=?`, time.Now().UTC().Add(-time.Second), createdJob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pod.DB.Exec(`UPDATE lma_widget_background_jobs SET lease_until=? WHERE job_id=?`, time.Now().UTC().Add(-time.Second), createdJob.ID); err != nil {
		t.Fatal(err)
	}
	(&widgetRuntime{db: pod.DB, connectors: tunnel.Store{DB: pod.DB}, mcp: pod.MCP}).runOneBackgroundJob(context.Background())
	var jobStatus string
	if err := pod.DB.QueryRow(`SELECT status FROM lma_widget_background_jobs WHERE job_id=?`, createdJob.ID).Scan(&jobStatus); err != nil || jobStatus != "ok" {
		t.Fatalf("background execution status = %q, err = %v", jobStatus, err)
	}
	status, body = request(http.MethodGet, "/v1/widgets/background-notifications", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"items":[]`)) {
		t.Fatalf("first sample should be baseline: %d %s", status, body)
	}
	if _, err := pod.DB.Exec(`UPDATE lma_widget_background_jobs SET result_hash=?,next_run_at=? WHERE job_id=?`, strings.Repeat("0", 64), time.Now().UTC().Add(-time.Second), createdJob.ID); err != nil {
		t.Fatal(err)
	}
	(&widgetRuntime{db: pod.DB, connectors: tunnel.Store{DB: pod.DB}, mcp: pod.MCP}).runOneBackgroundJob(context.Background())
	status, body = request(http.MethodGet, "/v1/widgets/background-notifications", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"kind":"changed"`)) {
		t.Fatalf("missing changed notification: %d %s", status, body)
	}
	if _, err := pod.DB.Exec(`UPDATE lma_widget_background_jobs SET source_id='missing',next_run_at=? WHERE job_id=?`, time.Now().UTC().Add(-time.Second), createdJob.ID); err != nil {
		t.Fatal(err)
	}
	(&widgetRuntime{db: pod.DB, connectors: tunnel.Store{DB: pod.DB}, mcp: pod.MCP}).runOneBackgroundJob(context.Background())
	var enabled bool
	if err := pod.DB.QueryRow(`SELECT status,enabled FROM lma_widget_background_jobs WHERE job_id=?`, createdJob.ID).Scan(&jobStatus, &enabled); err != nil || jobStatus != "revoked" || enabled {
		t.Fatalf("revoked job remains enabled: %q %v %v", jobStatus, enabled, err)
	}
	status, body = request(http.MethodGet, "/v1/widgets/background-notifications", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"kind":"revoked"`)) {
		t.Fatalf("missing revoked notification: %d %s", status, body)
	}
	status, _ = request(http.MethodDelete, "/v1/widgets/background-jobs/"+createdJob.ID, cookies, nil)
	if status != http.StatusNoContent {
		t.Fatalf("cancel background job status = %d", status)
	}
	status, body = request(http.MethodGet, "/v1/widgets/background-jobs", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"items":[]`)) {
		t.Fatalf("cancelled background job remains: %d %s", status, body)
	}
	jobIDs := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		status, body = request(http.MethodPost, "/v1/widgets/background-jobs", cookies, jobInput)
		if status != http.StatusCreated || json.Unmarshal(body, &createdJob) != nil {
			t.Fatalf("quota slot %d: %d %s", i, status, body)
		}
		jobIDs = append(jobIDs, createdJob.ID)
	}
	status, _ = request(http.MethodPost, "/v1/widgets/background-jobs", cookies, jobInput)
	if status != http.StatusTooManyRequests {
		t.Fatalf("ninth background job status = %d", status)
	}
	for _, id := range jobIDs {
		status, _ = request(http.MethodDelete, "/v1/widgets/background-jobs/"+id, cookies, nil)
		if status != http.StatusNoContent {
			t.Fatalf("quota job cancellation status = %d", status)
		}
	}
	collectionBase := "/v1/widgets/" + connectorID + "/widget-fixture/collection"
	status, body = request(http.MethodPost, collectionBase+"/actions/open/invoke", cookies, map[string]any{"revision": 1, "event": "one"})
	if status != http.StatusOK {
		t.Fatalf("collection selection: %d %s", status, body)
	}
	status, _ = request(http.MethodPost, collectionBase+"/actions/open/invoke", cookies, map[string]any{"revision": 1, "event": "forged"})
	if status != http.StatusBadRequest {
		t.Fatalf("forged collection selection status = %d", status)
	}
	resourceBase := "/v1/widgets/" + connectorID + "/widget-fixture/resources"
	status, _ = request(http.MethodPost, resourceBase+"/actions/download/invoke", cookies, map[string]any{"revision": 1, "event": "one"})
	if status != http.StatusBadRequest {
		t.Fatalf("local action invoked through tool endpoint status = %d", status)
	}
	status, body = request(http.MethodPost, resourceBase+"/actions/open/invoke", cookies, map[string]any{"revision": 1, "event": "one"})
	if status != http.StatusOK {
		t.Fatalf("fresh resource item action: %d %s", status, body)
	}
	status, _ = request(http.MethodPost, resourceBase+"/resources/cover", cookies, map[string]any{"revision": 1, "event": "forged"})
	if status != http.StatusNotFound {
		t.Fatalf("forged resource item status = %d", status)
	}
	status, _ = request(http.MethodPost, resourceBase+"/resources/cover", otherCookies, map[string]any{"revision": 1, "event": "one"})
	if status != http.StatusNotFound {
		t.Fatalf("unauthorized resource status = %d", status)
	}
	if err := os.WriteFile(resourceCatalog, []byte(`{"items":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	status, _ = request(http.MethodPost, resourceBase+"/resources/cover", cookies, map[string]any{"revision": 1, "event": "one"})
	if status != http.StatusNotFound {
		t.Fatalf("revoked resource item status = %d", status)
	}
	status, _ = request(http.MethodPost, resourceBase+"/actions/open/invoke", cookies, map[string]any{"revision": 1, "event": "one"})
	if status != http.StatusBadRequest {
		t.Fatalf("stale selection action status = %d", status)
	}
	searchBase := "/v1/widgets/" + connectorID + "/widget-fixture/search"
	status, body = request(http.MethodPost, searchBase+"/sources/summary/snapshot", cookies, map[string]any{"revision": 1})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"status":"empty"`)) {
		t.Fatalf("conditional empty source: %d %s", status, body)
	}
	status, body = request(http.MethodPost, searchBase+"/sources/summary/snapshot", cookies, map[string]any{"revision": 1, "state": map[string]any{"query": "song"}})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"data":"song"`)) {
		t.Fatalf("reactive dependency snapshot: %d %s", status, body)
	}
	status, _ = request(http.MethodPost, searchBase+"/sources/summary/snapshot", otherCookies, map[string]any{"revision": 1, "state": map[string]any{"query": "song"}})
	if status != http.StatusNotFound {
		t.Fatalf("other user reactive snapshot status = %d", status)
	}
	catalogBase := "/v1/widgets/" + connectorID + "/large-fixture/catalog"
	status, body = request(http.MethodPost, catalogBase+"/sources/items/snapshot", cookies, widgetReq)
	var largeSnapshot struct {
		Data struct {
			Items []any `json:"items"`
		} `json:"data"`
		Artifact struct {
			ID               string `json:"id"`
			TotalBytes       int    `json:"total_bytes"`
			PreviewTruncated bool   `json:"preview_truncated"`
		} `json:"artifact"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &largeSnapshot) != nil || largeSnapshot.Artifact.ID == "" || largeSnapshot.Artifact.TotalBytes < 32<<10 || !largeSnapshot.Artifact.PreviewTruncated || len(largeSnapshot.Data.Items) != 2500 {
		t.Fatalf("large snapshot artifact: %d %s", status, body)
	}
	status, body = request(http.MethodPost, catalogBase+"/sources/items/snapshot", cookies, widgetReq)
	var repeated struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &repeated) != nil || repeated.Artifact.ID != largeSnapshot.Artifact.ID {
		t.Fatalf("identical widget result duplicated artifact: %d %s", status, body)
	}
	artifactPath := catalogBase + "/sources/items/artifacts/" + largeSnapshot.Artifact.ID + "?revision=1"
	status, body = request(http.MethodGet, artifactPath+"&view=page&limit=4096", cookies, nil)
	var firstPage struct {
		Content    string `json:"content"`
		NextOffset int    `json:"next_offset"`
		HasMore    bool   `json:"has_more"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &firstPage) != nil || !firstPage.HasMore || !strings.Contains(firstPage.Content, "item-0000") || !bytes.Contains(body, []byte(`"truncated":true`)) || !bytes.Contains(body, []byte(`"connector_id":"`+connectorID+`"`)) {
		t.Fatalf("artifact first page: %d %s", status, body)
	}
	status, body = request(http.MethodGet, artifactPath+"&view=page&offset="+strconv.Itoa(firstPage.NextOffset), cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"projection":"page"`)) {
		t.Fatalf("artifact next page: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, artifactPath, otherCookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("other user artifact status = %d", status)
	}
	status, _ = request(http.MethodGet, catalogBase+"/sources/items/artifacts/"+largeSnapshot.Artifact.ID+"?revision=2", cookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("stale artifact revision status = %d", status)
	}
	if _, err := pod.DB.Exec(`UPDATE lma_widget_artifacts SET expires_at=? WHERE id=?`, time.Now().UTC().Add(-time.Second), largeSnapshot.Artifact.ID); err != nil {
		t.Fatal(err)
	}
	status, _ = request(http.MethodGet, artifactPath, cookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("expired artifact status = %d", status)
	}
	assetPath := base + "/assets/" + packageDigest + "?revision=1"
	status, body = request(http.MethodGet, assetPath, cookies, nil)
	if status != http.StatusOK || !bytes.Equal(body, packageAsset) {
		t.Fatalf("packaged widget asset: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, assetPath, otherCookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("other user widget asset status = %d", status)
	}
	status, _ = request(http.MethodGet, base+"/assets/"+strings.Repeat("a", 64)+"?revision=1", cookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("stale widget asset digest status = %d", status)
	}
	if err := os.WriteFile(filepath.Join(packageDir, "index.html"), []byte("mutated"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, _ = request(http.MethodGet, assetPath, cookies, nil)
	if status != http.StatusBadGateway {
		t.Fatalf("changed widget asset status = %d", status)
	}
	status, _ = request(http.MethodPost, base+"/sources/choices/snapshot", otherCookies, widgetReq)
	if status != http.StatusNotFound {
		t.Fatalf("other user snapshot status = %d", status)
	}
	status, body = request(http.MethodGet, "/v1/projects", cookies, nil)
	var projects struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &projects) != nil || len(projects.Projects) == 0 {
		t.Fatalf("projects: %d %s", status, body)
	}
	projectID := projects.Projects[0].ID
	backend, mode, _, err := pod.DataStore.ResolveBackend(context.Background(), ownerUserID, projectID)
	if err != nil || mode != datastore.ModeHosted {
		t.Fatalf("hosted artifact backend: %s %v", mode, err)
	}
	conversation, err := backend.CreateConversation(context.Background(), datastore.Conversation{ProjectID: projectID, OwnerUserID: ownerUserID, Title: "Artifact inspect fixture"})
	if err != nil {
		t.Fatal(err)
	}
	toolOutputs, ok := backend.(datastore.ToolOutputArtifacts)
	if !ok {
		t.Fatal("hosted tool output store unavailable")
	}
	chatArtifact, err := toolOutputs.SaveToolOutput(context.Background(), datastore.ToolOutputArtifact{ProjectID: projectID, ConversationID: conversation.ID, CallID: "large-call", Status: "finished", Content: `{"items":[{"id":"exact-0001"}]}`, ExpiresAt: func() *time.Time { expiry := time.Now().UTC().Add(time.Hour); return &expiry }()})
	if err != nil {
		t.Fatal(err)
	}
	chatArtifactPath := "/v1/chat/conversations/" + conversation.ID + "/tool-outputs/" + chatArtifact.ID + "?project_id=" + projectID
	status, body = request(http.MethodGet, chatArtifactPath+"&view=inspect", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"projection":"ui"`)) || !bytes.Contains(body, []byte(`"artifact_id":"`+chatArtifact.ID+`"`)) {
		t.Fatalf("browser inspect: %d %s", status, body)
	}
	status, body = request(http.MethodGet, chatArtifactPath+"&view=page&limit=16", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"has_more":true`)) {
		t.Fatalf("browser page: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, chatArtifactPath+"&view=inspect", otherCookies, nil)
	if status != http.StatusNotFound && status != http.StatusForbidden {
		t.Fatalf("cross-user browser inspect status = %d", status)
	}
	if _, err := pod.DB.Exec(`UPDATE lma_chat_tool_outputs SET expires_at=? WHERE id=?`, time.Now().UTC().Add(-time.Second), chatArtifact.ID); err != nil {
		t.Fatal(err)
	}
	status, _ = request(http.MethodGet, chatArtifactPath+"&view=inspect", cookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("expired hosted artifact status = %d", status)
	}
	block := datastore.WidgetBlock{InstanceID: uuid.NewString(), ConnectorID: connectorID, PluginID: "widget-fixture", WidgetID: "picker", Revision: 1, Mode: "live", Label: "Picker"}
	searchBlock := datastore.WidgetBlock{InstanceID: uuid.NewString(), ConnectorID: connectorID, PluginID: "widget-fixture", WidgetID: "search", Revision: 1, Mode: "live", Label: "Search"}
	collectionBlock := datastore.WidgetBlock{InstanceID: uuid.NewString(), ConnectorID: connectorID, PluginID: "widget-fixture", WidgetID: "collection", Revision: 1, Mode: "live", Label: "Collection"}
	layout := dashboardPayload{ProjectID: projectID, Widgets: []dashboardWidget{{Block: block, Size: "normal"}, {Block: searchBlock, Size: "normal"}, {Block: collectionBlock, Size: "normal"}}}
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", cookies, layout)
	if status != http.StatusOK {
		t.Fatalf("save dashboard: %d %s", status, body)
	}
	tall := 2
	withHeight := layout
	withHeight.Widgets = append([]dashboardWidget(nil), layout.Widgets...)
	withHeight.Widgets[0].Height = &tall
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", cookies, withHeight)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"height":2`)) {
		t.Fatalf("save widget height: %d %s", status, body)
	}
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", cookies, layout)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"height":2`)) {
		t.Fatalf("legacy dashboard save erased height: %d %s", status, body)
	}
	invalidHeight := 3
	withHeight.Widgets[0].Height = &invalidHeight
	status, _ = request(http.MethodPut, "/v1/widgets/dashboard", cookies, withHeight)
	if status != http.StatusBadRequest {
		t.Fatalf("invalid widget height status = %d", status)
	}
	withSystemTiles := layout
	withSystemTiles.SystemTiles = []systemTile{{ID: "system:devices", Size: "wide", Height: 1}}
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", cookies, withSystemTiles)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"system:devices"`)) {
		t.Fatalf("save Overview tile: %d %s", status, body)
	}
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", cookies, layout)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"system:devices"`)) {
		t.Fatalf("legacy dashboard save erased Overview tiles: %d %s", status, body)
	}
	var savedLayout dashboardPayload
	if err := json.Unmarshal(body, &savedLayout); err != nil || savedLayout.Revision == "" {
		t.Fatalf("dashboard revision missing: %v %s", err, body)
	}
	layout.Revision = savedLayout.Revision
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", cookies, layout)
	if status != http.StatusOK {
		t.Fatalf("versioned dashboard save: %d %s", status, body)
	}
	status, _ = request(http.MethodPut, "/v1/widgets/dashboard", cookies, layout)
	if status != http.StatusConflict {
		t.Fatalf("stale dashboard revision status = %d", status)
	}
	layout.Revision = ""
	withSystemTiles.SystemTiles[0].ID = "system:unknown"
	status, _ = request(http.MethodPut, "/v1/widgets/dashboard", cookies, withSystemTiles)
	if status != http.StatusBadRequest {
		t.Fatalf("unknown Overview tile status = %d", status)
	}
	instancePath := "/v1/widget-instances/" + searchBlock.InstanceID
	status, body = request(http.MethodGet, instancePath, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"state_version":1`)) || !bytes.Contains(body, []byte(`"state_schema"`)) {
		t.Fatalf("inspect saved widget instance: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, instancePath, otherCookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("other user widget instance status = %d", status)
	}
	workspacePath := "/v1/widgets/workspace-layout?project_id=" + projectID
	status, body = request(http.MethodGet, workspacePath, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"canvas_widgets":[]`)) {
		t.Fatalf("empty workspace layout: %d %s", status, body)
	}
	workspaceLayout := workspaceWidgetLayout{ProjectID: projectID, CanvasWidgets: []workspaceWidgetTile{{InstanceID: searchBlock.InstanceID, Size: "normal", Height: 1}}, SidePanels: []workspaceWidgetTile{}}
	status, body = request(http.MethodPut, "/v1/widgets/workspace-layout", cookies, workspaceLayout)
	if status != http.StatusOK || !bytes.Contains(body, []byte(searchBlock.InstanceID)) {
		t.Fatalf("save workspace layout: %d %s", status, body)
	}
	var savedWorkspace workspaceWidgetLayout
	if err := json.Unmarshal(body, &savedWorkspace); err != nil || savedWorkspace.Revision == "" {
		t.Fatalf("workspace layout revision missing: %v %s", err, body)
	}
	status, body = request(http.MethodGet, workspacePath, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"height":1`)) {
		t.Fatalf("reload workspace layout: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, workspacePath, otherCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("cross-user workspace layout status = %d", status)
	}
	workspaceLayout.Revision = savedWorkspace.Revision
	workspaceLayout.SidePanels = []workspaceWidgetTile{{InstanceID: searchBlock.InstanceID, Size: "normal"}}
	status, _ = request(http.MethodPut, "/v1/widgets/workspace-layout", cookies, workspaceLayout)
	if status != http.StatusBadRequest {
		t.Fatalf("duplicate workspace widget status = %d", status)
	}
	workspaceLayout.SidePanels = []workspaceWidgetTile{}
	workspaceLayout.CanvasWidgets[0].InstanceID = uuid.NewString()
	status, _ = request(http.MethodPut, "/v1/widgets/workspace-layout", cookies, workspaceLayout)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("unknown workspace widget status = %d", status)
	}
	workspaceLayout.CanvasWidgets[0].InstanceID = searchBlock.InstanceID
	status, body = request(http.MethodPut, "/v1/widgets/workspace-layout", cookies, workspaceLayout)
	if status != http.StatusOK {
		t.Fatalf("versioned workspace save: %d %s", status, body)
	}
	status, _ = request(http.MethodPut, "/v1/widgets/workspace-layout", cookies, workspaceLayout)
	if status != http.StatusConflict {
		t.Fatalf("stale workspace layout status = %d", status)
	}
	status, body = request(http.MethodGet, "/v1/widget-instances?limit=6", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(searchBlock.InstanceID)) {
		t.Fatalf("discover instances: %d %s", status, body)
	}
	stateKey := uuid.NewString()
	stateChange := map[string]any{"expected_version": 1, "idempotency_key": stateKey, "state": map[string]any{"query": "music"}}
	status, body = request(http.MethodPost, instancePath+"/state", cookies, stateChange)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"state_version":2`)) {
		t.Fatalf("set instance state: %d %s", status, body)
	}
	status, replay := request(http.MethodPost, instancePath+"/state", cookies, stateChange)
	if status != http.StatusOK || !bytes.Equal(body, replay) {
		t.Fatalf("idempotent state replay: %d %s", status, replay)
	}
	stateChange["state"] = map[string]any{"query": "different"}
	status, _ = request(http.MethodPost, instancePath+"/state", cookies, stateChange)
	if status != http.StatusConflict {
		t.Fatalf("idempotency key reused for different state status = %d", status)
	}
	stateChange["state"] = map[string]any{"query": "music"}
	stateChange["idempotency_key"] = uuid.NewString()
	status, _ = request(http.MethodPost, instancePath+"/state", cookies, stateChange)
	if status != http.StatusConflict {
		t.Fatalf("concurrent state conflict status = %d", status)
	}
	status, body = request(http.MethodGet, instancePath, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"query":"music"`)) {
		t.Fatalf("state after reload: %d %s", status, body)
	}
	status, body = request(http.MethodGet, instancePath+"/sources/results", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"music"`)) {
		t.Fatalf("source uses saved state: %d %s", status, body)
	}
	status, body = request(http.MethodPost, instancePath+"/refresh", cookies, map[string]any{"expected_version": 2, "idempotency_key": uuid.NewString(), "source_id": "results"})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"state_version":3`)) || !bytes.Contains(body, []byte(`"music"`)) {
		t.Fatalf("instance refresh: %d %s", status, body)
	}
	agentAudited := false
	agentRuntime := &widgetRuntime{db: pod.DB, connectors: tunnel.Store{DB: pod.DB}, mcp: mcp.Service{SessionUser: func(*http.Request) (*session.UserSessionData, error) {
		return &session.UserSessionData{UserID: ownerUserID}, nil
	}, OnAudit: func(_ context.Context, _ string, action, _, _, outcome string, detail map[string]any) {
		if action == "widget.instance.state" && outcome == "allowed" && detail["actor"] == "agent" {
			agentAudited = true
		}
	}}}
	agentRequest := httptest.NewRequest(http.MethodPost, "/v1/chat", nil)
	agentList, err := agentRuntime.agentInteract(context.Background(), agentRequest, ownerUserID, "list_instances", map[string]any{"limit": float64(6)}, []string{"widget-fixture"})
	if err != nil || !strings.Contains(agentList, searchBlock.InstanceID) {
		t.Fatalf("agent instance discovery: %s %v", agentList, err)
	}
	agentInspect, err := agentRuntime.agentInteract(context.Background(), agentRequest, ownerUserID, "use_instance", map[string]any{"instance_id": searchBlock.InstanceID, "operation": "inspect"}, []string{"widget-fixture"})
	if err != nil || !strings.Contains(agentInspect, `"controls"`) || strings.Contains(agentInspect, `"tree"`) {
		t.Fatalf("compact agent inspection: %s %v", agentInspect, err)
	}
	agentState, err := agentRuntime.agentInteract(context.Background(), agentRequest, ownerUserID, "use_instance", map[string]any{"instance_id": searchBlock.InstanceID, "operation": "state", "expected_version": float64(3), "idempotency_key": uuid.NewString(), "state": map[string]any{"query": "agent"}}, []string{"widget-fixture"})
	if err != nil || !strings.Contains(agentState, `"state_version":4`) {
		t.Fatalf("agent state change: %s %v", agentState, err)
	}
	if !agentAudited {
		t.Fatal("agent widget state change lacked actor attribution")
	}
	status, body = request(http.MethodGet, instancePath, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"query":"agent"`)) {
		t.Fatalf("human did not see agent state: %d %s", status, body)
	}
	status, body = request(http.MethodPost, instancePath+"/state", cookies, map[string]any{"expected_version": 4, "idempotency_key": uuid.NewString(), "state": map[string]any{"query": "human"}})
	if status != http.StatusOK {
		t.Fatalf("human handoff state: %d %s", status, body)
	}
	agentInspect, err = agentRuntime.agentInteract(context.Background(), agentRequest, ownerUserID, "use_instance", map[string]any{"instance_id": searchBlock.InstanceID, "operation": "inspect"}, []string{"widget-fixture"})
	if err != nil || !strings.Contains(agentInspect, `"query":"human"`) {
		t.Fatalf("agent did not see human state: %s %v", agentInspect, err)
	}
	if _, err = agentRuntime.agentInteract(context.Background(), agentRequest, ownerUserID, "use_instance", map[string]any{"instance_id": searchBlock.InstanceID, "operation": "inspect"}, []string{"other-plugin"}); err == nil {
		t.Fatal("agent bypassed plugin allowlist")
	}
	status, _ = request(http.MethodPost, "/v1/widget-instances/"+block.InstanceID+"/actions/choose", cookies, map[string]any{"expected_version": 1, "idempotency_key": uuid.NewString(), "event": "one"})
	if status != http.StatusForbidden {
		t.Fatalf("agent self-approval status = %d", status)
	}
	status, body = request(http.MethodPost, "/v1/widget-instances/"+collectionBlock.InstanceID+"/actions/open", cookies, map[string]any{"expected_version": 1, "idempotency_key": uuid.NewString(), "event": "one"})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"state_version":2`)) {
		t.Fatalf("instance action: %d %s", status, body)
	}
	status, body = request(http.MethodGet, "/v1/widgets/dashboard?project_id="+projectID, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(block.InstanceID)) {
		t.Fatalf("reload dashboard: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, "/v1/widgets/dashboard?project_id="+projectID, otherCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("other user dashboard status = %d", status)
	}
	var first, second struct {
		ID        string    `json:"id"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	for i, name := range []string{"Music", "Metrics"} {
		status, body = request(http.MethodPost, "/v1/widgets/dashboards", cookies, map[string]any{"project_id": projectID, "name": name})
		if status != http.StatusCreated {
			t.Fatalf("create named dashboard %q: %d %s", name, status, body)
		}
		if i == 0 {
			_ = json.Unmarshal(body, &first)
		} else {
			_ = json.Unmarshal(body, &second)
		}
	}
	if first.ID == "" || second.ID == "" || first.ID == second.ID {
		t.Fatal("named dashboard IDs were not distinct")
	}
	namedPath := "/v1/widgets/dashboards/" + first.ID + "?project_id=" + projectID
	status, body = request(http.MethodPut, namedPath, cookies, map[string]any{"project_id": projectID, "name": "Music renamed", "widgets": []dashboardWidget{{Block: block, Size: "normal"}}})
	if status != http.StatusOK {
		t.Fatalf("save named dashboard: %d %s", status, body)
	}
	status, _ = request(http.MethodPut, namedPath, cookies, map[string]any{"project_id": projectID, "name": "stale change", "widgets": []dashboardWidget{{Block: block, Size: "normal"}}, "expected_updated_at": first.UpdatedAt.Format(time.RFC3339Nano)})
	if status != http.StatusConflict {
		t.Fatalf("stale named dashboard update status = %d", status)
	}
	status, body = request(http.MethodGet, namedPath, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(block.InstanceID)) || !bytes.Contains(body, []byte("Music renamed")) {
		t.Fatalf("reload named dashboard: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, namedPath, otherCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("other user named dashboard status = %d", status)
	}
	status, _ = request(http.MethodPut, namedPath, otherCookies, map[string]any{"project_id": projectID, "name": "stolen", "widgets": []dashboardWidget{}})
	if status != http.StatusForbidden {
		t.Fatalf("other user named dashboard update status = %d", status)
	}
	copyBlock := block
	copyBlock.InstanceID = uuid.NewString()
	secondPath := "/v1/widgets/dashboards/" + second.ID + "?project_id=" + projectID
	status, body = request(http.MethodPut, secondPath, cookies, map[string]any{"project_id": projectID, "name": "Metrics", "widgets": []dashboardWidget{{Block: copyBlock, Size: "wide"}}})
	if status != http.StatusOK || !bytes.Contains(body, []byte(copyBlock.InstanceID)) {
		t.Fatalf("copy widget to second dashboard: %d %s", status, body)
	}
	status, body = request(http.MethodGet, namedPath, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(block.InstanceID)) {
		t.Fatalf("source dashboard changed after copy: %d %s", status, body)
	}
	status, body = request(http.MethodGet, "/v1/widgets/dashboards?project_id="+projectID, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(first.ID)) || !bytes.Contains(body, []byte(second.ID)) {
		t.Fatalf("list named dashboards: %d %s", status, body)
	}
	status, _ = request(http.MethodDelete, namedPath, cookies, map[string]any{"project_id": projectID, "confirm_name": "wrong"})
	if status != http.StatusBadRequest {
		t.Fatalf("delete without matching name status = %d", status)
	}
	status, _ = request(http.MethodDelete, namedPath, cookies, map[string]any{"project_id": projectID, "confirm_name": "Music renamed"})
	if status != http.StatusNoContent {
		t.Fatalf("delete named dashboard status = %d", status)
	}
	status, _ = request(http.MethodGet, namedPath, cookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("deleted dashboard status = %d", status)
	}
	status, body = request(http.MethodGet, secondPath, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(copyBlock.InstanceID)) {
		t.Fatalf("second dashboard changed by deletion: %d %s", status, body)
	}
	status, body = request(http.MethodGet, "/v1/widgets/dashboard?project_id="+projectID, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(block.InstanceID)) {
		t.Fatalf("overview changed by named dashboard deletion: %d %s", status, body)
	}
	snapshotBlock := block
	snapshotBlock.InstanceID = uuid.NewString()
	snapshotBlock.Mode = "snapshot"
	snapshotBlock.Snapshot = map[string]datastore.WidgetSourceSnapshot{"choices": {Data: "forged"}}
	layout.Widgets = append(layout.Widgets, dashboardWidget{Block: snapshotBlock, Size: "wide"})
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", cookies, layout)
	if status != http.StatusOK || bytes.Contains(body, []byte("forged")) || !bytes.Contains(body, []byte(`"id":"one"`)) {
		t.Fatalf("trusted dashboard snapshot: %d %s", status, body)
	}
	snapshotPath := "/v1/widget-instances/" + snapshotBlock.InstanceID
	status, body = request(http.MethodGet, snapshotPath+"/sources/choices", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"id":"one"`)) {
		t.Fatalf("read saved instance snapshot: %d %s", status, body)
	}
	status, _ = request(http.MethodPost, snapshotPath+"/state", cookies, map[string]any{"expected_version": 1, "idempotency_key": uuid.NewString(), "state": map[string]any{}})
	if status != http.StatusConflict {
		t.Fatalf("mutate saved snapshot status = %d", status)
	}
	status, body = request(http.MethodPost, base+"/actions/forged/invoke", cookies, widgetReq)
	if status != http.StatusNotFound {
		t.Fatalf("forged action: %d %s", status, body)
	}
	actionReq := map[string]any{"revision": 1, "event": "one"}
	status, body = request(http.MethodPost, base+"/actions/choose/invoke", cookies, actionReq)
	if status != http.StatusForbidden {
		t.Fatalf("confirmation bypass: %d %s", status, body)
	}
	status, body = request(http.MethodPost, base+"/actions/choose/approve", cookies, map[string]any{"revision": 1, "event": "forged"})
	if status != http.StatusBadRequest {
		t.Fatalf("forged select: %d %s", status, body)
	}
	status, body = request(http.MethodPost, base+"/actions/choose/approve", cookies, actionReq)
	var approved mcp.ToolApproval
	if json.Unmarshal(body, &approved) != nil || status != http.StatusCreated || approved.ID == "" {
		t.Fatalf("approval: %d %s", status, body)
	}
	actionReq["approval_id"] = approved.ID
	status, body = request(http.MethodPost, base+"/actions/choose/invoke", cookies, actionReq)
	if status != http.StatusOK {
		t.Fatalf("approved action: %d %s", status, body)
	}
	status, _ = request(http.MethodPost, base+"/actions/choose/invoke", cookies, actionReq)
	if status != http.StatusConflict {
		t.Fatalf("reused approval status = %d", status)
	}
	documentBase := "/v1/widgets/" + connectorID + "/widget-fixture/document/actions/inspect_canvas"
	documentBefore := map[string]any{"content": "before edit", "language": "go", "title": "main.go"}
	status, _ = request(http.MethodPost, documentBase+"/approve", cookies, map[string]any{"revision": 1})
	if status != http.StatusBadRequest {
		t.Fatalf("missing Canvas document status = %d", status)
	}
	status, body = request(http.MethodPost, documentBase+"/approve", cookies, map[string]any{"revision": 1, "document": documentBefore})
	var documentApproval mcp.ToolApproval
	if status != http.StatusCreated || json.Unmarshal(body, &documentApproval) != nil || documentApproval.ID == "" {
		t.Fatalf("document approval: %d %s", status, body)
	}
	status, _ = request(http.MethodPost, documentBase+"/invoke", cookies, map[string]any{"revision": 1, "document": map[string]any{"content": "after edit", "language": "go", "title": "main.go"}, "approval_id": documentApproval.ID})
	if status == http.StatusOK {
		t.Fatal("document edit reused an approval for different bytes")
	}
	status, body = request(http.MethodPost, documentBase+"/invoke", cookies, map[string]any{"revision": 1, "document": documentBefore, "approval_id": documentApproval.ID})
	if status != http.StatusOK || !bytes.Contains(body, []byte("before edit")) {
		t.Fatalf("exact document action: %d %s", status, body)
	}
	status, _ = request(http.MethodPost, documentBase+"/invoke", otherCookies, map[string]any{"revision": 1, "document": documentBefore, "approval_id": documentApproval.ID})
	if status != http.StatusNotFound {
		t.Fatalf("other owner document action status = %d", status)
	}

	status, body = request(http.MethodPost, base+"/sources/choices/subscriptions", cookies, widgetReq)
	var subscription struct {
		ID string `json:"subscription_id"`
	}
	if json.Unmarshal(body, &subscription) != nil || status != http.StatusCreated || subscription.ID == "" {
		t.Fatalf("subscribe: %d %s", status, body)
	}
	status, body = request(http.MethodGet, "/v1/widgets/subscriptions/"+subscription.ID, cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"status":"ready"`)) {
		t.Fatalf("subscription snapshot: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, "/v1/widgets/subscriptions/"+subscription.ID, otherCookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("other user subscription status = %d", status)
	}
	status, _ = request(http.MethodGet, "/v1/widgets/subscriptions/"+subscription.ID+"/events", otherCookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("other user subscription stream status = %d", status)
	}
	streamReq, _ := http.NewRequest(http.MethodGet, url+"/v1/widgets/subscriptions/"+subscription.ID+"/events", nil)
	for _, cookie := range cookies {
		streamReq.AddCookie(cookie)
	}
	streamResp, err := client.Do(streamReq)
	if err != nil {
		t.Fatal(err)
	}
	if streamResp.StatusCode != http.StatusOK || streamResp.Header.Get("Content-Type") != "text/event-stream" {
		streamResp.Body.Close()
		t.Fatalf("stream response: %d %s", streamResp.StatusCode, streamResp.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(streamResp.Body)
	var firstSequence uint64
	samples := 0
	for samples < 2 && scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var envelope widgetEnvelope
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &envelope) != nil || envelope.Status != "ready" || envelope.Sequence == 0 {
			streamResp.Body.Close()
			t.Fatalf("invalid stream envelope: %q", line)
		}
		if samples > 0 && envelope.Sequence <= firstSequence {
			streamResp.Body.Close()
			t.Fatalf("stream sequence did not advance: %d <= %d", envelope.Sequence, firstSequence)
		}
		firstSequence = envelope.Sequence
		samples++
	}
	streamResp.Body.Close()
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if samples != 2 {
		t.Fatalf("stream returned %d snapshots, want 2", samples)
	}
	status, _ = request(http.MethodDelete, "/v1/widgets/subscriptions/"+subscription.ID, cookies, nil)
	if status != http.StatusNoContent {
		t.Fatalf("unsubscribe status = %d", status)
	}
	audioBase := "/v1/widgets/" + connectorID + "/audio/outputs"
	status, body = request(http.MethodPost, audioBase+"/actions/route/approve", cookies, map[string]any{"revision": 1, "event": "one"})
	var audioApproval mcp.ToolApproval
	if json.Unmarshal(body, &audioApproval) != nil || status != http.StatusCreated || audioApproval.ID == "" {
		t.Fatalf("audio approval: %d %s", status, body)
	}
	status, body = request(http.MethodPost, audioBase+"/actions/route/invoke", cookies, map[string]any{"revision": 1, "event": "one", "approval_id": audioApproval.ID})
	if status != http.StatusConflict {
		t.Fatalf("unsafe audio route status = %d body=%s", status, body)
	}
	if _, err := os.Stat(routeMarker); !os.IsNotExist(err) {
		t.Fatalf("audio route executed after failed safety check: %v", err)
	}

	status, body = request(http.MethodGet, "/v1/mcp/audit", cookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"origin":"widget:widget-fixture/picker/action/choose"`)) {
		t.Fatalf("widget audit origin: %d %s", status, body)
	}
	layout.Widgets = layout.Widgets[1:]
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", cookies, layout)
	if status != http.StatusOK {
		t.Fatalf("remove dashboard instance: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, "/v1/widget-instances/"+block.InstanceID, cookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("removed instance still available: %d", status)
	}
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for {
		status, body = request(http.MethodPost, searchBase+"/sources/summary/snapshot", cookies, map[string]any{"revision": 1, "state": map[string]any{"query": "song"}})
		if status == http.StatusServiceUnavailable {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("offline reactive snapshot: %d %s", status, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

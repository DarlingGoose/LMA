package apiserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/google/uuid"
)

func TestStoreWidgetInstallDiscoveryAndOverviewPin(t *testing.T) {
	dsn := startTempMariaDB(t)
	secret, peer := strings.Repeat("s", 48), strings.Repeat("p", 48)
	pod, baseURL := startModelsPod(t, dsn, "store-widget-pod", secret, peer, nil)
	_, connectorID, token, ownerCookies := registerUserAndDevice(t, pod, baseURL, "store_widget_owner", "WidgetOwner!2026")
	_, _, _, otherCookies := registerUserAndDevice(t, pod, baseURL, "store_widget_other", "WidgetOther!2026")
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := plugins.MigrateStore(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	packageBytes := []byte(`<button type="button">Fixture player</button>`)
	packageSum := sha256.Sum256(packageBytes)
	packageDigest := hex.EncodeToString(packageSum[:])
	manifest := `version: 1
id: store-player
name: Store player
description: A safe Store widget fixture
kind: command
enabled: true
tools:
  - name: current
    description: Read fixture song
    command: /bin/echo
    args: ['{"song":"Fixture song"}']
    read_only: true
widgets:
  - id: player
    name: Store player
    description: A player installed from the Store
    revision: 1
    sources:
      - id: current
        tool: current
        decoder: json
        refresh: polling
        interval_seconds: 2
    root:
      type: text
      value: $sources.current.song
	view:
	  package_id: store-player
	  entry: player.html
	  version: 1.0.0
	  digest: ` + packageDigest + `
	  capabilities: [snapshot]
`
	manifest = strings.ReplaceAll(manifest, "\t", "    ")
	store := plugins.Store{DB: db}
	published, err := store.Publish(context.Background(), "store-player", "Store player", "Safe Store widget", nil, manifest, "publisher", "publisher", plugins.TrustCommunity)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveWidgetPackages(context.Background(), published.ID, map[string][]byte{"store-player/1.0.0/player.html": packageBytes}); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetBySlug(context.Background(), "store-player")
	if err != nil || stored.WidgetPackages["store-player/1.0.0/player.html"] != base64.StdEncoding.EncodeToString(packageBytes) {
		t.Fatalf("stored widget package: %v", err)
	}
	pluginDir := t.TempDir()
	bootstrap := plugins.Plugin{Version: 1, ID: "bootstrap", Name: "Bootstrap", Kind: "command", Enabled: true, Tools: []plugins.CommandToolSpec{{Name: "echo", Description: "Bootstrap tool", Command: "/bin/echo", Args: []string{"ok"}, ReadOnly: true}}}
	connected := make(chan int64, 1)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL: baseURL, ConnectorID: connectorID, Token: token, DeviceName: "store-widget-device",
		PluginRunner: plugins.NewCommandRunner([]plugins.Plugin{bootstrap}, nil), PluginsDir: pluginDir, AllowRemotePluginInstall: true,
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
	request := func(method, path string, cookies []*http.Cookie, body any) (int, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, baseURL+path, reader)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("Origin", "https://lma.darlinggoose.com")
		}
		for _, cookie := range cookies {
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
	status, body := request(http.MethodGet, "/v1/plugins/store?view=widgets&q=Store%20player", ownerCookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"parent_slug":"store-player"`)) {
		t.Fatalf("public widget listing: %d %s", status, body)
	}
	managePath := "/v1/connectors/" + connectorID + "/plugins/manage"
	install := map[string]any{"action": "install", "slug": "store-player", "plugin_id": "store-player"}
	status, _ = request(http.MethodPost, managePath, otherCookies, install)
	if status != http.StatusForbidden {
		t.Fatalf("other user install status = %d", status)
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, install)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"ok":true`)) {
		t.Fatalf("owner install: %d %s", status, body)
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, install)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"install_count":1`)) {
		t.Fatalf("repeat install should not count a second package: %d %s", status, body)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "store-player.yaml")); err != nil {
		t.Fatalf("installed manifest missing: %v", err)
	}
	installedAsset, err := plugins.ReadWidgetAsset(pluginDir, "store-player", "player", 1, packageDigest)
	if err != nil || !bytes.Equal(installedAsset, packageBytes) {
		t.Fatalf("installed package asset: %q %v", installedAsset, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		status, body = request(http.MethodGet, "/v1/connectors", ownerCookies, nil)
		if status == http.StatusOK && bytes.Contains(body, []byte(`"plugin_id":"store-player"`)) && bytes.Contains(body, []byte(`"id":"player"`)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("installed widget not advertised: %d %s", status, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
	assetURL := "/v1/widgets/" + connectorID + "/store-player/player/assets/" + packageDigest + "?revision=1"
	status, body = request(http.MethodGet, assetURL, ownerCookies, nil)
	if status != http.StatusOK || !bytes.Equal(body, packageBytes) {
		t.Fatalf("installed Store package endpoint: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, assetURL, otherCookies, nil)
	if status != http.StatusNotFound {
		t.Fatalf("other user Store package status = %d", status)
	}
	status, body = request(http.MethodGet, "/v1/projects", ownerCookies, nil)
	var projects struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &projects) != nil || len(projects.Projects) == 0 {
		t.Fatalf("owner projects: %d %s", status, body)
	}
	projectID := projects.Projects[0].ID
	block := datastore.WidgetBlock{InstanceID: uuid.NewString(), ConnectorID: connectorID, PluginID: "store-player", WidgetID: "player", Revision: 1, Mode: "live", Label: "Store player"}
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", ownerCookies, dashboardPayload{ProjectID: projectID, Widgets: []dashboardWidget{{Block: block, Size: "normal"}}})
	if status != http.StatusOK {
		t.Fatalf("pin installed widget: %d %s", status, body)
	}
	status, body = request(http.MethodGet, "/v1/widgets/dashboard?project_id="+projectID, ownerCookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(block.InstanceID)) {
		t.Fatalf("reload pinned widget: %d %s", status, body)
	}
	status, _ = request(http.MethodGet, "/v1/widgets/dashboard?project_id="+projectID, otherCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("other user dashboard status = %d", status)
	}
	status, body = request(http.MethodPost, "/v1/widgets/"+connectorID+"/store-player/player/sources/current/snapshot", ownerCookies, map[string]any{"revision": 1})
	if status != http.StatusOK || !bytes.Contains(body, []byte("Fixture song")) {
		t.Fatalf("installed widget snapshot: %d %s", status, body)
	}
	componentManifest := `version: 1
id: library-test
name: Library test
description: Metadata-only component fixture
kind: component
enabled: true
component_contract_version: 1
package_version: 1.0.0
components:
  - id: library-test/card
    version: 1.0.0
    accessibility:
      role: group
      keyboard: true
    runtime:
      kind: sandbox
      permissions: [snapshot]
`
	if _, err := store.Publish(context.Background(), "library-test", "Library test", "Metadata-only component fixture", nil, componentManifest, "publisher", "publisher", plugins.TrustCommunity); err != nil {
		t.Fatal(err)
	}
	previewRequest := map[string]any{"action": "preview_install", "slug": "library-test", "plugin_id": "library-test"}
	status, _ = request(http.MethodPost, managePath, otherCookies, previewRequest)
	if status != http.StatusForbidden {
		t.Fatalf("other user component preview status = %d", status)
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, previewRequest)
	var previewResponse struct {
		ComponentPreview struct {
			Lock struct {
				SHA256  string `json:"sha256"`
				Entries []any  `json:"entries"`
			} `json:"lock"`
		} `json:"component_preview"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &previewResponse) != nil || len(previewResponse.ComponentPreview.Lock.Entries) != 2 || previewResponse.ComponentPreview.Lock.SHA256 == "" {
		t.Fatalf("component preview: %d %s", status, body)
	}
	status, _ = request(http.MethodPost, managePath, ownerCookies, map[string]any{"action": "install", "slug": "library-test", "plugin_id": "library-test"})
	if status == http.StatusOK {
		t.Fatal("component install without approved lock succeeded")
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, map[string]any{"action": "install", "slug": "library-test", "plugin_id": "library-test", "approved_lock_sha256": previewResponse.ComponentPreview.Lock.SHA256})
	if status != http.StatusOK {
		t.Fatalf("component install: %d %s", status, body)
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, map[string]any{"action": "inspect_components", "plugin_id": "library-test"})
	if status != http.StatusOK || !bytes.Contains(body, []byte(previewResponse.ComponentPreview.Lock.SHA256)) {
		t.Fatalf("component inspect: %d %s", status, body)
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, map[string]any{"action": "uninstall", "plugin_id": "library-test"})
	if status != http.StatusOK {
		t.Fatalf("component uninstall: %d %s", status, body)
	}
	dependentManifest := `version: 1
id: app-test
name: App test
description: Component dependency fixture
kind: component
enabled: true
component_contract_version: 1
package_version: 1.0.0
plugin_dependencies:
  - id: library-test
    version: ^1.0.0
components:
  - id: app-test/panel
    version: 1.0.0
    accessibility:
      role: group
      keyboard: true
    runtime:
      kind: sandbox
    dependencies:
      - id: library-test/card
        version: ^1.0.0
`
	if _, err := store.Publish(context.Background(), "app-test", "App test", "Component dependency fixture", nil, dependentManifest, "publisher", "publisher", plugins.TrustCommunity); err != nil {
		t.Fatal(err)
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, map[string]any{"action": "preview_install", "slug": "app-test", "plugin_id": "app-test"})
	previewResponse.ComponentPreview.Lock.Entries = nil
	previewResponse.ComponentPreview.Lock.SHA256 = ""
	if status != http.StatusOK || json.Unmarshal(body, &previewResponse) != nil || len(previewResponse.ComponentPreview.Lock.Entries) != 4 {
		t.Fatalf("transitive Store preview: %d %s", status, body)
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, map[string]any{"action": "install", "slug": "app-test", "plugin_id": "app-test", "approved_lock_sha256": previewResponse.ComponentPreview.Lock.SHA256})
	if status != http.StatusOK {
		t.Fatalf("transitive Store install: %d %s", status, body)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "library-test.yaml")); err != nil {
		t.Fatalf("dependency was not installed from Store: %v", err)
	}
	status, _ = request(http.MethodPost, managePath, ownerCookies, map[string]any{"action": "uninstall", "plugin_id": "library-test"})
	if status == http.StatusOK {
		t.Fatal("dependent package uninstall succeeded")
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, map[string]any{"action": "uninstall", "plugin_id": "app-test"})
	if status != http.StatusOK {
		t.Fatalf("dependent uninstall: %d %s", status, body)
	}
	status, body = request(http.MethodPost, managePath, ownerCookies, map[string]any{"action": "uninstall", "plugin_id": "library-test"})
	if status != http.StatusOK {
		t.Fatalf("dependency uninstall: %d %s", status, body)
	}
}

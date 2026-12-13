package apiserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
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
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/google/uuid"
)

func TestWidgetRoutesThroughMCPAndAudit(t *testing.T) {
	dsn := startTempMariaDB(t)
	secret := strings.Repeat("w", 48)
	peer := strings.Repeat("q", 48)
	pod, url := startModelsPod(t, dsn, "widget-pod", secret, peer, nil)
	_, connectorID, token, cookies := registerUserAndDevice(t, pod, url, "widget_owner", "WidgetPass!2026")
	_, _, _, otherCookies := registerUserAndDevice(t, pod, url, "widget_other", "WidgetOtherPass!2026")

	fixture := plugins.Plugin{
		Version: 1, ID: "widget-fixture", Name: "Widget fixture", Kind: "command", Enabled: true,
		Tools: []plugins.CommandToolSpec{
			{Name: "choices", Description: "Read choices", Command: "/bin/echo", Args: []string{`{"items":[{"id":"one","name":"One"}]}`}, ReadOnly: true},
			{Name: "choose", Description: "Choose one", Command: "/bin/echo", Args: []string{"{{output}}"}, Parameters: map[string]plugins.ParamSpec{"output": {Type: "string", Required: true, Enum: []string{"one"}}}},
		},
		Widgets: []plugins.WidgetDefinition{{
			ID: "picker", Name: "Picker", Revision: 1,
			Sources: []plugins.WidgetSource{{ID: "choices", Tool: "choices", Decoder: "json", Refresh: "polling", IntervalSeconds: 2}},
			Actions: []plugins.WidgetAction{{ID: "choose", Tool: "choose", Confirm: true, Arguments: map[string]any{"output": "$event.value"}}},
			Root:    plugins.WidgetNode{Type: "select", ActionID: "choose", Options: "$sources.choices.items", OptionLabel: "name", OptionValue: "id"},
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
		PluginRunner: plugins.NewCommandRunner([]plugins.Plugin{fixture, audioFixture}, nil), PluginsDir: pluginDir,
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
	base := "/v1/widgets/" + connectorID + "/widget-fixture/picker"
	widgetReq := map[string]any{"revision": 1}
	status, body := request(http.MethodPost, base+"/sources/choices/snapshot", cookies, widgetReq)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"id":"one"`)) {
		t.Fatalf("snapshot: %d %s", status, body)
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
	block := datastore.WidgetBlock{InstanceID: uuid.NewString(), ConnectorID: connectorID, PluginID: "widget-fixture", WidgetID: "picker", Revision: 1, Mode: "live", Label: "Picker"}
	layout := dashboardPayload{ProjectID: projectID, Widgets: []dashboardWidget{{Block: block, Size: "normal"}}}
	status, body = request(http.MethodPut, "/v1/widgets/dashboard", cookies, layout)
	if status != http.StatusOK {
		t.Fatalf("save dashboard: %d %s", status, body)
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
		ID string `json:"id"`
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
}

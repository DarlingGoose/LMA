package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestSDKCatalogWidgetAvailableToChat(t *testing.T) {
	pkg, err := plugins.LoadSDKPackage(filepath.Join("..", "..", "examples", "plugin-sdk", "catalog"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := plugins.InstallSDKPackage(dir, pkg); err != nil {
		t.Fatal(err)
	}
	widget := plugins.ExpandWidgetComponents(dir, pkg.Root.Candidate.Plugin.ID, pkg.Root.Candidate.Plugin.Widgets[0])
	if widget.Root.Type != "card" {
		t.Fatalf("shared component did not expand: %+v", widget.Root)
	}
	candidate := widgetCandidate{ConnectorID: "device", PluginID: pkg.Root.Candidate.Plugin.ID, DeviceName: "Demo", Definition: widget}
	svc := &Service{WidgetSnapshot: func(_ context.Context, _ *http.Request, _ datastore.WidgetBlock, _ string) (any, time.Time, error) {
		return pkg.Fixtures[0].Sources["results"], time.Now(), nil
	}}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	if out, _, err := svc.runWidgetToolWithCandidates(context.Background(), req, []widgetCandidate{candidate}, "search_widgets", map[string]any{"query": "Catalog"}); err != nil || !strings.Contains(out, "sdk-catalog") {
		t.Fatalf("SDK widget search: %s %v", out, err)
	}
	if out, block, err := svc.runWidgetToolWithCandidates(context.Background(), req, []widgetCandidate{candidate}, "show_widget", map[string]any{"widget_ref": candidate.ref(), "mode": "snapshot"}); err != nil || block == nil || !strings.Contains(out, "Blue Train") {
		t.Fatalf("SDK widget snapshot: %s %+v %v", out, block, err)
	}
}

func TestWidgetToolsSearchShowAndSnapshot(t *testing.T) {
	candidates := []widgetCandidate{
		{ConnectorID: "device-a", PluginID: "gpu", DeviceName: "Desktop", Definition: plugins.WidgetDefinition{ID: "metrics", Name: "GPU metrics", Revision: 2, Parameters: map[string]plugins.ParamSpec{"index": {Type: "integer", Default: "0"}}, Sources: []plugins.WidgetSource{{ID: "load"}}}},
		{ConnectorID: "device-b", PluginID: "gpu", DeviceName: "Laptop", Definition: plugins.WidgetDefinition{ID: "metrics", Name: "GPU metrics", Revision: 2}},
	}
	svc := &Service{WidgetSnapshot: func(_ context.Context, _ *http.Request, block datastore.WidgetBlock, source string) (any, time.Time, error) {
		return map[string]any{"percent": 42}, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), nil
	}}
	request := httptest.NewRequest("POST", "/", nil)
	out, block, err := svc.runWidgetToolWithCandidates(context.Background(), request, candidates, "search_widgets", map[string]any{"query": "gpu", "limit": float64(1)})
	if err != nil || block != nil {
		t.Fatalf("search: %v, %v", err, block)
	}
	var results struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if json.Unmarshal([]byte(out), &results) != nil || len(results.Items) != 1 || results.Total != 2 {
		t.Fatalf("unexpected search: %s", out)
	}
	if _, _, err := svc.runWidgetToolWithCandidates(context.Background(), request, candidates, "show_widget", map[string]any{"widget_ref": "gpu/metrics"}); err == nil {
		t.Fatal("ambiguous widget accepted")
	}
	if _, _, err := svc.runWidgetToolWithCandidates(context.Background(), request, candidates, "show_widget", map[string]any{"widget_ref": candidates[0].ref(), "parameters": map[string]any{"evil": "x"}}); err == nil {
		t.Fatal("unknown parameter accepted")
	}
	out, block, err = svc.runWidgetToolWithCandidates(context.Background(), request, candidates, "show_widget", map[string]any{"widget_ref": candidates[0].ref(), "mode": "snapshot"})
	if err != nil || block == nil || block.Snapshot["load"].Data == nil || !strings.Contains(out, "percent") {
		t.Fatalf("snapshot: out=%s block=%+v err=%v", out, block, err)
	}
	if block.Parameters["index"] != int64(0) {
		t.Fatalf("default parameter missing: %+v", block.Parameters)
	}
	svc.WidgetSnapshot = func(context.Context, *http.Request, datastore.WidgetBlock, string) (any, time.Time, error) {
		return nil, time.Time{}, errors.New("revoked")
	}
	if _, _, err := svc.runWidgetToolWithCandidates(context.Background(), request, candidates, "show_widget", map[string]any{"widget_ref": candidates[0].ref(), "mode": "snapshot"}); err == nil {
		t.Fatal("revoked source accepted")
	}
}

func TestWidgetInstanceToolsAreCompactAndDelegated(t *testing.T) {
	definitions, tools := registerWidgetTools(nil, nil, nil)
	if len(definitions) != 4 || tools[ToolListInstances].ToolName != "list_instances" || tools[ToolUseInstance].ToolName != "use_instance" {
		t.Fatalf("widget tool registration missing instance operations: %+v", tools)
	}
	called := false
	svc := &Service{WidgetInteract: func(_ context.Context, _ *http.Request, userID, tool string, args map[string]any, allowed []string) (string, error) {
		called = true
		if userID != "owner" || tool != "use_instance" || args["operation"] != "inspect" || len(allowed) != 1 || allowed[0] != "gpu" {
			t.Fatalf("incorrect widget interaction context: %s %s %+v %+v", userID, tool, args, allowed)
		}
		return `{"instance_id":"example"}`, nil
	}}
	out, block, err := svc.runWidgetTool(context.Background(), httptest.NewRequest("POST", "/", nil), "owner", "use_instance", map[string]any{"operation": "inspect"}, []string{"gpu"})
	if err != nil || block != nil || !called || !strings.Contains(out, "instance_id") {
		t.Fatalf("instance tool dispatch: %s %v %v", out, block, err)
	}
}

package plugins

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/widgetdata"
)

func TestReferenceWidgetManifests(t *testing.T) {
	for _, name := range []string{"system-widgets.example.yaml", "containers-widget.example.yaml", "mpris-player-widget.example.yaml", "audio-outputs-widget.example.yaml", "mcp-widget-fixture.example.yaml"} {
		t.Run(name, func(t *testing.T) {
			p, err := LoadFile(filepath.Join("../../configs/plugins", name))
			if err != nil {
				t.Fatal(err)
			}
			if err = p.Validate(); err != nil {
				t.Fatal(err)
			}
			if len(p.Widgets) == 0 {
				t.Fatal("missing widget")
			}
			for _, w := range p.Widgets {
				if w.Root.Type == "" {
					t.Fatal("missing root")
				}
			}
		})
	}
}

func TestReferenceWidgetsInstalledAndDiscovered(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"system-widgets.example.yaml", "containers-widget.example.yaml", "mpris-player-widget.example.yaml", "audio-outputs-widget.example.yaml"} {
		data, err := os.ReadFile(filepath.Join("../../configs/plugins", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	installed := LoadDir(dir, nil)
	if len(installed.Errors) != 0 || len(installed.Plugins) != 4 {
		t.Fatalf("installed plugins: %d loaded, errors: %+v", len(installed.Plugins), installed.Errors)
	}
	widgets := NewCommandRunner(installed.Plugins, nil).WidgetSummaries()
	if len(widgets) != 5 {
		t.Fatalf("discovered %d widgets; want 5", len(widgets))
	}
	seen := make(map[string]bool, len(widgets))
	for _, summary := range widgets {
		var widget WidgetDefinition
		if err := json.Unmarshal(summary.Definition, &widget); err != nil {
			t.Fatal(err)
		}
		seen[summary.PluginID+"/"+widget.ID] = true
	}
	for _, id := range []string{"system-widgets/machine", "system-widgets/graphics", "containers-widget/running", "mpris-player/player", "audio/outputs"} {
		if !seen[id] {
			t.Fatalf("missing installed widget %s", id)
		}
	}
}

func TestMCPFixtureHelperProcess(t *testing.T) {
	if os.Getenv("LMA_WIDGET_MCP_FIXTURE_TEST") != "1" {
		return
	}
	if err := widgetdata.ServeMCPFixture(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestMCPWidgetLiveProvider(t *testing.T) {
	p, err := LoadFile("../../configs/plugins/mcp-widget-fixture.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := mcp.NewManager(mcp.Config{Servers: []mcp.ServerConfig{{ID: p.ID, Name: p.Name, Transport: "stdio", Command: os.Args[0], Args: []string{"-test.run=^TestMCPFixtureHelperProcess$"}, Env: map[string]string{"LMA_WIDGET_MCP_FIXTURE_TEST": "1"}}}}, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err = manager.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	catalog, healthy := manager.Snapshot()
	if !healthy || len(MCPWidgetSummaries([]Plugin{p}, catalog)) != 1 {
		t.Fatalf("fixture not advertised: %+v", catalog)
	}
	result, err := manager.Call(ctx, mcp.CallRequest{ServerID: p.ID, ToolName: "sample_metrics", ExpectedSchemaHash: catalog.Servers[0].Tools[0].SchemaHash})
	if err != nil || result.Result.StructuredContent["value"] == nil {
		t.Fatalf("fixture call: %+v %v", result, err)
	}
}

func TestMCPWidgetCatalogResolution(t *testing.T) {
	p, err := LoadFile("../../configs/plugins/mcp-widget-fixture.example.yaml")
	if err != nil || p.Validate() != nil {
		t.Fatalf("fixture: %v", err)
	}
	tool := tunnel.MCPToolSummary{Name: "sample_metrics", ReadOnlyHint: true}
	catalog := &tunnel.MCPCapability{Servers: []tunnel.MCPServerSummary{{ID: p.ID, Healthy: true, Tools: []tunnel.MCPToolSummary{tool}}}}
	got := MCPWidgetSummaries([]Plugin{p}, catalog)
	if len(got) != 1 {
		t.Fatalf("healthy catalog yielded %d widgets", len(got))
	}
	var widget WidgetDefinition
	if json.Unmarshal(got[0].Definition, &widget) != nil || widget.ID != "sample" {
		t.Fatalf("wrong definition: %+v", widget)
	}
	catalog.Servers[0].Tools[0].ReadOnlyHint = false
	_, diagnostics := MCPWidgetSummariesWithDiagnostics([]Plugin{p}, catalog)
	if len(diagnostics) != 1 || diagnostics[0].WidgetID != "sample" || diagnostics[0].Property != "sources.metrics.tool" {
		t.Fatalf("missing per-widget rejection reason: %+v", diagnostics)
	}
	if got = MCPWidgetSummaries([]Plugin{p}, catalog); len(got) != 0 {
		t.Fatal("unsafe source was advertised")
	}
	catalog.Servers[0].Tools = nil
	if got = MCPWidgetSummaries([]Plugin{p}, catalog); len(got) != 0 {
		t.Fatal("missing tool was advertised")
	}
}

func TestMCPBackgroundProgressActionCompatibility(t *testing.T) {
	progress := WidgetAction{BackgroundProgress: true}
	mutation := tunnel.MCPToolSummary{ReadOnlyHint: false, DestructiveHint: false}
	if !mcpWidgetActionCompatible(progress, mutation) {
		t.Fatal("safe background progress action was omitted from the catalog")
	}
	if mcpWidgetActionCompatible(WidgetAction{}, mutation) {
		t.Fatal("ordinary unconfirmed mutation was accepted")
	}
	mutation.DestructiveHint = true
	if mcpWidgetActionCompatible(progress, mutation) {
		t.Fatal("destructive progress action was accepted")
	}
}

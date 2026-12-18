package mcp

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestManagerReadsOnlyAdvertisedUIResources(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(Config{Servers: []ServerConfig{syncTestServer(exe, "test-ui")}}, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	snapshot, _ := mgr.Snapshot()
	var ui *tunnel.MCPUIReference
	for _, tool := range snapshot.Servers[0].Tools {
		if tool.Name == "add" {
			ui = tool.UI
		}
	}
	if ui == nil || ui.AppResourceURI != "ui://test/add.html" || ui.A2UIResourceURI != "a2ui://test/add" {
		t.Fatalf("UI metadata lost: %+v", ui)
	}
	for _, format := range []string{"app", "a2ui"} {
		result, err := mgr.ReadUIResource(context.Background(), UIResourceRequest{ServerID: "test-ui", ToolName: "add", Format: format})
		if err != nil || result.Text == "" {
			t.Fatalf("%s UI read: %+v, %v", format, result, err)
		}
	}
	if _, err := mgr.ReadUIResource(context.Background(), UIResourceRequest{ServerID: "test-ui", ToolName: "echo_secret", Format: "app"}); err == nil {
		t.Fatal("unadvertised tool UI read allowed")
	}
	if _, err := mgr.ReadUIResource(context.Background(), UIResourceRequest{ServerID: "test-ui", ToolName: "add", Format: "https://evil.example"}); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("invalid UI format accepted: %v", err)
	}
}

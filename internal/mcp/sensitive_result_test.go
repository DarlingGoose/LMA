package mcp

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestSensitiveMediaCapabilitySurvivesInternalCall(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(syncTestServer(exe, "media-token-test"), "test", slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := client.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ordinary, err := client.CallToolWithAuth(context.Background(), "media_token", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ordinaryAuth := ordinary.StructuredContent["authorization"].(map[string]any)
	if ordinaryAuth["token"] != "[REDACTED]" {
		t.Fatalf("ordinary result leaked token: %v", ordinaryAuth["token"])
	}
	internal, err := client.CallToolWithAuth(WithSensitiveCall(context.Background()), "media_token", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	internalAuth := internal.StructuredContent["authorization"].(map[string]any)
	if internalAuth["token"] != "private-media-capability" {
		t.Fatal("internal media capability was redacted")
	}
}

func TestManagerSensitiveMediaCapabilityRequiresInternalTool(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := syncTestServer(exe, "media-token-manager")
	cfg.DeclaredTools = []DeclaredTool{{Name: "media_token", InternalOnly: true, ReadOnlyHint: true}}
	mgr, err := NewManager(Config{Servers: []ServerConfig{cfg}}, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := mgr.Call(context.Background(), CallRequest{ServerID: cfg.ID, ToolName: "media_token"}); !tunnel.IsCode(err, tunnel.ErrCodeForbidden) {
		t.Fatalf("ordinary caller reached internal media tool: %v", err)
	}
	response, err := mgr.Call(context.Background(), CallRequest{ServerID: cfg.ID, ToolName: "media_token", Sensitive: true})
	if err != nil {
		t.Fatal(err)
	}
	auth := response.Result.StructuredContent["authorization"].(map[string]any)
	if auth["token"] != "private-media-capability" {
		t.Fatal("internal media capability was redacted")
	}
}

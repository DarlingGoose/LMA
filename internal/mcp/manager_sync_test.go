package mcp

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func syncTestServer(exe, id string) ServerConfig {
	return ServerConfig{
		ID:        id,
		Name:      id,
		Transport: TransportStdio,
		Command:   exe,
		Args:      []string{"-test.run=TestHelperMCPStdioServer"},
		Env:       map[string]string{"LMA_TEST_MCP_STDIO": "1"},
	}
}

func TestSyncDynamicServersAddKeepReplaceRemove(t *testing.T) {
	t.Setenv("LMA_TEST_MCP_STDIO", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	static := syncTestServer(exe, "static-math")
	cfg := Config{Servers: []ServerConfig{static}}
	mgr, err := NewManager(cfg, "test-1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	updates := 0
	mgr.SetOnCatalogUpdated(func(*tunnel.MCPCapability) { updates++ })

	// 1. A plugin-declared server is added alongside the static one.
	if err := mgr.SyncDynamicServers(context.Background(), []ServerConfig{syncTestServer(exe, "plugin-echo")}); err != nil {
		t.Fatal(err)
	}
	if got := snapshotIDs(mgr); len(got) != 2 {
		t.Fatalf("servers after add = %v, want static + plugin server", got)
	}
	if updates != 1 {
		t.Fatalf("catalog updates after add = %d, want 1", updates)
	}

	// 2. An unchanged config keeps the running instance (revision preserved).
	if err := mgr.RefreshServer(context.Background(), "plugin-echo"); err != nil {
		t.Fatal(err)
	}
	before := revisionOf(mgr, "plugin-echo")
	updatesAfterRefresh := updates
	if err := mgr.SyncDynamicServers(context.Background(), []ServerConfig{syncTestServer(exe, "plugin-echo")}); err != nil {
		t.Fatal(err)
	}
	if after := revisionOf(mgr, "plugin-echo"); after != before {
		t.Fatalf("idempotent sync restarted the server: revision %d -> %d", before, after)
	}
	if updates != updatesAfterRefresh {
		t.Fatalf("idempotent sync should not emit a catalog update, got %d", updates)
	}

	// 3. A changed config replaces the instance (fresh revision).
	changed := syncTestServer(exe, "plugin-echo")
	changed.DenyTools = []string{"forbidden_tool"}
	if err := mgr.SyncDynamicServers(context.Background(), []ServerConfig{changed}); err != nil {
		t.Fatal(err)
	}
	if after := revisionOf(mgr, "plugin-echo"); after != 1 {
		t.Fatalf("changed config should restart the server, revision = %d", after)
	}

	// 4. Static servers are never removed, even when they are absent from the
	// runtime set, and plugin servers cannot shadow them.
	if err := mgr.SyncDynamicServers(context.Background(), []ServerConfig{syncTestServer(exe, "STATIC-MATH")}); err != nil {
		t.Fatal(err)
	}
	ids := snapshotIDs(mgr)
	if len(ids) != 1 || ids[0] != "static-math" {
		t.Fatalf("servers after removal = %v, want only static-math", ids)
	}

	// 5. Invalid runtime configs are skipped without failing the catalog.
	if err := mgr.SyncDynamicServers(context.Background(), []ServerConfig{{
		ID:        "remote-bad",
		Transport: TransportStreamableHTTP,
		URL:       "https://example.com/mcp",
	}}); err != nil {
		t.Fatal(err)
	}
	if ids := snapshotIDs(mgr); len(ids) != 1 || ids[0] != "static-math" {
		t.Fatalf("invalid remote server should be skipped, got %v", ids)
	}
}

func snapshotIDs(mgr *Manager) []string {
	snap, _ := mgr.Snapshot()
	ids := make([]string, 0, len(snap.Servers))
	for _, srv := range snap.Servers {
		ids = append(ids, srv.ID)
	}
	return ids
}

func revisionOf(mgr *Manager, id string) int64 {
	snap, _ := mgr.Snapshot()
	for _, srv := range snap.Servers {
		if srv.ID == id {
			return srv.CatalogRevision
		}
	}
	return -1
}

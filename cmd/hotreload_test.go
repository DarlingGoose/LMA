package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestConfigHotReloaderFilesAndPlugins(t *testing.T) {
	tmp := t.TempDir()
	dirA := filepath.Join(tmp, "docs")
	dirB := filepath.Join(tmp, "code")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	filesCfgPath := filepath.Join(tmp, "files.yaml")
	initialCfg := files.DefaultConfig()
	initialCfg.AuditLogPath = filepath.Join(tmp, "files-audit.jsonl")
	initialCfg.Dirs = []files.DirMount{{Label: "docs", Path: dirA}}
	if err := files.SaveConfig(filesCfgPath, initialCfg); err != nil {
		t.Fatal(err)
	}
	sb, err := files.NewSandbox(initialCfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()

	pluginsDir := filepath.Join(tmp, "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := plugins.NewCommandRunner(nil, nil)

	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:    "https://example.test",
		Token:        "test-token",
		FileSandbox:  sb,
		PluginRunner: runner,
		PluginsDir:   pluginsDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	reloader := newConfigHotReloader(agent, hotReloadOpts{
		FilesPath:    filesCfgPath,
		PluginsDir:   pluginsDir,
		PluginRunner: runner,
		GraceClose:   10 * time.Millisecond,
	})

	// Update files.yaml with a second mount (simulating `lma files add code=...`)
	updatedCfg := initialCfg
	updatedCfg.Dirs = append(updatedCfg.Dirs, files.DirMount{Label: "code", Path: dirB})
	time.Sleep(15 * time.Millisecond)
	if err := files.SaveConfig(filesCfgPath, updatedCfg); err != nil {
		t.Fatal(err)
	}

	// Drop a new command plugin YAML into pluginsDir (simulating `lma plugin install ...`)
	plugYAML := `version: 1
id: hello-hot
name: Hello Hot
description: Hot-reloaded test plugin
kind: command
enabled: true
tools:
  - name: hi
    description: Say hi
    command: echo
    args: ["hi"]
    timeout_seconds: 5
`
	if err := os.WriteFile(filepath.Join(pluginsDir, "hello-hot.yaml"), []byte(plugYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	reloader.checkOnce(false)

	if runner.Count() != 1 {
		t.Fatalf("expected 1 hot-reloaded command plugin, got %d", runner.Count())
	}
	prev := agent.SetFileSandbox(nil)
	if prev == nil {
		t.Fatalf("expected active FileSandbox after hot reload")
	}
	defer prev.Close()
	if prev == sb {
		t.Fatalf("expected FileSandbox to be hot-swapped to a new instance")
	}
	if name := prev.FriendlyName(); name == "" || name == "docs" {
		t.Fatalf("expected updated multi-mount FriendlyName, got %q", name)
	}
}

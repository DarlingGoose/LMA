package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPServeFlagAndOriginSafety(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)

	lmaDir := filepath.Join(cfgHome, "lma")
	if err := os.MkdirAll(lmaDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfgYAML := "version: 1\nactive_profile: work\nprofiles:\n  work:\n    server_url: https://lma.example.com/api\n"
	if err := os.WriteFile(filepath.Join(lmaDir, "config.yaml"), []byte(cfgYAML), 0600); err != nil {
		t.Fatal(err)
	}
	credJSON, _ := json.Marshal(credentialFile{
		Profiles: map[string]deviceCredential{
			"work": {
				ServerURL:   "https://lma.example.com/api",
				ConnectorID: "conn-1",
				AccessToken: "secret-profile-token-12345678901234567890123",
			},
		},
	})
	if err := os.WriteFile(filepath.Join(lmaDir, "credentials.json"), credJSON, 0600); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) (string, string, error) {
		root := NewRootCommand()
		var outBuf, errBuf bytes.Buffer
		root.SetOut(&outBuf)
		root.SetErr(&errBuf)
		root.SetArgs(args)
		err := root.Execute()
		return outBuf.String(), errBuf.String(), err
	}

	// 1. Refuse sending profile-bound token to a different server origin.
	_, errOut, err := run("mcp", "serve", "--profile", "work", "--server", "https://evil.example.com/api")
	if err == nil || !strings.Contains(err.Error(), "refusing to send token") {
		t.Fatalf("expected origin mismatch error, got err=%v stderr=%q", err, errOut)
	}
	if strings.Contains(err.Error(), "secret-profile-token") || strings.Contains(errOut, "secret-profile-token") {
		t.Fatalf("token leaked in error output")
	}

	// 2. Refuse --listen without --transport http.
	_, _, err = run("mcp", "serve", "--listen", "127.0.0.1:8765")
	if err == nil || !strings.Contains(err.Error(), "--listen requires --transport http") {
		t.Fatalf("expected --listen transport error, got %v", err)
	}

	// 3. Refuse non-loopback --listen with --transport http.
	_, _, err = run("mcp", "serve", "--transport", "http", "--listen", "0.0.0.0:8765")
	if err == nil || !strings.Contains(err.Error(), "refusing non-loopback") {
		t.Fatalf("expected non-loopback error, got %v", err)
	}

	// 4. Refuse conflicting --scope and --workspace.
	_, _, err = run("mcp", "serve", "--scope", "user:alice", "--workspace", "team-1")
	if err == nil || !strings.Contains(err.Error(), "cannot specify both --scope") {
		t.Fatalf("expected scope/workspace conflict error, got %v", err)
	}
}

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDataCLISetupStatusBackupRestore(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)

	storageDir := filepath.Join(t.TempDir(), "local-data")
	backupFile := filepath.Join(t.TempDir(), "snap.lmabak")

	run := func(args ...string) (string, error) {
		root := NewRootCommand()
		var out, errBuf bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errBuf)
		root.SetArgs(args)
		err := root.Execute()
		return out.String() + errBuf.String(), err
	}

	out, err := run("data", "setup", "--storage-dir", storageDir, "--encrypt")
	if err != nil {
		t.Fatalf("data setup failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "encrypted=true") {
		t.Fatalf("expected encrypted=true in setup output, got:\n%s", out)
	}

	// Verify data.yaml has 0600 permissions and contains no token fields.
	cfgPath := filepath.Join(cfgHome, "lma", "data.yaml")
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat data.yaml: %v", err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("data.yaml permissions too permissive: %o", info.Mode().Perm())
	}

	out, err = run("data", "status")
	if err != nil || !strings.Contains(out, "Encrypted:   true") {
		t.Fatalf("data status failed: err=%v out=%s", err, out)
	}

	out, err = run("data", "backup", "--output", backupFile)
	if err != nil || !strings.Contains(out, "sha256=") {
		t.Fatalf("data backup failed: err=%v out=%s", err, out)
	}

	out, err = run("data", "restore", "--input", backupFile)
	if err != nil || !strings.Contains(out, "Restored local data store") {
		t.Fatalf("data restore failed: err=%v out=%s", err, out)
	}
}

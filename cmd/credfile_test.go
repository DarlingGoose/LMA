package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadCredentialFileSecurityAndProjectedSecretReload(t *testing.T) {
	dir := t.TempDir()
	goodPath := filepath.Join(dir, "cred.json")
	writeCred := func(p string, mode os.FileMode, c ProjectedCredential) {
		_ = os.Remove(p)
		b, _ := json.Marshal(c)
		if err := os.WriteFile(p, b, mode); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(p, mode)
	}

	valid := ProjectedCredential{
		ConnectorID:  "conn-1",
		ServerOrigin: "https://lma.darlinggoose.com",
		AccessToken:  "lma_dev_secret1",
		ExpiresAt:    time.Now().UTC().Add(24 * time.Hour),
	}

	// 1. Overly permissive (0644) must be rejected.
	writeCred(goodPath, 0o644, valid)
	if _, err := LoadCredentialFile(goodPath, "https://lma.darlinggoose.com"); err == nil {
		t.Fatal("expected 0644 credential file to be rejected")
	}

	// 2. Valid 0440 (projected K8s Secret with fsGroup) succeeds.
	writeCred(goodPath, 0o440, valid)
	got, err := LoadCredentialFile(goodPath, "https://lma.darlinggoose.com")
	if err != nil || got.AccessToken != "lma_dev_secret1" {
		t.Fatalf("expected valid 0440 credential file to load, got %+v err=%v", got, err)
	}

	// 3. Wrong origin must be rejected.
	if _, err := LoadCredentialFile(goodPath, "https://evil.example.com"); err == nil {
		t.Fatal("expected wrong origin to be rejected")
	}

	// 4. Expired credential must be rejected.
	expired := valid
	expired.ExpiresAt = time.Now().UTC().Add(-1 * time.Minute)
	writeCred(goodPath, 0o600, expired)
	if _, err := LoadCredentialFile(goodPath, "https://lma.darlinggoose.com"); err == nil {
		t.Fatal("expected expired credential to be rejected")
	}

	// 5. Simulate Kubernetes projected Secret atomic symlink rotation (no subPath mount).
	v1Dir := filepath.Join(dir, "..data_v1")
	v2Dir := filepath.Join(dir, "..data_v2")
	_ = os.MkdirAll(v1Dir, 0o700)
	_ = os.MkdirAll(v2Dir, 0o700)
	writeCred(filepath.Join(v1Dir, "credential.json"), 0o440, valid)
	rotated := valid
	rotated.AccessToken = "lma_dev_secret2_rotated"
	writeCred(filepath.Join(v2Dir, "credential.json"), 0o440, rotated)

	dataLink := filepath.Join(dir, "..data")
	_ = os.Symlink(v1Dir, dataLink)
	mountedFile := filepath.Join(dir, "credential.json")
	_ = os.Symlink(filepath.Join(dataLink, "credential.json"), mountedFile)

	got1, err := LoadCredentialFile(mountedFile, "https://lma.darlinggoose.com")
	if err != nil || got1.AccessToken != "lma_dev_secret1" {
		t.Fatalf("v1 projected secret load failed: %+v err=%v", got1, err)
	}
	// Atomic symlink swap like kubelet Secret update.
	tmpLink := filepath.Join(dir, "..data_tmp")
	_ = os.Symlink(v2Dir, tmpLink)
	_ = os.Rename(tmpLink, dataLink)

	got2, err := LoadCredentialFile(mountedFile, "https://lma.darlinggoose.com")
	if err != nil || got2.AccessToken != "lma_dev_secret2_rotated" {
		t.Fatalf("v2 rotated projected secret reload failed: %+v err=%v", got2, err)
	}
}

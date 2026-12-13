package plugins

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWidgetPackageInstallAndTamperRejection(t *testing.T) {
	data := []byte(`<button type="button">Play</button>`)
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	manifest := `version: 1
id: player
name: Player
kind: command
enabled: true
tools:
  - name: status
    description: Read status
    command: /bin/echo
    args: ['ok']
    read_only: true
widgets:
  - id: player
    name: Player
    revision: 1
    root:
      type: text
      text: Fallback
    view:
      package_id: player
      entry: index.html
      version: 1.0.0
      digest: ` + digest + `
      capabilities: [snapshot]
`
	p, err := ParseYAML(manifest)
	if err != nil {
		t.Fatal(err)
	}
	key := "player/1.0.0/index.html"
	assets := map[string]string{key: base64.StdEncoding.EncodeToString(data)}
	if _, err := ValidateWidgetPackageAssets(p, nil); err == nil {
		t.Fatal("missing package accepted")
	}
	if _, err := ValidateWidgetPackageAssets(p, map[string]string{key: base64.StdEncoding.EncodeToString([]byte("changed"))}); err == nil {
		t.Fatal("changed package accepted")
	}
	if _, err := ValidateWidgetPackageAssets(p, map[string]string{key: assets[key], "extra/1/a.html": assets[key]}); err == nil {
		t.Fatal("extra package accepted")
	}
	dir := t.TempDir()
	if err := InstallWidgetPackageAssets(dir, p, assets); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "player.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadWidgetAsset(dir, "player", "player", 1, digest)
	if err != nil || string(got) != string(data) {
		t.Fatalf("installed package unavailable: %q %v", got, err)
	}
	if err := InstallWidgetPackageAssets(dir, p, assets); err != nil {
		t.Fatalf("idempotent install: %v", err)
	}
	path := filepath.Join(dir, "packages", filepath.FromSlash(key))
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := InstallWidgetPackageAssets(dir, p, assets); err == nil {
		t.Fatal("overwrote changed package")
	}
	outside := t.TempDir()
	dir2 := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir2, "packages")); err != nil {
		t.Fatal(err)
	}
	if err := InstallWidgetPackageAssets(dir2, p, assets); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("symlink escape allowed: %v", err)
	}
}

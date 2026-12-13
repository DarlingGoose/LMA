package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadWidgetAssetPinsManifestAndContent(t *testing.T) {
	dir := t.TempDir()
	asset := []byte(`<div id="player">Player</div><script>window.LMAWidget.getParameters()</script>`)
	hash := sha256.Sum256(asset)
	digest := hex.EncodeToString(hash[:])
	packageDir := filepath.Join(dir, "packages", "player", "1.0.0")
	if err := os.MkdirAll(packageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(packageDir, "index.html")
	if err := os.WriteFile(entry, asset, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf("version: 1\nid: player\nname: Player\nkind: command\nenabled: true\ntools:\n  - name: status\n    description: Read status\n    command: /bin/echo\n    args: ['ok']\n    read_only: true\nwidgets:\n  - id: player\n    name: Player\n    revision: 1\n    root:\n      type: text\n      text: Fallback\n    view:\n      package_id: player\n      entry: index.html\n      version: 1.0.0\n      digest: %s\n      capabilities: [snapshot, subscribe, invoke, resize]\n", digest)
	if err := os.WriteFile(filepath.Join(dir, "player.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseYAML(manifest); err != nil {
		t.Fatalf("fixture manifest: %v", err)
	}
	got, err := ReadWidgetAsset(dir, "player", "player", 1, digest)
	if err != nil || string(got) != string(asset) {
		t.Fatalf("read pinned asset: %q, %v", got, err)
	}
	if _, err := ReadWidgetAsset(dir, "player", "player", 2, digest); err == nil {
		t.Fatal("stale revision accepted")
	}
	if _, err := ReadWidgetAsset(dir, "player", "player", 1, strings.Repeat("a", 64)); err == nil {
		t.Fatal("wrong digest accepted")
	}
	if err := os.WriteFile(entry, []byte("mutated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadWidgetAsset(dir, "player", "player", 1, digest); err == nil {
		t.Fatal("mutated asset accepted")
	}
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.html")
	if err := os.WriteFile(outside, asset, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, entry); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadWidgetAsset(dir, "player", "player", 1, digest); err == nil {
		t.Fatal("symlink escape accepted")
	}
}

func TestWidgetViewRejectsMutableAndRemoteEntries(t *testing.T) {
	base := WidgetView{PackageID: "player", Entry: "index.html", Version: "1.0.0", Digest: strings.Repeat("a", 64), Capabilities: []string{"snapshot"}}
	if err := validateWidgetView(&base); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"../index.html", "https://example.com/view.html", "/tmp/view.html", "app.js"} {
		view := base
		view.Entry = entry
		if err := validateWidgetView(&view); err == nil {
			t.Fatalf("accepted %q", entry)
		}
	}
	view := base
	view.Capabilities = []string{"snapshot", "network"}
	if err := validateWidgetView(&view); err == nil {
		t.Fatal("unknown capability accepted")
	}
}

func TestCiderPackagedExampleDigest(t *testing.T) {
	manifest, err := os.ReadFile("../../configs/plugins/cider-v1-widget.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	plugin, err := ParseYAML(string(manifest))
	if err != nil {
		t.Fatal(err)
	}
	if len(plugin.Widgets) != 1 || plugin.Widgets[0].View == nil {
		t.Fatal("example has no packaged widget")
	}
	view := plugin.Widgets[0].View
	entry, err := os.ReadFile(filepath.Join("../../configs/plugins/packages", view.PackageID, view.Version, view.Entry))
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(entry)
	if hex.EncodeToString(hash[:]) != view.Digest {
		t.Fatal("example asset digest is stale")
	}
}

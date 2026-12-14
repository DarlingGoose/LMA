package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComponentInstallOfflineCacheAndDependents(t *testing.T) {
	dir := t.TempDir()
	lib := registryPlugin("library", "1.0.0")
	lib.Components = []ComponentDefinition{registryComponent("library/card", "1.0.0")}
	app := registryPlugin("app", "1.0.0")
	app.PluginDependencies = []PackageDependency{{ID: "library", Version: "^1.0.0"}}
	app.Widgets = []WidgetDefinition{{ID: "main", Name: "Main", Revision: 1, Root: WidgetNode{Type: "text", Text: "Fallback"}, ComponentDependencies: []PackageDependency{{ID: "library/card", Version: "^1.0.0"}}}}
	libBundle := ComponentBundle{Candidate: PackageCandidate{Plugin: lib, Origin: "offline-cache", Trust: "community"}}
	appBundle := ComponentBundle{Candidate: PackageCandidate{Plugin: app, Origin: "local", Trust: "local"}}
	preview, err := PreviewComponentInstall(dir, appBundle, []ComponentBundle{libBundle})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Changed) != 3 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if _, err = InstallComponentBundle(dir, appBundle, []ComponentBundle{libBundle}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, "library.yaml")); err != nil {
		t.Fatal(err)
	}
	lock, err := ReadComponentLock(dir, "app")
	if err != nil || len(lock.Entries) != 3 {
		t.Fatalf("bad lock: %+v %v", lock, err)
	}
	if _, err = InstallComponentBundle(dir, libBundle, nil); err != nil {
		t.Fatal(err)
	}
	if err = UninstallComponentBundle(dir, "library"); err == nil || !strings.Contains(err.Error(), "required by app") {
		t.Fatalf("removed dependency: %v", err)
	}
	changedLib := lib
	changedLib.Name = "Changed library"
	if _, err = InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: changedLib}}, nil); err == nil || !strings.Contains(err.Error(), "required by app") {
		t.Fatalf("replaced pinned dependency bytes: %v", err)
	}
	lib2 := registryPlugin("library", "2.0.0")
	lib2.Components = []ComponentDefinition{registryComponent("library/card", "2.0.0")}
	if _, err = InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: lib2}}, nil); err == nil || !strings.Contains(err.Error(), "required by app") {
		t.Fatalf("upgraded pinned dependency: %v", err)
	}
	if err = UninstallComponentBundle(dir, "app"); err != nil {
		t.Fatal(err)
	}
	if err = UninstallComponentBundle(dir, "library"); err != nil {
		t.Fatal(err)
	}
}

func TestComponentInstallRollsBackBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	root := registryPlugin("app", "1.0.0")
	root.PluginDependencies = []PackageDependency{{ID: "library", Version: "1.0.0"}}
	lib := registryPlugin("library", "1.0.0")
	lib.Widgets = []WidgetDefinition{{ID: "main", Name: "Main", Revision: 1, Root: WidgetNode{Type: "text", Text: "Fallback"}, View: &WidgetView{PackageID: "library", Entry: "index.html", Version: "1.0.0", Digest: strings.Repeat("a", 64)}}}
	_, err := InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: root}}, []ComponentBundle{{Candidate: PackageCandidate{Plugin: lib}}})
	if err == nil || !strings.Contains(err.Error(), "widget package assets must exactly match") {
		t.Fatalf("expected missing asset: %v", err)
	}
	for _, name := range []string{"app.yaml", "library.yaml", "component-locks/app.json"} {
		if _, err = os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("partial install left %s: %v", name, err)
		}
	}
}

func TestComponentInstallRollsBackAfterCommitFailure(t *testing.T) {
	dir := t.TempDir()
	root := registryPlugin("app", "1.0.0")
	root.PluginDependencies = []PackageDependency{{ID: "library", Version: "1.0.0"}}
	lib := registryPlugin("library", "1.0.0")
	calls := 0
	_, err := installComponentBundleWithCommit(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: root}}, []ComponentBundle{{Candidate: PackageCandidate{Plugin: lib}}}, func(write componentWrite) error {
		calls++
		if calls == 2 {
			return errors.New("simulated disk failure")
		}
		return write.commit()
	})
	if err == nil || !strings.Contains(err.Error(), "simulated disk failure") {
		t.Fatalf("expected commit failure: %v", err)
	}
	for _, name := range []string{"app.yaml", "library.yaml", "component-locks/app.json"} {
		if _, err = os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("partial install left %s: %v", name, err)
		}
	}
}

func TestComponentLockTracksInstalledManifestChanges(t *testing.T) {
	dir := t.TempDir()
	p := registryPlugin("app", "1.0.0")
	if _, err := InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: p}}, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "app.yaml")
	if err := os.WriteFile(path, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadComponentLock(dir, "app"); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("tamper not detected: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(componentLockPath(dir, "app")); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: p}}, nil); err != nil {
		t.Fatal(err)
	}
	catalog, err := LoadComponentBundles(dir)
	if err != nil {
		t.Fatal(err)
	}
	p.Enabled = false
	root := catalog[0]
	root.Candidate.Plugin = p
	root.Candidate.Manifest = nil
	root.Candidate.ManifestSHA256 = ""
	if _, err = InstallComponentBundle(dir, root, catalog); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadComponentLock(dir, "app"); err != nil {
		t.Fatalf("toggle left stale lock: %v", err)
	}
}

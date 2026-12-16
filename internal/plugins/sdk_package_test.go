package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func writeSDKFixture(t *testing.T, dir string, library, app Plugin) {
	t.Helper()
	for name, p := range map[string]Plugin{"library.yaml": library, "app.yaml": app} {
		raw, err := yaml.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "package.yaml"), []byte("version: 1\nplugin: app.yaml\ndependencies:\n  - library.yaml\nfixtures:\n  - main.json\nrequires:\n  - widgets.v1\n  - components.v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.json"), []byte(`{"name":"empty","widget_id":"main","sources":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSDKPackageInstallUpgradeRollback(t *testing.T) {
	packageDir, installedDir := t.TempDir(), t.TempDir()
	library, app := compositeFixture()
	writeSDKFixture(t, packageDir, library, app)
	pkg, err := LoadSDKPackage(packageDir)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := PreviewSDKInstall(installedDir, pkg)
	if err != nil || len(preview.Lock.Entries) < 3 || len(preview.NewPermissions) == 0 {
		t.Fatalf("transitive preview: %+v %v", preview, err)
	}
	if _, err := InstallSDKPackage(installedDir, pkg); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadComponentLock(installedDir, "app"); err != nil {
		t.Fatal(err)
	}
	app.PackageVersion = "1.1.0"
	writeSDKFixture(t, packageDir, library, app)
	newPkg, err := LoadSDKPackage(packageDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SnapshotPluginInstall(installedDir, "app"); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallSDKPackage(installedDir, newPkg); err != nil {
		t.Fatal(err)
	}
	if err := RollbackPluginInstall(installedDir, "app"); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadFile(filepath.Join(installedDir, "app.yaml"))
	if err != nil || loaded.PackageVersion != "1.0.0" {
		t.Fatalf("rollback version %s: %v", loaded.PackageVersion, err)
	}
	if _, err := ReadComponentLock(installedDir, "app"); err != nil {
		t.Fatal(err)
	}
}

func TestSDKPackageRejectsInvalidInputs(t *testing.T) {
	packageDir := t.TempDir()
	library, app := compositeFixture()
	writeSDKFixture(t, packageDir, library, app)
	if err := os.WriteFile(filepath.Join(packageDir, "package.yaml"), []byte("version: 1\nplugin: app.yaml\ndependencies:\n  - ../escape.yaml\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSDKPackage(packageDir); err == nil {
		t.Fatal("path traversal accepted")
	}
	writeSDKFixture(t, packageDir, library, app)
	if err := os.WriteFile(filepath.Join(packageDir, "main.json"), []byte(`{"name":"bad","widget_id":"missing","sources":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSDKPackage(packageDir); err == nil || !strings.Contains(err.Error(), "unknown widget") {
		t.Fatalf("invalid fixture: %v", err)
	}
	writeSDKFixture(t, packageDir, library, app)
	app.PluginDependencies[0].Version = "2.0.0"
	writeSDKFixture(t, packageDir, library, app)
	pkg, err := LoadSDKPackage(packageDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewSDKInstall(t.TempDir(), pkg); err == nil {
		t.Fatal("version mismatch accepted")
	}
}

func TestStoreDependencyBundleCleanInstall(t *testing.T) {
	packageDir := t.TempDir()
	library, app := compositeFixture()
	writeSDKFixture(t, packageDir, library, app)
	pkg, err := LoadSDKPackage(packageDir)
	if err != nil {
		t.Fatal(err)
	}
	dependency := pkg.Dependencies[0]
	storeBundles := []StoreDependencyBundle{{YAMLManifest: string(dependency.Candidate.Manifest), ManifestSHA256: dependency.Candidate.ManifestSHA256, WidgetPackages: dependency.WidgetPackages}}
	if err := ValidateStoreDependencyBundles(app, string(pkg.Root.Candidate.Manifest), storeBundles); err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseYAML(storeBundles[0].YAMLManifest)
	if err != nil {
		t.Fatal(err)
	}
	catalog := []ComponentBundle{{Candidate: PackageCandidate{Plugin: parsed, Manifest: []byte(storeBundles[0].YAMLManifest), ManifestSHA256: storeBundles[0].ManifestSHA256}, WidgetPackages: storeBundles[0].WidgetPackages}}
	dir := t.TempDir()
	if _, err := InstallComponentBundle(dir, pkg.Root, catalog); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadComponentLock(dir, app.ID); err != nil {
		t.Fatal(err)
	}
	storeBundles[0].ManifestSHA256 = strings.Repeat("0", 64)
	if err := ValidateStoreDependencyBundles(app, string(pkg.Root.Candidate.Manifest), storeBundles); err == nil {
		t.Fatal("tampered store dependency accepted")
	}
}

func TestSDKRollbackToLegacyRemovesLock(t *testing.T) {
	dir := t.TempDir()
	legacy := registryPlugin("legacy", "1.0.0")
	legacy.ComponentContractVersion = 0
	legacy.PackageVersion = ""
	if err := SaveFile(filepath.Join(dir, "legacy.yaml"), legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := SnapshotPluginInstall(dir, "legacy"); err != nil {
		t.Fatal(err)
	}
	versioned := registryPlugin("legacy", "2.0.0")
	if _, err := InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: versioned}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := RollbackPluginInstall(dir, "legacy"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "component-locks", "legacy.json")); !os.IsNotExist(err) {
		t.Fatalf("obsolete lock remains: %v", err)
	}
	loaded, err := LoadFile(filepath.Join(dir, "legacy.yaml"))
	if err != nil || loaded.ComponentContractVersion != 0 {
		t.Fatalf("legacy rollback failed: %+v %v", loaded, err)
	}
}

func TestSDKRollbackRejectsTamperedSnapshot(t *testing.T) {
	dir := t.TempDir()
	plugin := registryPlugin("root", "1.0.0")
	if _, err := InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: plugin}}, nil); err != nil {
		t.Fatal(err)
	}
	path, err := SnapshotPluginInstall(dir, "root")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, 'x'), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RollbackPluginInstall(dir, "root"); err == nil {
		t.Fatal("tampered snapshot accepted")
	}
}

func TestPluginCapabilitiesDerived(t *testing.T) {
	_, app := compositeFixture()
	got := strings.Join(PluginCapabilities(app), ",")
	for _, capability := range []string{"tools", "widgets", "actions", "versioned-package"} {
		if !strings.Contains(got, capability) {
			t.Fatalf("missing capability %s in %s", capability, got)
		}
	}
}

func TestSDKExamplesRemainValid(t *testing.T) {
	for _, name := range []string{"catalog", "telemetry", "tasks"} {
		t.Run(name, func(t *testing.T) {
			pkg, err := LoadSDKPackage(filepath.Join("..", "..", "examples", "plugin-sdk", name))
			if err != nil {
				t.Fatal(err)
			}
			if len(pkg.Fixtures) == 0 {
				t.Fatal("example has no fixture")
			}
			if _, err := PreviewSDKInstall(t.TempDir(), pkg); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSDKLegacyYAMLCompatibility(t *testing.T) {
	original, err := LoadFile(filepath.Join("..", "..", "configs", "plugins", "reactive-search-widget.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if original.ComponentContractVersion != 0 || len(original.Widgets) != 1 {
		t.Fatalf("legacy manifest contract changed: %+v", original)
	}
	path := filepath.Join(t.TempDir(), original.ID+".yaml")
	if err := SaveFile(path, original); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadFile(path)
	if err != nil || reloaded.ID != original.ID || reloaded.Widgets[0].ID != original.Widgets[0].ID {
		t.Fatalf("legacy reload: %+v %v", reloaded, err)
	}
}

func TestSDKPackageWidgetFixtures(t *testing.T) {
	pkg := SDKPackage{Fixtures: []SDKFixture{
		{Name: "book-details", WidgetID: "book", Sources: map[string]any{
			"details": map[string]any{"book": map[string]any{"book_name": "Sample Book"}},
		}},
		{Name: "empty", WidgetID: "empty", Sources: map[string]any{}},
	}}
	got := pkg.WidgetFixtures()
	if len(got) != 1 {
		t.Fatalf("widget fixtures = %+v, want only non-empty widget samples", got)
	}
	details, ok := got["book"]["details"].(map[string]any)
	if !ok || details["book"] == nil {
		t.Fatalf("book fixture sources = %+v", got["book"])
	}
	if pkg := (SDKPackage{}); pkg.WidgetFixtures() != nil {
		t.Fatal("packages without fixtures should not publish preview samples")
	}
}

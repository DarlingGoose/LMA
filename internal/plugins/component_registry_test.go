package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

func registryPlugin(id, version string) Plugin {
	return Plugin{Version: 1, ID: id, Name: id, Kind: "command", Enabled: true, ComponentContractVersion: 1, PackageVersion: version, Tools: []CommandToolSpec{{Name: "read", Description: "Read", Command: "echo", ReadOnly: true}}}
}

func registryComponent(id, version string, deps ...PackageDependency) ComponentDefinition {
	return ComponentDefinition{ID: id, Version: version, Accessibility: ComponentAccessibility{Role: "group", Keyboard: true}, Runtime: ComponentRuntime{Kind: "sandbox", Permissions: []string{"snapshot"}}, Dependencies: deps}
}

func TestComponentLockSharedAndSideBySide(t *testing.T) {
	lib := registryPlugin("library", "1.0.0")
	lib.Components = []ComponentDefinition{registryComponent("library/card", "1.0.0"), registryComponent("library/card", "2.0.0")}
	root := registryPlugin("dashboard", "1.0.0")
	root.Widgets = []WidgetDefinition{
		{ID: "one", Name: "One", Revision: 1, Root: WidgetNode{Type: "text", Text: "One"}, ComponentDependencies: []PackageDependency{{ID: "library/card", Version: "1.0.0"}}},
		{ID: "two", Name: "Two", Revision: 1, Root: WidgetNode{Type: "text", Text: "Two"}, ComponentDependencies: []PackageDependency{{ID: "library/card", Version: "2.0.0"}, {ID: "builtin/text", Version: "^1.0.0"}}},
	}
	first, err := ResolveComponentLock(PackageCandidate{Plugin: root, Origin: "local", Trust: "local"}, []PackageCandidate{{Plugin: lib, Origin: "cache", Trust: "community"}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := ResolveComponentLock(PackageCandidate{Plugin: root, Origin: "local", Trust: "local"}, []PackageCandidate{{Plugin: lib, Origin: "cache", Trust: "community"}})
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("non-reproducible lock: %v", err)
	}
	if len(first.Entries) != 5 {
		t.Fatalf("expected 2 plugins and 3 components, got %+v", first.Entries)
	}
	for _, version := range []string{"1.0.0", "2.0.0"} {
		found := false
		for _, entry := range first.Entries {
			if entry.ID == "library/card" && entry.Version == version {
				found = true
				if entry.Trust != "community" || len(entry.RequiredBy) == 0 {
					t.Fatalf("missing provenance or reverse dependency: %+v", entry)
				}
			}
		}
		if !found {
			t.Fatalf("missing %s", version)
		}
	}
}

func TestComponentLockRejectsConflictsCyclesAndMissing(t *testing.T) {
	root := registryPlugin("root", "1.0.0")
	root.PluginDependencies = []PackageDependency{{ID: "left", Version: "1.0.0"}, {ID: "right", Version: "1.0.0"}}
	left := registryPlugin("left", "1.0.0")
	left.PluginDependencies = []PackageDependency{{ID: "shared", Version: "^1.0.0"}}
	right := registryPlugin("right", "1.0.0")
	right.PluginDependencies = []PackageDependency{{ID: "shared", Version: "^2.0.0"}}
	shared1 := registryPlugin("shared", "1.0.0")
	shared2 := registryPlugin("shared", "2.0.0")
	_, err := ResolveComponentLock(PackageCandidate{Plugin: root}, []PackageCandidate{{Plugin: left}, {Plugin: right}, {Plugin: shared1}, {Plugin: shared2}})
	if err == nil || !strings.Contains(err.Error(), "incompatible") {
		t.Fatalf("expected conflict: %v", err)
	}
	root.PluginDependencies = []PackageDependency{{ID: "missing", Version: "*"}}
	_, err = ResolveComponentLock(PackageCandidate{Plugin: root}, nil)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected missing package: %v", err)
	}
	root.PluginDependencies = []PackageDependency{{ID: "left", Version: "1.0.0"}}
	left.PluginDependencies = []PackageDependency{{ID: "root", Version: "1.0.0"}}
	_, err = ResolveComponentLock(PackageCandidate{Plugin: root}, []PackageCandidate{{Plugin: left}})
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected plugin cycle: %v", err)
	}
	root.PluginDependencies = nil
	root.Components = []ComponentDefinition{registryComponent("root/a", "1.0.0", PackageDependency{ID: "root/b", Version: "1.0.0"}), registryComponent("root/b", "1.0.0", PackageDependency{ID: "root/a", Version: "1.0.0"})}
	root.Widgets = []WidgetDefinition{{ID: "main", Name: "Main", Revision: 1, Root: WidgetNode{Type: "text", Text: "Main"}, ComponentDependencies: []PackageDependency{{ID: "root/a", Version: "1.0.0"}}}}
	_, err = ResolveComponentLock(PackageCandidate{Plugin: root}, nil)
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected component cycle: %v", err)
	}
}

func TestComponentLockRejectsTamperedManifest(t *testing.T) {
	root := registryPlugin("root", "1.0.0")
	manifest := []byte("original bytes")
	sum := sha256.Sum256(manifest)
	_, err := ResolveComponentLock(PackageCandidate{Plugin: root, Manifest: []byte("tampered"), ManifestSHA256: hex.EncodeToString(sum[:])}, nil)
	if err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("expected hash mismatch: %v", err)
	}
}

func TestMetadataOnlyComponentPlugin(t *testing.T) {
	p := Plugin{Version: 1, ID: "library", Name: "Library", Kind: "component", Enabled: true, ComponentContractVersion: 1, PackageVersion: "1.0.0", Components: []ComponentDefinition{registryComponent("library/card", "1.0.0")}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveComponentLock(PackageCandidate{Plugin: p}, nil); err != nil {
		t.Fatal(err)
	}
}

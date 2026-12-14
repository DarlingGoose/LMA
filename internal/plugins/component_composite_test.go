package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func compositeFixture() (Plugin, Plugin) {
	library := registryPlugin("library", "1.0.0")
	library.Kind = "component"
	library.Tools = nil
	card := registryComponent("library/card", "1.0.0")
	card.Runtime.Kind = "declarative"
	card.Props = map[string]ParamSpec{"title": {Type: "string", Required: true, MaxLength: 80}}
	card.Slots = []string{"body"}
	card.Events = []string{"activate"}
	card.Root = &WidgetNode{Type: "card", Children: []WidgetNode{
		{Type: "text", Text: "{{props.title}}"},
		{Type: "slot", Slot: "body"},
		{Type: "button", Label: "Open", ActionID: "activate"},
	}}
	panel := registryComponent("library/panel", "1.0.0", PackageDependency{ID: "library/card", Version: "1.0.0"})
	panel.Runtime.Kind = "declarative"
	panel.Props = map[string]ParamSpec{"title": {Type: "string", Required: true}}
	panel.Events = []string{"activate"}
	panel.Root = &WidgetNode{Type: "component", ComponentID: "library/card", ComponentVersion: "1.0.0", Props: map[string]string{"title": "{{props.title}}"}, Events: map[string]string{"activate": "activate"}}
	library.Components = []ComponentDefinition{card, panel}
	app := registryPlugin("app", "1.0.0")
	app.PluginDependencies = []PackageDependency{{ID: "library", Version: "1.0.0"}}
	app.Widgets = []WidgetDefinition{{ID: "main", Name: "Main", Revision: 1,
		ComponentDependencies: []PackageDependency{{ID: "library/panel", Version: "1.0.0"}},
		Actions:               []WidgetAction{{ID: "open", Tool: "read"}},
		Root:                  WidgetNode{Type: "component", ComponentID: "library/panel", ComponentVersion: "1.0.0", Props: map[string]string{"title": "Reusable title"}, Events: map[string]string{"activate": "open"}},
	}}
	app.Widgets = append(app.Widgets, WidgetDefinition{ID: "card", Name: "Card", Revision: 1,
		ComponentDependencies: []PackageDependency{{ID: "library/card", Version: "1.0.0"}},
		Actions:               []WidgetAction{{ID: "open", Tool: "read"}},
		Root:                  WidgetNode{Type: "component", ComponentID: "library/card", ComponentVersion: "1.0.0", Props: map[string]string{"title": "Direct card"}, Events: map[string]string{"activate": "open"}, Slots: map[string][]WidgetNode{"body": {{Type: "text", Text: "Slot content"}}}},
	})
	return library, app
}

func TestDeclarativeCompositeAcrossUnrelatedPlugins(t *testing.T) {
	dir := t.TempDir()
	library, app := compositeFixture()
	if err := library.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := app.Validate(); err != nil {
		t.Fatal(err)
	}
	libraryBundle := ComponentBundle{Candidate: PackageCandidate{Plugin: library}}
	if _, err := InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: app}}, []ComponentBundle{libraryBundle}); err != nil {
		t.Fatal(err)
	}
	other := app
	other.ID, other.Name = "other", "Other"
	if _, err := InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: other}}, []ComponentBundle{libraryBundle}); err != nil {
		t.Fatal(err)
	}
	for _, plugin := range []Plugin{app, other} {
		widget := ExpandWidgetComponents(dir, plugin.ID, plugin.Widgets[0])
		if widget.Root.Type != "card" || len(widget.Root.Children) != 3 || widget.Root.Children[0].Text != "Reusable title" || widget.Root.Children[2].ActionID != "open" {
			t.Fatalf("bad expansion for %s: %+v", plugin.ID, widget.Root)
		}
		if len(widget.Actions) != 1 || widget.Actions[0].ID != "open" || widget.Actions[0].Tool != "read" {
			t.Fatal("expanded human control lost the agent-visible action contract")
		}
		card := ExpandWidgetComponents(dir, plugin.ID, plugin.Widgets[1])
		if card.Root.Type != "card" || len(card.Root.Children) != 3 || card.Root.Children[1].Children[0].Text != "Slot content" {
			t.Fatalf("slot did not expand for %s: %+v", plugin.ID, card.Root)
		}
	}
	if err := SetComponentRevocation(dir, "library/card", "1.0.0", true); err != nil {
		t.Fatal(err)
	}
	if result := ExpandWidgetComponents(dir, app.ID, app.Widgets[0]); !strings.Contains(result.Root.Text, "unavailable") {
		t.Fatal("revoked nested component remained active")
	}
	if err := SetComponentRevocation(dir, "library/card", "1.0.0", false); err != nil {
		t.Fatal(err)
	}
	if result := ExpandWidgetComponents(dir, app.ID, app.Widgets[0]); result.Root.Type != "card" {
		t.Fatal("restored component did not expand")
	}
}

func TestDeclarativeCompositeRejectsInvalidAndFallsBack(t *testing.T) {
	library, app := compositeFixture()
	bad := library
	bad.Components = append([]ComponentDefinition(nil), library.Components...)
	bad.Components[0].Root = &WidgetNode{Type: "script", Text: "alert(1)"}
	if err := bad.Validate(); err == nil {
		t.Fatal("executable node accepted")
	}
	bad = library
	bad.Components = append([]ComponentDefinition(nil), library.Components...)
	bad.Components[0].Root = &WidgetNode{Type: "text", Text: "{{props.unknown}}"}
	if err := bad.Validate(); err == nil {
		t.Fatal("unknown prop accepted")
	}
	bad = library
	bad.Components = append([]ComponentDefinition(nil), library.Components...)
	bad.Components[0].Root = &WidgetNode{Type: "button", Label: "Escalate", ActionID: "undeclared"}
	if err := bad.Validate(); err == nil {
		t.Fatal("undeclared component action accepted")
	}
	bad = library
	bad.Components = append([]ComponentDefinition(nil), library.Components...)
	bad.Components[0].Accessibility.Keyboard = false
	if err := bad.Validate(); err == nil {
		t.Fatal("non-keyboard interactive component accepted")
	}
	bad = library
	bad.Components = append([]ComponentDefinition(nil), library.Components...)
	bad.Components[1].Root = &WidgetNode{Type: "component", ComponentID: "library/card", ComponentVersion: "1.0.0", Events: map[string]string{"activate": "secret"}}
	if err := bad.Validate(); err == nil {
		t.Fatal("undeclared nested event forwarding accepted")
	}
	if result := ExpandWidgetComponents(t.TempDir(), app.ID, app.Widgets[0]); !strings.Contains(result.Root.Text, "unavailable") {
		t.Fatal("missing component did not fall back")
	}
	dir := t.TempDir()
	if _, err := InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: app}}, []ComponentBundle{{Candidate: PackageCandidate{Plugin: library}}}); err != nil {
		t.Fatal(err)
	}
	invalid := app.Widgets[0]
	invalid.Root.Props = map[string]string{"title": "Okay", "secret": "unexpected"}
	if result := ExpandWidgetComponents(dir, app.ID, invalid); !strings.Contains(result.Root.Text, "unavailable") {
		t.Fatal("unknown prop did not fall back")
	}
	invalid = app.Widgets[0]
	invalid.Root.Props = map[string]string{"title": "$sources.unknown.title"}
	if result := ExpandWidgetComponents(dir, app.ID, invalid); !strings.Contains(result.Root.Text, "unavailable") {
		t.Fatal("unknown binding did not fall back")
	}
	invalid = app.Widgets[0]
	invalid.Root.Events = nil
	if result := ExpandWidgetComponents(dir, app.ID, invalid); !strings.Contains(result.Root.Text, "unavailable") {
		t.Fatal("unmapped event did not fall back")
	}
	if err := os.WriteFile(filepath.Join(dir, "library.yaml"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := ExpandWidgetComponents(dir, app.ID, app.Widgets[0]); !strings.Contains(result.Root.Text, "unavailable") {
		t.Fatal("tampered package did not fall back")
	}
}

func TestDeclarativeCompositeUsesHighestPinnedCompatibleVersion(t *testing.T) {
	library, app := compositeFixture()
	newCard := library.Components[0]
	newCard.Version = "2.0.0"
	newCard.Root = &WidgetNode{Type: "text", Text: "Version two"}
	library.Components = append(library.Components, newCard)
	app.Widgets[1].ComponentDependencies[0].Version = "*"
	app.Widgets[1].Root.ComponentVersion = "*"
	dir := t.TempDir()
	if _, err := InstallComponentBundle(dir, ComponentBundle{Candidate: PackageCandidate{Plugin: app}}, []ComponentBundle{{Candidate: PackageCandidate{Plugin: library}}}); err != nil {
		t.Fatal(err)
	}
	expanded := ExpandWidgetComponents(dir, app.ID, app.Widgets[1])
	if expanded.Root.Type != "text" || expanded.Root.Text != "Version two" {
		t.Fatalf("wrong pinned component version: %+v", expanded.Root)
	}
}

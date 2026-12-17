package apiserver

import (
	"reflect"
	"testing"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestPlaybackToolRequirements(t *testing.T) {
	definition := plugins.WidgetDefinition{
		Sources: []plugins.WidgetSource{
			{
				ID:   "videos",
				Tool: "list_videos",
				Arguments: map[string]any{
					"collection": "$sources.collection.id",
				},
			},
			{
				ID:   "collection",
				Tool: "get_collection",
				When: "$sources.account.enabled",
			},
			{
				ID:   "account",
				Tool: "get_account",
			},
			{
				ID:   "unrelated",
				Tool: "unrelated_tool",
			},
		},
	}

	resource := plugins.WidgetResource{
		Source: "videos",
		Resolver: &plugins.WidgetResourceResolver{
			Tool: "resolve_media",
		},
	}

	got, err := playbackToolRequirements(
		definition,
		resource,
	)
	if err != nil {
		t.Fatal(err)
	}

	want := []playbackToolRequirement{
		{Tool: "get_account"},
		{Tool: "get_collection"},
		{Tool: "list_videos"},
		{Tool: "resolve_media", Sensitive: true},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v; want %#v", got, want)
	}
}

func TestPlaybackToolRequirementsInvalidGraph(t *testing.T) {
	tests := []struct {
		name    string
		sources []plugins.WidgetSource
	}{
		{
			name: "missing source",
		},
		{
			name: "missing dependency",
			sources: []plugins.WidgetSource{
				{
					ID:   "root",
					Tool: "list",
					When: "$sources.missing.enabled",
				},
			},
		},
		{
			name: "cycle",
			sources: []plugins.WidgetSource{
				{
					ID:   "root",
					Tool: "list",
					When: "$sources.child.enabled",
				},
				{
					ID:   "child",
					Tool: "get",
					When: "$sources.root.enabled",
				},
			},
		},
		{
			name: "duplicate source",
			sources: []plugins.WidgetSource{
				{ID: "root", Tool: "list"},
				{ID: "root", Tool: "get"},
			},
		},
		{
			name: "missing tool",
			sources: []plugins.WidgetSource{
				{ID: "root"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := playbackToolRequirements(
				plugins.WidgetDefinition{
					Sources: tt.sources,
				},
				plugins.WidgetResource{
					Source: "root",
				},
			)

			if err == nil {
				t.Fatal("invalid dependency graph accepted")
			}
		})
	}
}

func TestPlaybackToolRequirementsDeduplicatesTools(t *testing.T) {
	definition := plugins.WidgetDefinition{
		Sources: []plugins.WidgetSource{
			{
				ID:   "root",
				Tool: "list",
				When: "$sources.child.enabled",
			},
			{
				ID:   "child",
				Tool: "list",
			},
		},
	}

	got, err := playbackToolRequirements(
		definition,
		plugins.WidgetResource{
			Source: "root",
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 || got[0].Tool != "list" {
		t.Fatalf("unexpected requirements: %#v", got)
	}
}

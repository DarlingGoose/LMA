package mcp

import (
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestDeclaredToolRestrictions(t *testing.T) {
	cfg := ServerConfig{
		DeclaredTools: []DeclaredTool{
			{
				Name:         "resolve_media_resource",
				InternalOnly: true,
				ReadOnlyHint: true,
			},
		},
	}

	tools := []tunnel.MCPToolSummary{
		{
			Name:         "resolve_media_resource",
			ReadOnlyHint: true,
		},
		{
			Name:         "search_books",
			ReadOnlyHint: true,
		},
	}

	got := applyDeclaredToolRestrictions(cfg, tools)

	if !got[0].InternalOnly {
		t.Fatal("live catalog removed internal-only restriction")
	}

	if !got[0].ReadOnlyHint {
		t.Fatal("read-only resolver unexpectedly changed")
	}

	if got[1].InternalOnly {
		t.Fatal("unrelated tool became internal-only")
	}
}

func TestDeclaredToolRestrictionsDoNotRelaxPolicy(t *testing.T) {
	cfg := ServerConfig{
		DeclaredTools: []DeclaredTool{
			{
				Name:         "example",
				ReadOnlyHint: true,
			},
		},
	}

	tools := []tunnel.MCPToolSummary{
		{
			Name:                "example",
			InternalOnly:        true,
			DestructiveHint:     true,
			RequireConfirmation: true,
		},
	}

	got := applyDeclaredToolRestrictions(cfg, tools)[0]

	if !got.InternalOnly {
		t.Fatal("internal restriction was removed")
	}

	if !got.DestructiveHint {
		t.Fatal("destructive restriction was removed")
	}

	if !got.RequireConfirmation {
		t.Fatal("confirmation requirement was removed")
	}

	if got.ReadOnlyHint {
		t.Fatal("destructive tool became read-only")
	}
}

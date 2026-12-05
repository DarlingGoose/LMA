package chat

import (
	"fmt"
	"strings"
	"testing"
)

func TestToolCallBudgetRepeatAndClamp(t *testing.T) {
	b := NewToolCallBudget(20)
	if b.CheckRepeat("search", map[string]any{"q": "go"}) {
		t.Fatal("first call must not be flagged as repeat")
	}
	if !b.CheckRepeat("search", map[string]any{"q": "go"}) {
		t.Fatal("identical second call must be flagged as repeat")
	}
	if b.CheckRepeat("search", map[string]any{"q": "rust"}) {
		t.Fatal("different args must not be flagged as repeat")
	}

	c1 := b.ClampOutput("1234567890")
	if c1 != "1234567890" {
		t.Fatalf("unexpected first clamp: %q", c1)
	}
	c2 := b.ClampOutput("abcdefghijklmnop")
	if !strings.Contains(c2, "truncated") {
		t.Fatalf("expected second output to be truncated at budget, got %q", c2)
	}
	c3 := b.ClampOutput("more")
	if !strings.Contains(c3, "omitted") {
		t.Fatalf("expected third output to be omitted when budget exhausted, got %q", c3)
	}
}

func TestLazyToolCatalogSearchAndActivate(t *testing.T) {
	var defs []map[string]any
	tmap := map[string]allowedToolSpec{}
	for i := 0; i < 15; i++ {
		alias := fmt.Sprintf("srv%d__tool_%d", i%3, i)
		desc := "general helper"
		if i == 7 {
			alias = "git__list_commits"
			desc = "List recent git commits in repository"
		}
		defs = append(defs, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        alias,
				"description": desc,
			},
		})
		tmap[alias] = allowedToolSpec{ServerID: "git", ToolName: alias}
	}

	cat := NewLazyToolCatalog(defs, tmap)
	summary, loaded := cat.SearchAndActivate("git commits", 3)
	if !strings.Contains(summary, "git__list_commits") || len(loaded) == 0 || loaded[0].Alias != "git__list_commits" {
		t.Fatalf("expected git__list_commits top match, got summary=%q loaded=%d", summary, len(loaded))
	}
	// Second search for the same tool should not duplicate newlyLoaded.
	_, loadedAgain := cat.SearchAndActivate("git commits", 1)
	if len(loadedAgain) != 0 {
		t.Fatalf("expected already-loaded tool not to be returned twice, got %d", len(loadedAgain))
	}
}

func TestLazyToolCatalogPreservesAskApprovalPolicy(t *testing.T) {
	defs := []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "gpu-monitor__gpu_vram",
				"description": "Check NVIDIA GPU VRAM usage",
			},
		},
	}
	tmap := map[string]allowedToolSpec{
		"gpu-monitor__gpu_vram": {
			ServerID: "gpu-monitor",
			ToolName: "gpu_vram",
			Policy:   "ask",
		},
	}
	cat := NewLazyToolCatalog(defs, tmap)
	_, loaded := cat.SearchAndActivate("gpu vram", 3)
	if len(loaded) != 1 {
		t.Fatalf("expected 1 loaded tool, got %d", len(loaded))
	}
	if loaded[0].Spec.Policy != "ask" {
		t.Fatalf("expected Policy=ask on discovered tool, got %q", loaded[0].Spec.Policy)
	}
}

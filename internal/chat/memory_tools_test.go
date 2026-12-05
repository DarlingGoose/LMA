package chat

import (
	"testing"
)

func TestExtractHeuristicMemoryCandidates(t *testing.T) {
	cands := ExtractHeuristicMemoryCandidates("Remember that I prefer Go and MariaDB for backend projects.")
	if len(cands) != 1 {
		t.Fatalf("expected 1 candidate, got %v", cands)
	}
	if none := ExtractHeuristicMemoryCandidates("What is the weather in Tokyo?"); len(none) != 0 {
		t.Fatalf("expected 0 candidates for non-personal question, got %v", none)
	}
}

func TestRegisterBuiltInMemoryAndHistoryTools(t *testing.T) {
	tools, toolMap := registerBuiltInMemoryAndHistoryTools(nil, nil, true, false)
	if len(tools) != 2 || toolMap[ToolSearchHistory].ToolName != "search_history" || toolMap[ToolReadConversation].ToolName != "read_conversation" {
		t.Fatalf("expected 2 history tools when memory_opt_in=false, got %d tools", len(tools))
	}
	tools2, toolMap2 := registerBuiltInMemoryAndHistoryTools(nil, nil, true, true)
	if len(tools2) != 4 || toolMap2[ToolMemorySave].ToolName != "remember" || toolMap2[ToolMemorySearch].ToolName != "search" {
		t.Fatalf("expected 4 tools when memory_opt_in=true, got %d", len(tools2))
	}
}

func TestParseMemoryExtractorSetting(t *testing.T) {
	cases := []struct {
		raw          string
		wantLoaded   bool
		wantFallback string
	}{
		{"", false, ""},
		{"loaded", true, ""},
		{"LOADED", true, ""},
		{"loaded:qwen2.5:3b", true, "qwen2.5:3b"},
		{"loaded: llama3.2:latest ", true, "llama3.2:latest"},
		{"gemma4:12b", false, "gemma4:12b"},
	}
	for _, tc := range cases {
		gotLoaded, gotFallback := parseMemoryExtractorSetting(tc.raw)
		if gotLoaded != tc.wantLoaded || gotFallback != tc.wantFallback {
			t.Fatalf("parseMemoryExtractorSetting(%q) = (%v, %q), want (%v, %q)", tc.raw, gotLoaded, gotFallback, tc.wantLoaded, tc.wantFallback)
		}
	}
}

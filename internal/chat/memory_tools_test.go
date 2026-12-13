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
	if len(tools) != 3 || toolMap[ToolSearchHistory].ToolName != "search_history" || toolMap[ToolReadConversation].ToolName != "read_conversation" || toolMap[ToolReadToolResult].ToolName != "read_tool_result" {
		t.Fatalf("expected 3 history/result tools when memory_opt_in=false, got %d tools", len(tools))
	}
	tools2, toolMap2 := registerBuiltInMemoryAndHistoryTools(nil, nil, true, true)
	if len(tools2) != 6 || toolMap2[ToolMemorySave].ToolName != "remember" || toolMap2[ToolMemorySearch].ToolName != "search" || toolMap2[ToolMemoryForget].ToolName != "forget" {
		t.Fatalf("expected 6 tools when memory_opt_in=true, got %d", len(tools2))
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

func TestMCPCandidateDedupeRanking(t *testing.T) {
	offlineOwned := mcpServerCandidate{online: false, isOwned: true, isActive: true}
	onlineShared := mcpServerCandidate{online: true, isOwned: false, isActive: false}
	if !mcpCandidateBetter(onlineShared, offlineOwned) {
		t.Fatal("expected online candidate to beat offline candidate")
	}

	onlineActive := mcpServerCandidate{online: true, isActive: true, isOwned: false}
	onlineOwnedIdle := mcpServerCandidate{online: true, isActive: false, isOwned: true}
	if !mcpCandidateBetter(onlineActive, onlineOwnedIdle) {
		t.Fatal("expected active chat connector to beat inactive connector")
	}

	ownedBusy := mcpServerCandidate{online: true, isOwned: true, activeCount: 3}
	ownedIdle := mcpServerCandidate{online: true, isOwned: true, activeCount: 0}
	if !mcpCandidateBetter(ownedIdle, ownedBusy) {
		t.Fatal("expected lower active_count to win tie-break")
	}
}

func TestIsNearDuplicateMemory(t *testing.T) {
	if !IsNearDuplicateMemory("User prefers Go and MariaDB for backend projects", "Prefers Go and MariaDB for backend projects.") {
		t.Fatal("expected prefix/punctuation variant to match as near-duplicate")
	}
	if !IsNearDuplicateMemory("The user prefers open-source local AI tools and data control", "Prefers open-source local AI tools and full data control") {
		t.Fatal("expected high token overlap to match as near-duplicate")
	}
	if IsNearDuplicateMemory("Prefers Go for backend projects", "Lives in Seattle and enjoys hiking") {
		t.Fatal("expected unrelated memories not to match as duplicates")
	}
}

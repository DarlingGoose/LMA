package apiserver

import "testing"

func TestReadChatBudgetEnvironment(t *testing.T) {
	t.Setenv("LMA_CHAT_CONTEXT_BUDGET_CHARS", "120000")
	t.Setenv("LMA_CHAT_KEEP_RECENT_MESSAGES", "12")
	t.Setenv("LMA_CHAT_MEMORY_RECALL_LIMIT", "8")
	t.Setenv("LMA_CHAT_TOOL_MAX_INLINE_TOKENS", "32768")
	t.Setenv("LMA_CHAT_TOOL_MAX_TRANSPORT_BYTES", "33554432")
	cfg, err := readChatBudgetEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.contextBudgetChars != 120000 || cfg.keepRecentMessages != 12 || cfg.memoryRecallLimit != 8 || cfg.toolCaps.MaxInlineTokens != 32768 || cfg.toolCaps.MaxTransportBytes != 33554432 {
		t.Fatalf("chat budget environment not applied: %+v", cfg)
	}
}

func TestReadChatBudgetEnvironmentRejectsInvalidValue(t *testing.T) {
	t.Setenv("LMA_CHAT_TOOL_MAX_CALLS", "many")
	if _, err := readChatBudgetEnvironment(); err == nil {
		t.Fatal("invalid tool cap accepted")
	}
}

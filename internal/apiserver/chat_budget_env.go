package apiserver

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/DarlingGoose/lma/internal/chat"
	"github.com/DarlingGoose/lma/internal/datastore"
)

type chatBudgetEnvironment struct {
	contextBudgetChars int
	keepRecentMessages int
	memoryRecallLimit  int
	toolCaps           datastore.ToolExecutionLimits
}

const (
	maxConfiguredRecentMessages     = 1000
	maxConfiguredContextBudgetChars = 4000000
	maxConfiguredToolRounds         = 1000
	maxConfiguredToolCalls          = 10000
	maxConfiguredParallelCalls      = 64
	maxConfiguredInlineTokens       = 1048576
	maxConfiguredTransportBytes     = 1 << 30
)

func readChatBudgetEnvironment() (chatBudgetEnvironment, error) {
	var cfg chatBudgetEnvironment
	fields := []struct {
		name   string
		target *int
		max    int
	}{
		{"LMA_CHAT_CONTEXT_BUDGET_CHARS", &cfg.contextBudgetChars, maxConfiguredContextBudgetChars},
		{"LMA_CHAT_KEEP_RECENT_MESSAGES", &cfg.keepRecentMessages, maxConfiguredRecentMessages},
		{"LMA_CHAT_MEMORY_RECALL_LIMIT", &cfg.memoryRecallLimit, chat.MaxMemoryRecallLimit},
		{"LMA_CHAT_TOOL_MAX_ROUNDS", &cfg.toolCaps.MaxRounds, maxConfiguredToolRounds},
		{"LMA_CHAT_TOOL_MAX_CALLS", &cfg.toolCaps.MaxCalls, maxConfiguredToolCalls},
		{"LMA_CHAT_TOOL_MAX_PARALLEL_CALLS", &cfg.toolCaps.MaxParallelCalls, maxConfiguredParallelCalls},
		{"LMA_CHAT_TOOL_MAX_INLINE_TOKENS", &cfg.toolCaps.MaxInlineTokens, maxConfiguredInlineTokens},
	}
	for _, field := range fields {
		raw := strings.TrimSpace(os.Getenv(field.name))
		if raw == "" {
			continue
		}
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > field.max {
			return cfg, fmt.Errorf("%s must be an integer between 1 and %d", field.name, field.max)
		}
		*field.target = value
	}
	if raw := strings.TrimSpace(os.Getenv("LMA_CHAT_TOOL_MAX_TRANSPORT_BYTES")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 1 || value > maxConfiguredTransportBytes {
			return cfg, fmt.Errorf("LMA_CHAT_TOOL_MAX_TRANSPORT_BYTES must be an integer between 1 and %d", maxConfiguredTransportBytes)
		}
		cfg.toolCaps.MaxTransportBytes = value
	}
	return cfg, nil
}

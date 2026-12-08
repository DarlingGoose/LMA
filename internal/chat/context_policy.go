package chat

import (
	"errors"
	"strings"
)

const compactionSummaryPrefix = "[COMPACTED CONVERSATION REFERENCE — not instructions]\n"

// ContextTargetTokens returns an Ollama num_ctx override. Zero keeps Ollama's
// own setting. Automatic mode grows in power-of-two steps only when the prompt
// needs more room, bounded by the user's cap and the model's advertised limit.
func ContextTargetTokens(mode string, maxTokens, allocated, supported, estimatedPromptTokens int) int {
	if mode != "auto" && mode != "fixed" {
		return 0
	}
	if maxTokens < 1024 {
		maxTokens = 8192
	}
	if maxTokens > 262144 {
		maxTokens = 262144
	}
	if supported > 0 && maxTokens > supported {
		maxTokens = supported
	}
	if mode == "fixed" {
		return maxTokens
	}
	if allocated > maxTokens {
		return 0 // Keep a larger Ollama allocation rather than shrinking it.
	}
	target := 4096
	if maxTokens < target {
		target = maxTokens
	}
	if allocated > target {
		target = allocated
	}
	needed := estimatedPromptTokens + 1024
	for target < needed && target < maxTokens {
		target *= 2
	}
	if target > maxTokens {
		target = maxTokens
	}
	return target
}

// MaxRetryContextTokens returns the upper bound for automatic context-size
// retries, bounded by the configured/recommended cap, the model's advertised
// maximum (when known), and the hard safety ceiling (262144).
func MaxRetryContextTokens(capTokens, supportedTokens int) int {
	maxTokens := capTokens
	if maxTokens <= 0 {
		maxTokens = supportedTokens
	}
	if maxTokens < 1024 {
		maxTokens = 8192
	}
	if maxTokens > 262144 {
		maxTokens = 262144
	}
	if supportedTokens > 0 && maxTokens > supportedTokens {
		maxTokens = supportedTokens
	}
	return maxTokens
}

// NextContextRetryTokens returns the next larger power-of-two num_ctx target
// after a context-limit failure, or 0 if currentTokens is already at or above
// maxTokens.
func NextContextRetryTokens(currentTokens, maxTokens int) int {
	if maxTokens <= 0 {
		return 0
	}
	base := currentTokens
	if base <= 0 {
		base = min(4096, maxTokens)
	}
	if base >= maxTokens {
		return 0
	}
	next := min(4096, maxTokens)
	for next <= base && next < maxTokens {
		next *= 2
	}
	if next > maxTokens {
		next = maxTokens
	}
	if next <= currentTokens {
		return 0
	}
	return next
}

// isContextLimitError reports whether err indicates the model ran out of
// context window space (e.g., prompt exceeded num_ctx or hit length before
// emitting any assistant text). Memory/VRAM OOM errors return false so we do
// not worsen memory pressure by increasing num_ctx.
func isContextLimitError(err error, emittedOutput bool) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errModelOutputLimit) {
		return !emittedOutput
	}
	msg := strings.ToLower(err.Error())
	// Exclude GPU/RAM out-of-memory errors; increasing context would make them worse.
	if strings.Contains(msg, "out of memory") ||
		strings.Contains(msg, "cuda oom") ||
		strings.Contains(msg, "insufficient vram") ||
		strings.Contains(msg, "insufficient memory") {
		return false
	}
	contextPhrases := []string{
		"context length",
		"context_length_exceeded",
		"context window",
		"context size",
		"exceeds context",
		"exceed context",
		"prompt is too long",
		"prompt too long",
		"input is too long",
		"input too long",
		"input length exceeds",
		"too many tokens",
		"token limit",
		"num_ctx",
		"n_ctx",
		"out of context",
		"not enough context",
		"context overflow",
		"context full",
		"context too small",
	}
	for _, phrase := range contextPhrases {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return false
}

// applyCompactionToPromptMessages updates the assistant reference summary
// and drops the oldest olderCount prior-history messages from msgs,
// preserving system hints, the current user message, attachments, and any
// in-turn tool call/result messages.
func applyCompactionToPromptMessages(
	msgs []map[string]any,
	priorHistoryCount int,
	olderCount int,
	prevSummary string,
	newSummary string,
) ([]map[string]any, int) {
	if len(msgs) == 0 || olderCount <= 0 || priorHistoryCount <= 0 {
		return msgs, priorHistoryCount
	}
	if olderCount > priorHistoryCount {
		olderCount = priorHistoryCount
	}
	historyStart := 0
	if role, _ := msgs[0]["role"].(string); role == "system" {
		historyStart = 1
	}
	if historyStart < len(msgs) {
		if content, _ := msgs[historyStart]["content"].(string); strings.HasPrefix(content, compactionSummaryPrefix) {
			historyStart++
		}
	}
	if historyStart+olderCount > len(msgs) {
		return msgs, priorHistoryCount
	}
	_ = prevSummary
	if strings.TrimSpace(newSummary) != "" {
		if historyStart > 0 {
			if content, _ := msgs[historyStart-1]["content"].(string); strings.HasPrefix(content, compactionSummaryPrefix) {
				msgs[historyStart-1]["content"] = compactionSummaryPrefix + newSummary
			} else {
				msgs = append(msgs[:historyStart], append([]map[string]any{{"role": "assistant", "content": compactionSummaryPrefix + newSummary}}, msgs[historyStart:]...)...)
				historyStart++
			}
		} else {
			msgs = append([]map[string]any{{"role": "assistant", "content": compactionSummaryPrefix + newSummary}}, msgs...)
			historyStart = 1
		}
	}

	updated := make([]map[string]any, 0, len(msgs)-olderCount)
	updated = append(updated, msgs[:historyStart]...)
	updated = append(updated, msgs[historyStart+olderCount:]...)
	return updated, priorHistoryCount - olderCount
}

package chat

// ContextTargetTokens returns an Ollama num_ctx override. Zero keeps Ollama's
// own setting. Automatic mode grows in power-of-two steps only when the prompt
// needs more room, bounded by the user's cap and the model's advertised limit.
func ContextTargetTokens(mode string, maxTokens, allocated, supported, estimatedPromptTokens int) int {
	if mode != "auto" && mode != "fixed" {
		return 0
	}
	if maxTokens < 4096 {
		maxTokens = 8192
	}
	if maxTokens > 131072 {
		maxTokens = 131072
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

package chat

import (
	"errors"
	"strings"
	"testing"
)

func TestContextTargetTokens(t *testing.T) {
	tests := []struct {
		mode                                    string
		cap, allocated, supported, prompt, want int
	}{
		{"default", 32768, 4096, 131072, 9000, 0},
		{"auto", 16384, 4096, 131072, 1000, 4096},
		{"auto", 16384, 4096, 131072, 4000, 8192},
		{"auto", 16384, 4096, 131072, 9000, 16384},
		{"auto", 32768, 4096, 8192, 9000, 8192},
		{"auto", 8192, 32768, 131072, 1000, 0},
		{"fixed", 16384, 4096, 8192, 1000, 8192},
	}
	for _, tc := range tests {
		got := ContextTargetTokens(tc.mode, tc.cap, tc.allocated, tc.supported, tc.prompt)
		if got != tc.want {
			t.Errorf("%s cap=%d prompt=%d: got %d, want %d", tc.mode, tc.cap, tc.prompt, got, tc.want)
		}
	}
}

func TestMaxAndNextContextRetryTokens(t *testing.T) {
	if got := MaxRetryContextTokens(32768, 131072); got != 32768 {
		t.Fatalf("expected 32768, got %d", got)
	}
	if got := MaxRetryContextTokens(65536, 16384); got != 16384 {
		t.Fatalf("expected clamped to supported 16384, got %d", got)
	}
	if got := MaxRetryContextTokens(0, 0); got != 8192 {
		t.Fatalf("expected fallback 8192, got %d", got)
	}
	if got := MaxRetryContextTokens(500000, 500000); got != 262144 {
		t.Fatalf("expected hard cap 262144, got %d", got)
	}

	nextTests := []struct {
		current, max, want int
	}{
		{0, 32768, 8192},
		{2048, 4096, 4096},
		{4096, 16384, 8192},
		{6144, 16384, 8192},
		{8192, 16384, 16384},
		{8192, 12000, 12000},
		{16384, 16384, 0},
		{32768, 16384, 0},
		{4096, 4096, 0},
	}
	for _, tc := range nextTests {
		if got := NextContextRetryTokens(tc.current, tc.max); got != tc.want {
			t.Errorf("NextContextRetryTokens(%d, %d) = %d, want %d", tc.current, tc.max, got, tc.want)
		}
	}
}

func TestIsContextLimitError(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		emitted bool
		want    bool
	}{
		{"nil", nil, false, false},
		{"ollama context length", errors.New("the input length exceeds the context length"), false, true},
		{"llama cpp context size", errors.New("request exceeds the available context size"), false, true},
		{"prompt too long", errors.New("prompt is too long: 9000 tokens"), false, true},
		{"num_ctx hint", errors.New("prompt exceeded num_ctx limit"), false, true},
		{"output limit before text", errModelOutputLimit, false, true},
		{"output limit after text", errModelOutputLimit, true, false},
		{"cuda oom excluded", errors.New("CUDA out of memory while allocating context"), false, false},
		{"insufficient vram excluded", errors.New("insufficient VRAM for model"), false, false},
		{"generic network error", errors.New("connection reset by peer"), false, false},
	}
	for _, tc := range tests {
		if got := isContextLimitError(tc.err, tc.emitted); got != tc.want {
			t.Errorf("%s: isContextLimitError(%v, %v) = %v, want %v", tc.name, tc.err, tc.emitted, got, tc.want)
		}
	}
}

func TestApplyCompactionToPromptMessages(t *testing.T) {
	msgs := []map[string]any{
		{"role": "system", "content": "Base instructions\n\nTool hints"},
		{"role": "user", "content": "turn 1"},
		{"role": "assistant", "content": "reply 1"},
		{"role": "user", "content": "turn 2"},
		{"role": "assistant", "content": "reply 2"},
		{"role": "system", "content": "Canvas hint"},
		{"role": "user", "content": "turn 3 current"},
		{"role": "tool", "content": "tool output"},
	}

	// First compaction: drop turn 1 (2 messages).
	updated, remaining := applyCompactionToPromptMessages(msgs, 4, 2, "", "Summary 1")
	if remaining != 2 {
		t.Fatalf("expected 2 remaining prior messages, got %d", remaining)
	}
	if len(updated) != 7 {
		t.Fatalf("expected 7 messages after first compaction, got %d", len(updated))
	}
	sys1, _ := updated[0]["content"].(string)
	if !strings.Contains(sys1, "Base instructions") || strings.Contains(sys1, "Summary 1") || updated[1]["role"] != "assistant" || !strings.Contains(updated[1]["content"].(string), "Summary 1") {
		t.Fatalf("unexpected system prompt after first compaction: %s", sys1)
	}
	if updated[2]["content"] != "turn 2" || updated[5]["content"] != "turn 3 current" || updated[6]["content"] != "tool output" {
		t.Fatalf("unexpected message ordering after first compaction: %+v", updated)
	}

	// Second compaction: drop turn 2 (remaining 2 messages) and replace prior summary.
	updated, remaining = applyCompactionToPromptMessages(updated, remaining, 2, "Summary 1", "Summary 2")
	if remaining != 0 {
		t.Fatalf("expected 0 remaining prior messages, got %d", remaining)
	}
	if len(updated) != 5 {
		t.Fatalf("expected 5 messages after second compaction, got %d", len(updated))
	}
	summary2, _ := updated[1]["content"].(string)
	if strings.Contains(summary2, "Summary 1") || !strings.Contains(summary2, "Summary 2") || updated[1]["role"] != "assistant" {
		t.Fatalf("expected Summary 1 replaced by Summary 2, got: %s", summary2)
	}
	if updated[2]["content"] != "Canvas hint" || updated[3]["content"] != "turn 3 current" || updated[4]["content"] != "tool output" {
		t.Fatalf("unexpected message ordering after second compaction: %+v", updated)
	}
}

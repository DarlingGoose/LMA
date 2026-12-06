package chat

import "testing"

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

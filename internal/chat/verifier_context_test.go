package chat

import "testing"

func TestVerifierContextForModel(t *testing.T) {
	cases := []struct {
		name                                  string
		requested, allocated, supported, want int
	}{
		{"automatic", 0, 8192, 32768, 16384},
		{"small model", 0, 4096, 4096, 4096},
		{"user setting", 65536, 8192, 131072, 65536},
		{"supported cap", 65536, 8192, 32768, 32768},
		{"allocated fallback", 65536, 8192, 0, 8192},
		{"server cap", 2 << 20, 0, 0, 1 << 20},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := verifierContextForModel(tc.requested, tc.allocated, tc.supported); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestVerifierCriticOptionsScaleWithContext(t *testing.T) {
	small := verifierCriticOptions(4096)
	large := verifierCriticOptions(65536)
	if small.MaxEvidenceBytes >= large.MaxEvidenceBytes || large.MaxEvidenceBytes > 128<<10 {
		t.Fatalf("evidence limits small=%d large=%d", small.MaxEvidenceBytes, large.MaxEvidenceBytes)
	}
	if small.MaxResponseTokens+small.MaxPromptBytes/4+small.MaxEvidenceBytes/3 >= 4096 {
		t.Fatal("small verifier context has no prompt reserve")
	}
}

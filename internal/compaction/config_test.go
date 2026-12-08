package compaction

import "testing"

func TestResolvePolicyPrecedenceAndRecommendation(t *testing.T) {
	base := Policy{StrategyName: "automatic", HighWatermark: .8, LowWatermark: .55}
	model := Policy{StrategyName: "retrieval", HighWatermark: .75}
	conversation := Policy{LowWatermark: .4}
	request := Policy{StrategyName: "sliding_window"}
	got := ResolvePolicy(base, &model, &conversation, &request)
	if got.StrategyName != "sliding_window" || got.HighWatermark != .75 || got.LowWatermark != .4 {
		t.Fatalf("unexpected override resolution: %+v", got)
	}
	disabled := false
	if resolved := ResolvePolicy(Policy{AllowAdditionalInference: boolPointer(true)}, &Policy{AllowAdditionalInference: &disabled}); resolved.AllowAdditionalInference == nil || *resolved.AllowAdditionalInference {
		t.Fatal("explicit inference disable did not override global setting")
	}
	cases := []struct {
		window     int
		size, want string
	}{
		{1024, "8b", "sliding_window"},
		{4096, "1.5B", "structured"},
		{4096, "7b", "extractive"},
		{8192, "llama:7b", "extractive"},
		{16384, "3b", "retrieval"},
		{131072, "1b", "adaptive"},
	}
	for _, tc := range cases {
		if actual := RecommendStrategy(tc.window, tc.size); actual != tc.want {
			t.Errorf("%d/%s: got %s, want %s", tc.window, tc.size, actual, tc.want)
		}
	}
}

func boolPointer(v bool) *bool { return &v }

func TestValidatePolicy(t *testing.T) {
	if err := ValidatePolicy(Policy{StrategyName: "automatic"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePolicy(Policy{StrategyName: "missing"}); err == nil {
		t.Fatal("unknown strategy accepted")
	}
	if err := ValidatePolicy(Policy{HighWatermark: .5, LowWatermark: .6}); err == nil {
		t.Fatal("inverted watermarks accepted")
	}
}

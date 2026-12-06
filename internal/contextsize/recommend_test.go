package contextsize

import (
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestRecommendMaxUsesMemoryAndModelSize(t *testing.T) {
	model := tunnel.ModelInfo{Name: "small:8b", Size: 5 * gib, MaxContextLength: 131072}
	gb := func(n int64) *int64 { v := n * gib; return &v }
	tests := []struct {
		name string
		hw   *tunnel.HardwareSummary
		want int
	}{
		{"unknown", nil, 8192},
		{"8 GB GPU", &tunnel.HardwareSummary{VRAMTotalBytes: gb(8), VRAMAvailableBytes: gb(8)}, 4096},
		{"16 GB GPU", &tunnel.HardwareSummary{VRAMTotalBytes: gb(16), VRAMAvailableBytes: gb(16)}, 16384},
		{"24 GB GPU", &tunnel.HardwareSummary{VRAMTotalBytes: gb(24), VRAMAvailableBytes: gb(24)}, 32768},
		{"32 GB RAM", &tunnel.HardwareSummary{RAMTotalBytes: gb(32), RAMAvailableBytes: gb(32)}, 16384},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := RecommendMax(tc.hw, model, nil); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
	model.MaxContextLength = 8192
	if got := RecommendMax(&tunnel.HardwareSummary{VRAMTotalBytes: gb(24), VRAMAvailableBytes: gb(24)}, model, nil); got != 8192 {
		t.Fatalf("model support cap: got %d", got)
	}
}

func TestForModelDistinguishesOldConnectorMaximumFromAllocation(t *testing.T) {
	legacy := &tunnel.Capabilities{Ollama: &tunnel.OllamaCapability{Models: []tunnel.ModelInfo{{Name: "m", Size: 5 * gib, ContextLength: 131072}}}}
	allocated, supported, recommended := ForModel(legacy, "m")
	if allocated != 0 || supported != 0 || recommended != 8192 {
		t.Fatalf("legacy unloaded model: allocation=%d supported=%d recommendation=%d", allocated, supported, recommended)
	}
	legacy.Ollama.RunningModels = []tunnel.RunningModel{{Name: "m", ContextLength: 4096}}
	allocated, _, _ = ForModel(legacy, "m")
	if allocated != 4096 {
		t.Fatalf("loaded allocation = %d, want 4096", allocated)
	}
}

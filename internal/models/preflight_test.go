package models

import (
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func int64Ptr(v int64) *int64 { return &v }

func TestAssessDiskFit(t *testing.T) {
	gib := int64(1024 * 1024 * 1024)

	fit, headroom, eff := AssessDiskFit(int64Ptr(2*gib), int64Ptr(8*gib), 0)
	if fit != DiskFitFits || headroom != MinDiskHeadroomBytes || eff == nil || *eff != 8*gib {
		t.Fatalf("fits case: fit=%s headroom=%d eff=%v", fit, headroom, eff)
	}

	// Active reservation reduces effective free space below download + headroom.
	fit, _, eff = AssessDiskFit(int64Ptr(4*gib), int64Ptr(8*gib), 4*gib)
	if fit != DiskFitTooLarge || eff == nil || *eff != 4*gib {
		t.Fatalf("reserved case: fit=%s eff=%v, want too_large", fit, eff)
	}

	// Missing estimate or free space must report unknown rather than guessing.
	fit, _, _ = AssessDiskFit(nil, int64Ptr(8*gib), 0)
	if fit != DiskFitUnknown {
		t.Fatalf("nil download: fit=%s, want unknown", fit)
	}
	fit, _, _ = AssessDiskFit(int64Ptr(2*gib), nil, 0)
	if fit != DiskFitUnknown {
		t.Fatalf("nil free disk: fit=%s, want unknown", fit)
	}
}

func TestAssessMemoryFit(t *testing.T) {
	gib := int64(1024 * 1024 * 1024)

	fit, _, _ := AssessMemoryFit(int64Ptr(4*gib), &tunnel.HardwareSummary{
		VRAMAvailableBytes: int64Ptr(12 * gib),
		RAMAvailableBytes:  int64Ptr(16 * gib),
	}, nil)
	if fit != MemoryFitLikelyFits {
		t.Fatalf("4 GiB on 12 GiB VRAM: got %s, want likely_fits", fit)
	}

	fit, _, _ = AssessMemoryFit(int64Ptr(12*gib), &tunnel.HardwareSummary{
		VRAMAvailableBytes: int64Ptr(8 * gib),
		RAMAvailableBytes:  int64Ptr(16 * gib),
	}, nil)
	if fit != MemoryFitMayOffloadOrSlow {
		t.Fatalf("12 GiB on 8 GiB VRAM + 16 GiB RAM: got %s, want may_offload_or_slow", fit)
	}

	fit, _, _ = AssessMemoryFit(int64Ptr(40*gib), &tunnel.HardwareSummary{
		VRAMAvailableBytes: int64Ptr(8 * gib),
		RAMAvailableBytes:  int64Ptr(16 * gib),
	}, nil)
	if fit != MemoryFitLikelyTooLarge {
		t.Fatalf("40 GiB on 8+16 GiB: got %s, want likely_too_large", fit)
	}

	fit, _, _ = AssessMemoryFit(int64Ptr(4*gib), &tunnel.HardwareSummary{RAMUnknown: true, VRAMUnknown: true}, nil)
	if fit != MemoryFitUnknown {
		t.Fatalf("unknown memory telemetry: got %s, want unknown", fit)
	}
}

func TestParseShowCapabilities(t *testing.T) {
	caps, src := ParseShowCapabilities([]byte(`{"capabilities":["completion","vision","tools","vision"]}`))
	if src != CapabilitySourceLocalShow || len(caps) != 3 || caps[0] != "completion" || caps[1] != "vision_input" || caps[2] != "tools" {
		t.Fatalf("ParseShowCapabilities = %v, %s", caps, src)
	}

	caps, src = ParseShowCapabilities([]byte(`{"details":{"family":"llama"}}`))
	if src != CapabilitySourceUnknown || len(caps) != 0 {
		t.Fatalf("missing capabilities: got %v, %s; want nil, unknown", caps, src)
	}
}

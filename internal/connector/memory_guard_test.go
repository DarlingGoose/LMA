package connector

import (
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func int64Ptr(v int64) *int64 { return &v }

func TestCheckMemoryCeiling(t *testing.T) {
	// 92% RAM used, 85% VRAM used.
	hw := &tunnel.HardwareSummary{
		RAMTotalBytes:      int64Ptr(100 << 30),
		RAMAvailableBytes:  int64Ptr(8 << 30),
		VRAMTotalBytes:     int64Ptr(24 << 30),
		VRAMAvailableBytes: int64Ptr(3600 << 20), // ~15% free => 85% used
	}

	// Unlimited (0, 0) allows.
	if err := CheckMemoryCeiling(hw, 0, 0); err != nil {
		t.Fatalf("expected nil with unlimited config, got %v", err)
	}

	// RAM ceiling 90% rejects 92% usage.
	if err := CheckMemoryCeiling(hw, 90, 0); err == nil || !strings.Contains(err.Error(), "RAM usage") {
		t.Fatalf("expected RAM ceiling error, got %v", err)
	}

	// VRAM ceiling 80% rejects 85% usage.
	if err := CheckMemoryCeiling(hw, 95, 80); err == nil || !strings.Contains(err.Error(), "VRAM usage") {
		t.Fatalf("expected VRAM ceiling error, got %v", err)
	}

	// Both under ceiling (95% RAM, 90% VRAM) allows.
	if err := CheckMemoryCeiling(hw, 95, 90); err != nil {
		t.Fatalf("expected allowed under ceilings, got %v", err)
	}
}

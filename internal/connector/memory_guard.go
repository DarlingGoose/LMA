package connector

import (
	"context"
	"fmt"
	"strings"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// isInferenceEndpoint returns true for Ollama endpoints that load or run models
// and should be guarded by configured RAM/VRAM usage ceilings.
func isInferenceEndpoint(targetID string) bool {
	p := strings.TrimSpace(targetID)
	return p == "/api/chat" || p == "/api/generate" || p == "/api/embed" || p == "/api/embeddings"
}

// CheckMemoryCeiling compares live hardware RAM/VRAM usage against the configured
// percentage limits (1..100; 0 disables the check). Returns a clear human-readable
// error when either ceiling is exceeded.
func CheckMemoryCeiling(hw *tunnel.HardwareSummary, maxRAMPct, maxVRAMPct int) error {
	if hw == nil || (maxRAMPct <= 0 && maxVRAMPct <= 0) {
		return nil
	}
	if maxRAMPct > 0 && hw.RAMTotalBytes != nil && hw.RAMAvailableBytes != nil && *hw.RAMTotalBytes > 0 {
		used := *hw.RAMTotalBytes - *hw.RAMAvailableBytes
		if used < 0 {
			used = 0
		}
		usedPct := int((used * 100) / *hw.RAMTotalBytes)
		if usedPct >= maxRAMPct {
			return fmt.Errorf("host RAM usage %d%% exceeds configured --max-ram-percent=%d%%", usedPct, maxRAMPct)
		}
	}
	if maxVRAMPct > 0 && hw.VRAMTotalBytes != nil && hw.VRAMAvailableBytes != nil && *hw.VRAMTotalBytes > 0 {
		used := *hw.VRAMTotalBytes - *hw.VRAMAvailableBytes
		if used < 0 {
			used = 0
		}
		usedPct := int((used * 100) / *hw.VRAMTotalBytes)
		if usedPct >= maxVRAMPct {
			return fmt.Errorf("host GPU VRAM usage %d%% exceeds configured --max-vram-percent=%d%%", usedPct, maxVRAMPct)
		}
	}
	return nil
}

func (a *Agent) checkMemoryLimits(ctx context.Context, targetID string) error {
	if (a.cfg.MaxRAMPercent <= 0 && a.cfg.MaxVRAMPercent <= 0) || !isInferenceEndpoint(targetID) {
		return nil
	}
	hw := a.cfg.HardwareProbe(ctx)
	return CheckMemoryCeiling(hw, a.cfg.MaxRAMPercent, a.cfg.MaxVRAMPercent)
}

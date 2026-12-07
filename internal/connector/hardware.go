package connector

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// ProbeHardware gathers owner-visible preflight metrics (free bytes on Ollama's
// model-storage filesystem, RAM, and VRAM when measurable) without exposing
// host filesystem paths. Unavailable measurements are marked unknown.
func ProbeHardware(ctx context.Context) *tunnel.HardwareSummary {
	summary := &tunnel.HardwareSummary{
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		CPUCores: runtime.NumCPU(),
	}

	if storagePath := resolveOllamaModelsPath(); storagePath != "" {
		if freeBytes, ok := probeDiskFreeBytes(storagePath); ok {
			summary.StorageFreeBytes = &freeBytes
		} else {
			summary.StorageFreeUnknown = true
		}
	} else {
		summary.StorageFreeUnknown = true
	}

	if total, avail, ok := probeMemoryBytes(); ok {
		summary.RAMTotalBytes = &total
		summary.RAMAvailableBytes = &avail
	} else {
		summary.RAMUnknown = true
	}

	if vTotal, vAvail, utilPct, hasUtil, ok := probeNvidiaGPU(ctx); ok {
		summary.VRAMTotalBytes = &vTotal
		summary.VRAMAvailableBytes = &vAvail
		if hasUtil {
			summary.GPUUtilizationPct = &utilPct
		}
	} else if vTotal, vAvail, utilPct, hasUtil, ok := probeAMDSysfsGPU("/sys/class/drm"); ok {
		summary.VRAMTotalBytes = &vTotal
		summary.VRAMAvailableBytes = &vAvail
		if hasUtil {
			summary.GPUUtilizationPct = &utilPct
		}
	} else {
		summary.VRAMUnknown = true
	}

	return summary
}

// probeAMDSysfsVRAMBytes reads the amdgpu driver's byte counters. It is used
// when nvidia-smi is unavailable, including on headless ROCm hosts.
func probeAMDSysfsVRAMBytes(drmRoot string) (total, avail int64, ok bool) {
	total, avail, _, _, ok = probeAMDSysfsGPU(drmRoot)
	return total, avail, ok
}

func probeAMDSysfsGPU(drmRoot string) (total, avail int64, maxUtilPct int, hasUtil bool, ok bool) {
	devices, err := filepath.Glob(filepath.Join(drmRoot, "card*", "device"))
	if err != nil {
		return 0, 0, 0, false, false
	}
	for _, device := range devices {
		vendor, err := os.ReadFile(filepath.Join(device, "vendor"))
		if err != nil || !strings.EqualFold(strings.TrimSpace(string(vendor)), "0x1002") {
			continue
		}
		totalRaw, errTotal := os.ReadFile(filepath.Join(device, "mem_info_vram_total"))
		usedRaw, errUsed := os.ReadFile(filepath.Join(device, "mem_info_vram_used"))
		if errTotal != nil || errUsed != nil {
			continue
		}
		cardTotal, errTotal := strconv.ParseInt(strings.TrimSpace(string(totalRaw)), 10, 64)
		cardUsed, errUsed := strconv.ParseInt(strings.TrimSpace(string(usedRaw)), 10, 64)
		if errTotal != nil || errUsed != nil || cardTotal <= 0 || cardUsed < 0 || cardUsed > cardTotal {
			continue
		}
		total += cardTotal
		avail += cardTotal - cardUsed
		ok = true
		if busyRaw, errBusy := os.ReadFile(filepath.Join(device, "gpu_busy_percent")); errBusy == nil {
			if pct, errPct := strconv.Atoi(strings.TrimSpace(string(busyRaw))); errPct == nil && pct >= 0 && pct <= 100 {
				if !hasUtil || pct > maxUtilPct {
					maxUtilPct = pct
				}
				hasUtil = true
			}
		}
	}
	return total, avail, maxUtilPct, hasUtil, ok
}

// resolveOllamaModelsPath returns the existing directory backing Ollama's model
// storage (for local statfs only; never sent over the network).
func resolveOllamaModelsPath() string {
	candidates := []string{}
	if env := strings.TrimSpace(os.Getenv("OLLAMA_MODELS")); env != "" {
		candidates = append(candidates, env)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".ollama", "models"), filepath.Join(home, ".ollama"), home)
	}
	for _, p := range candidates {
		cur := p
		for cur != "" && cur != filepath.Dir(cur) {
			if info, err := os.Stat(cur); err == nil && info.IsDir() {
				return cur
			}
			cur = filepath.Dir(cur)
		}
	}
	return ""
}

func probeNvidiaGPU(ctx context.Context) (total, avail int64, maxUtilPct int, hasUtil bool, ok bool) {
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		return 0, 0, 0, false, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, "nvidia-smi", "--query-gpu=memory.total,memory.free,utilization.gpu", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return 0, 0, 0, false, false
	}
	var sumTotal, sumFree int64
	var found bool
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			continue
		}
		tMiB, err1 := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
		fMiB, err2 := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		sumTotal += tMiB * 1024 * 1024
		sumFree += fMiB * 1024 * 1024
		found = true
		if len(parts) >= 3 {
			if pct, err3 := strconv.Atoi(strings.TrimSpace(parts[2])); err3 == nil && pct >= 0 && pct <= 100 {
				if !hasUtil || pct > maxUtilPct {
					maxUtilPct = pct
				}
				hasUtil = true
			}
		}
	}
	return sumTotal, sumFree, maxUtilPct, hasUtil, found
}

const (
	externalVRAMBusyPercentThreshold = 30
	externalVRAMBusyMinBytes         = 1 << 30 // 1 GiB minimum to ignore desktop compositor overhead
	externalGPUUtilBusyThreshold     = 50      // >=50% GPU compute utilization while LMA is idle
)

// EvaluateExternalGPUPressure detects when a non-Ollama application (such as a
// game, 3D renderer, or video encoder) is consuming significant GPU VRAM or
// compute while LMA is running on the same machine, and annotates hw in place.
func EvaluateExternalGPUPressure(hw *tunnel.HardwareSummary, ollama *tunnel.OllamaCapability, activeInferenceRequests int) {
	if hw == nil {
		return
	}
	hw.ExternalGPUBusy = false
	hw.ExternalGPUBusyReason = ""

	var ollamaVRAM int64
	if ollama != nil {
		for _, rm := range ollama.RunningModels {
			if rm.SizeVRAM > 0 {
				ollamaVRAM += rm.SizeVRAM
			}
		}
	}

	if hw.VRAMTotalBytes != nil && hw.VRAMAvailableBytes != nil && *hw.VRAMTotalBytes > 0 {
		totalUsed := *hw.VRAMTotalBytes - *hw.VRAMAvailableBytes
		if totalUsed < 0 {
			totalUsed = 0
		}
		extUsed := totalUsed - ollamaVRAM
		if extUsed < 0 {
			extUsed = 0
		}
		hw.ExternalVRAMUsedBytes = &extUsed

		extPct := int((extUsed * 100) / *hw.VRAMTotalBytes)
		if extUsed >= externalVRAMBusyMinBytes && extPct >= externalVRAMBusyPercentThreshold {
			hw.ExternalGPUBusy = true
			hw.ExternalGPUBusyReason = fmt.Sprintf("external app using %.1f GiB VRAM (%d%%)", float64(extUsed)/float64(1<<30), extPct)
			return
		}
	}

	if activeInferenceRequests == 0 && hw.GPUUtilizationPct != nil && *hw.GPUUtilizationPct >= externalGPUUtilBusyThreshold {
		hw.ExternalGPUBusy = true
		hw.ExternalGPUBusyReason = fmt.Sprintf("GPU %d%% busy while LMA idle", *hw.GPUUtilizationPct)
	}
}

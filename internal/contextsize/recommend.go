package contextsize

import (
	"strings"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

const gib = int64(1 << 30)

// RecommendMax returns a conservative context cap from current free memory.
// Model files do not reveal a dependable KV-cache cost, so this is a heuristic,
// not a promise that Ollama can load the model at the recommended size.
func RecommendMax(hw *tunnel.HardwareSummary, model tunnel.ModelInfo, running *tunnel.RunningModel) int {
	const fallback = 8192
	if hw == nil {
		return clampSupported(fallback, model.MaxContextLength)
	}

	loaded := running != nil && running.Name == model.Name
	if model.Size <= 0 && loaded && running.Size > 0 {
		model.Size = running.Size
	}
	if model.Size <= 0 {
		return clampSupported(fallback, model.MaxContextLength)
	}
	allocated := 4096
	if loaded && running.ContextLength > allocated {
		allocated = running.ContextLength
	}
	perToken := estimatedKVBytesPerToken(model)
	var room int64
	var confidence bool
	if hw.VRAMAvailableBytes != nil {
		reserve := gib
		if hw.VRAMTotalBytes != nil && *hw.VRAMTotalBytes/10 > reserve {
			reserve = *hw.VRAMTotalBytes / 10
		}
		room = *hw.VRAMAvailableBytes - reserve
		if !loaded {
			room -= model.Size * 5 / 4
		}
		room /= 2 // Leave space for other processes and model-specific overhead.
		confidence = true
	} else if hw.RAMAvailableBytes != nil {
		reserve := 2 * gib
		if hw.RAMTotalBytes != nil && *hw.RAMTotalBytes/10 > reserve {
			reserve = *hw.RAMTotalBytes / 10
		}
		room = *hw.RAMAvailableBytes - reserve
		if !loaded {
			room -= model.Size * 5 / 4
		}
		room /= 4 // RAM can hide an unmeasured GPU, so be more cautious.
		confidence = true
	}
	if !confidence {
		return clampSupported(fallback, model.MaxContextLength)
	}
	if room < 0 {
		room = 0
	}
	possible := int64(allocated) + room/perToken
	cap := 4096
	for cap < 131072 && int64(cap*2) <= possible {
		cap *= 2
	}
	if cap < allocated {
		cap = allocated // Do not suggest shrinking a model Ollama already loaded.
	}
	if hw.VRAMAvailableBytes == nil && cap > 32768 {
		cap = 32768
	}
	return clampSupported(cap, model.MaxContextLength)
}

// AnnotateModels adds recommendations to a connector capability snapshot.
func AnnotateModels(cap *tunnel.OllamaCapability, hw *tunnel.HardwareSummary) {
	if cap == nil {
		return
	}
	for i := range cap.Models {
		var running *tunnel.RunningModel
		for j := range cap.RunningModels {
			if cap.RunningModels[j].Name == cap.Models[i].Name {
				running = &cap.RunningModels[j]
				break
			}
		}
		cap.Models[i].RecommendedContextLength = RecommendMax(hw, cap.Models[i], running)
	}
}

// ForModel resolves allocation, advertised maximum, and the current device
// recommendation. It treats the unloaded context_length from older connectors
// as ambiguous because they used that field for the advertised maximum.
func ForModel(caps *tunnel.Capabilities, name string) (allocated, supported, recommended int) {
	if caps == nil || caps.Ollama == nil {
		return 0, 0, 8192
	}
	var model *tunnel.ModelInfo
	for i := range caps.Ollama.Models {
		if caps.Ollama.Models[i].Name == name {
			model = &caps.Ollama.Models[i]
			break
		}
	}
	if model == nil {
		return 0, 0, 8192
	}
	var running *tunnel.RunningModel
	for i := range caps.Ollama.RunningModels {
		if caps.Ollama.RunningModels[i].Name == name {
			running = &caps.Ollama.RunningModels[i]
			break
		}
	}
	if running != nil && running.ContextLength > 0 {
		allocated = running.ContextLength
	} else if model.MaxContextLength > 0 {
		allocated = model.ContextLength
	}
	supported = model.MaxContextLength
	recommended = RecommendMax(caps.Hardware, *model, running)
	return
}

func estimatedKVBytesPerToken(model tunnel.ModelInfo) int64 {
	// These deliberately high allowances cover common grouped-query models,
	// while making no claim of architecture-specific precision.
	if model.Size >= 25*gib || strings.Contains(strings.ToLower(model.ParameterSize), "70b") {
		return 1 << 20
	}
	if model.Size >= 12*gib {
		return 512 << 10
	}
	return 256 << 10
}

func clampSupported(cap, supported int) int {
	if cap > 131072 {
		cap = 131072
	}
	if supported > 0 && cap > supported {
		cap = supported
	}
	return cap
}

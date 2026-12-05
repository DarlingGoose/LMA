package models

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

const (
	DiskFitFits     = "fits"
	DiskFitTooLarge = "too_large"
	DiskFitUnknown  = "unknown"

	MemoryFitLikelyFits       = "likely_fits"
	MemoryFitMayOffloadOrSlow = "may_offload_or_slow"
	MemoryFitLikelyTooLarge   = "likely_too_large"
	MemoryFitUnknown          = "unknown"

	EstimateSourceRegistry = "registry_manifest"
	EstimateSourceCatalog  = "catalog"
	EstimateSourceUnknown  = "unknown"

	CapabilitySourceLocalShow = "local_show"
	CapabilitySourceCatalog   = "catalog"
	CapabilitySourceUnknown   = "unknown"

	MinDiskHeadroomBytes int64 = 512 * 1024 * 1024 // 512 MiB minimum safety margin
)

type LayerDigest struct {
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

// ModelEstimate holds pre-pull size and provisional capability metadata.
type ModelEstimate struct {
	TotalBytes          *int64
	Layers              []LayerDigest
	Quantization        string
	EstimateSource      string
	CatalogCapabilities []string
	CapabilitySource    string
}

// Estimator resolves pre-pull size and provisional catalog capabilities for a model tag.
type Estimator interface {
	Estimate(ctx context.Context, modelName string) (ModelEstimate, error)
}

// RegistryEstimator fetches OCI manifests from an Ollama-compatible registry.
// When the registry is unreachable or returns no trustworthy size, it reports
// unknown rather than guessing from the model name.
type RegistryEstimator struct {
	BaseURL string
	Client  *http.Client
}

func (e RegistryEstimator) Estimate(ctx context.Context, modelName string) (ModelEstimate, error) {
	unknown := ModelEstimate{
		EstimateSource:   EstimateSourceUnknown,
		CapabilitySource: CapabilitySourceUnknown,
	}
	base := strings.TrimRight(strings.TrimSpace(e.BaseURL), "/")
	if base == "" {
		base = "https://registry.ollama.ai"
	}
	repo, tag := splitModelTag(modelName)
	if repo == "" || tag == "" {
		return unknown, nil
	}
	if !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/v2/%s/manifests/%s", base, repo, tag), nil)
	if err != nil {
		return unknown, nil
	}
	req.Header.Set("Accept", "application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.manifest.v1+json")
	resp, err := client.Do(req)
	if err != nil {
		return unknown, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return unknown, nil
	}
	var manifest struct {
		Layers []struct {
			Digest string `json:"digest"`
			Size   int64  `json:"size"`
		} `json:"layers"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&manifest); err != nil || len(manifest.Layers) == 0 {
		return unknown, nil
	}
	var total int64
	layers := make([]LayerDigest, 0, len(manifest.Layers))
	for _, l := range manifest.Layers {
		if l.Size < 0 {
			return unknown, nil
		}
		total += l.Size
		layers = append(layers, LayerDigest{Digest: l.Digest, Size: l.Size})
	}
	return ModelEstimate{
		TotalBytes:       &total,
		Layers:           layers,
		EstimateSource:   EstimateSourceRegistry,
		CapabilitySource: CapabilitySourceUnknown,
	}, nil
}

func splitModelTag(raw string) (repo, tag string) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n?#") || strings.Contains(s, "..") {
		return "", ""
	}
	if idx := strings.LastIndex(s, ":"); idx > 0 {
		return s[:idx], s[idx+1:]
	}
	return s, "latest"
}

// ComputeDiskHeadroom returns the safety margin (at least 512 MiB or 10% of download).
func ComputeDiskHeadroom(downloadBytes int64) int64 {
	tenPct := downloadBytes / 10
	if tenPct > MinDiskHeadroomBytes {
		return tenPct
	}
	return MinDiskHeadroomBytes
}

// AssessDiskFit compares estimated download bytes + headroom against available free disk
// minus any active concurrent pull reservations on the same connector.
func AssessDiskFit(downloadBytes *int64, freeDiskBytes *int64, reservedBytes int64) (fit string, headroom int64, effectiveFree *int64) {
	if freeDiskBytes != nil {
		eff := *freeDiskBytes - reservedBytes
		if eff < 0 {
			eff = 0
		}
		effectiveFree = &eff
	}
	if downloadBytes == nil || effectiveFree == nil {
		return DiskFitUnknown, MinDiskHeadroomBytes, effectiveFree
	}
	headroom = ComputeDiskHeadroom(*downloadBytes)
	if *downloadBytes+headroom > *effectiveFree {
		return DiskFitTooLarge, headroom, effectiveFree
	}
	return DiskFitFits, headroom, effectiveFree
}

// AssessMemoryFit produces an advisory memory fit assessment using available RAM,
// VRAM, model size, and currently loaded models. It never treats download size as
// an exact VRAM requirement and always explains its reasoning and confidence.
func AssessMemoryFit(totalModelBytes *int64, hw *tunnel.HardwareSummary, running []tunnel.RunningModel) (fit, confidence, reason string) {
	if totalModelBytes == nil || *totalModelBytes <= 0 || hw == nil {
		return MemoryFitUnknown, "unknown", "Model size or connector memory telemetry is unavailable; memory fit cannot be assessed reliably."
	}
	// Model weights plus runtime overhead (KV cache, context length, parallelism)
	// typically exceed raw on-disk size; use an approximate 1.25x advisory band.
	advisoryNeed := (*totalModelBytes * 125) / 100
	var loadedVRAM int64
	for _, rm := range running {
		loadedVRAM += rm.SizeVRAM
	}

	if hw.VRAMAvailableBytes != nil && *hw.VRAMAvailableBytes > 0 {
		if advisoryNeed <= *hw.VRAMAvailableBytes {
			return MemoryFitLikelyFits, "medium", "Advisory estimate: model weights plus approximate runtime/KV overhead likely fit in currently available VRAM (actual demand varies with context length and parallelism)."
		}
		if hw.RAMAvailableBytes != nil && advisoryNeed <= (*hw.VRAMAvailableBytes+*hw.RAMAvailableBytes) {
			return MemoryFitMayOffloadOrSlow, "medium", "Advisory estimate: model likely exceeds available VRAM alone and may offload layers to system RAM, running slower depending on context length and currently loaded models."
		}
		if hw.RAMAvailableBytes != nil && advisoryNeed > (*hw.VRAMAvailableBytes+*hw.RAMAvailableBytes) {
			return MemoryFitLikelyTooLarge, "medium", fmt.Sprintf("Advisory estimate: model weights plus runtime overhead likely exceed combined available VRAM and system RAM (currently loaded VRAM: %d MiB).", loadedVRAM/(1024*1024))
		}
		return MemoryFitMayOffloadOrSlow, "low", "Advisory estimate: model likely exceeds available VRAM; system RAM is unknown so CPU offload viability is uncertain."
	}

	if hw.RAMAvailableBytes != nil && *hw.RAMAvailableBytes > 0 {
		if advisoryNeed <= *hw.RAMAvailableBytes {
			return MemoryFitMayOffloadOrSlow, "low", "Advisory estimate: VRAM telemetry is unavailable; model weights plus approximate runtime overhead likely fit in available system RAM (CPU execution may be slower)."
		}
		return MemoryFitLikelyTooLarge, "medium", "Advisory estimate: model weights plus approximate runtime overhead likely exceed available system RAM (and VRAM telemetry is unavailable)."
	}

	return MemoryFitUnknown, "unknown", "Connector RAM and VRAM availability are unknown; disk size alone does not determine whether the model can run."
}

// ParseShowCapabilities extracts verified capability labels strictly from Ollama's
// /api/show JSON payload without inferring anything from model name or size.
func ParseShowCapabilities(showJSON []byte) ([]string, string) {
	var parsed struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(showJSON, &parsed); err != nil || len(parsed.Capabilities) == 0 {
		return nil, CapabilitySourceUnknown
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(parsed.Capabilities))
	for _, raw := range parsed.Capabilities {
		c := strings.ToLower(strings.TrimSpace(raw))
		if c == "" {
			continue
		}
		// Normalize vision vs image_output explicitly: Ollama's "vision" means image input.
		if c == "vision" {
			c = "vision_input"
		}
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, CapabilitySourceUnknown
	}
	return out, CapabilitySourceLocalShow
}

// ParseShowContextLength extracts the model's context window (in tokens) from
// Ollama's /api/show JSON payload (`model_info.<arch>.context_length`).
func ParseShowContextLength(showJSON []byte) int {
	var parsed struct {
		ModelInfo map[string]any `json:"model_info"`
	}
	if err := json.Unmarshal(showJSON, &parsed); err != nil || len(parsed.ModelInfo) == 0 {
		return 0
	}
	best := 0
	for k, v := range parsed.ModelInfo {
		lk := strings.ToLower(k)
		if lk != "context_length" && !strings.HasSuffix(lk, ".context_length") {
			continue
		}
		var n int
		switch val := v.(type) {
		case float64:
			n = int(val)
		case int:
			n = val
		case json.Number:
			if parsedInt, err := val.Int64(); err == nil {
				n = int(parsedInt)
			}
		}
		if n > best {
			best = n
		}
	}
	return best
}

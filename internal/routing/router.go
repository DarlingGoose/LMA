package routing

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	ErrNoEligibleConnector = errors.New("no eligible connector available")
	ErrPinnedUnavailable   = errors.New("pinned connector unavailable")
	ErrFallbackDisallowed  = errors.New("fallback disallowed after output or side effect")
)

type ModelSnapshot struct {
	Name             string   `json:"name"`
	Digest           string   `json:"digest,omitempty"`
	Capabilities     []string `json:"capabilities,omitempty"`
	Loaded           bool     `json:"loaded"`
	SizeBytes        int64    `json:"size_bytes,omitempty"`
	ContextLength    int      `json:"context_length,omitempty"`
	MaxContextLength int      `json:"max_context_length,omitempty"`
	MeasuredTPS      float64  `json:"measured_tps,omitempty"`
}

type Candidate struct {
	ConnectorID           string                   `json:"connector_id"`
	DeviceName            string                   `json:"device_name"`
	OwnerUserID           string                   `json:"owner_user_id"`
	Permitted             bool                     `json:"permitted"`
	Connected             bool                     `json:"connected"`
	Healthy               bool                     `json:"healthy"`
	Draining              bool                     `json:"draining"`
	InferencePaused       bool                     `json:"inference_paused,omitempty"`
	ExternalGPUBusy       bool                     `json:"external_gpu_busy,omitempty"`
	ExternalGPUBusyReason string                   `json:"external_gpu_busy_reason,omitempty"`
	VRAMTotalBytes        int64                    `json:"vram_total_bytes,omitempty"`
	VRAMAvailableBytes    int64                    `json:"vram_available_bytes,omitempty"`
	StorageFreeBytes      int64                    `json:"storage_free_bytes,omitempty"`
	Capacity              int                      `json:"capacity"`
	ActiveCount           int                      `json:"active_count"`
	EstimatedWaitMs       int64                    `json:"estimated_wait_ms"`
	Models                map[string]ModelSnapshot `json:"models,omitempty"`
}

func (c Candidate) HasCapacity() bool {
	capVal := c.Capacity
	if capVal <= 0 {
		capVal = 1
	}
	return c.ActiveCount < capVal
}

func (c Candidate) HasModel(name string) (ModelSnapshot, bool) {
	if c.Models == nil {
		return ModelSnapshot{}, false
	}
	m, ok := c.Models[name]
	return m, ok
}

func (c Candidate) HasCapabilities(required []string, model ModelSnapshot) bool {
	if len(required) == 0 {
		return true
	}
	have := make(map[string]bool, len(model.Capabilities))
	for _, capName := range model.Capabilities {
		have[strings.ToLower(strings.TrimSpace(capName))] = true
	}
	for _, req := range required {
		r := strings.ToLower(strings.TrimSpace(req))
		if r == "" {
			continue
		}
		if !have[r] {
			return false
		}
	}
	return true
}

type RouteRequest struct {
	UserID               string   `json:"user_id"`
	ConnectorID          string   `json:"connector_id"` // "" or "auto" means Auto; explicit ID means pinned
	Model                string   `json:"model"`
	ExpectedDigest       string   `json:"expected_digest,omitempty"`
	RequiredCapabilities []string `json:"required_capabilities,omitempty"`
	PreferredConnectorID string   `json:"preferred_connector_id,omitempty"`
	PriorityOrder        []string `json:"priority_order,omitempty"`
	ExcludeConnectorIDs  []string `json:"exclude_connector_ids,omitempty"`
	AllowQueueOnBusy     bool     `json:"allow_queue_on_busy"`
}

type RejectedCandidate struct {
	ConnectorID string `json:"connector_id"`
	DeviceName  string `json:"device_name,omitempty"`
	Reason      string `json:"reason"`
}

type LoadedModelSuggestion struct {
	Model           string `json:"model"`
	ConnectorID     string `json:"connector_id"`
	DeviceName      string `json:"device_name"`
	EstimatedWaitMs int64  `json:"estimated_wait_ms"`
	Reason          string `json:"reason"`
}

type RouteDecision struct {
	Selected         *Candidate             `json:"selected,omitempty"`
	Mode             string                 `json:"mode"` // pinned | auto | preferred | fallback
	Model            string                 `json:"model"`
	Digest           string                 `json:"digest,omitempty"`
	Pinned           bool                   `json:"pinned"`
	Queued           bool                   `json:"queued"`
	Reason           string                 `json:"reason"`
	LoadedSuggestion *LoadedModelSuggestion `json:"loaded_suggestion,omitempty"`
	Rejected         []RejectedCandidate    `json:"rejected,omitempty"`
}

// CanFallback returns true strictly before any response token or side-effectful
// tool call has been emitted on the current turn.
func CanFallback(emittedOutput bool, executedSideEffects bool) bool {
	return !emittedOutput && !executedSideEffects
}

// SideEffectGuard tracks executed side-effectful tool calls for a turn so retries
// never duplicate an already-executed tool invocation.
type SideEffectGuard struct {
	executed map[string]bool
}

func NewSideEffectGuard() *SideEffectGuard {
	return &SideEffectGuard{executed: make(map[string]bool)}
}

func (g *SideEffectGuard) Record(key string) bool {
	if g.executed[key] {
		return false
	}
	g.executed[key] = true
	return true
}

func (g *SideEffectGuard) HasAny() bool {
	return len(g.executed) > 0
}

func (g *SideEffectGuard) Has(key string) bool {
	return g.executed[key]
}

// SelectRoute chooses an eligible connector according to explicit pin, preference,
// digest/capability compatibility, loaded-model residency, capacity, and estimated wait.
func SelectRoute(req RouteRequest, candidates []Candidate) (RouteDecision, error) {
	modelName := strings.TrimSpace(req.Model)
	if modelName == "" {
		return RouteDecision{Reason: "model is required"}, ErrNoEligibleConnector
	}

	excluded := make(map[string]bool, len(req.ExcludeConnectorIDs))
	for _, id := range req.ExcludeConnectorIDs {
		excluded[id] = true
	}

	connSpec := strings.TrimSpace(req.ConnectorID)
	isPinned := connSpec != "" && !strings.EqualFold(connSpec, "auto")

	if isPinned {
		return selectPinned(req, modelName, connSpec, candidates)
	}
	return selectAuto(req, modelName, excluded, candidates)
}

func selectPinned(req RouteRequest, modelName, pinnedID string, candidates []Candidate) (RouteDecision, error) {
	dec := RouteDecision{
		Mode:   "pinned",
		Model:  modelName,
		Pinned: true,
	}

	var target *Candidate
	for i := range candidates {
		if candidates[i].ConnectorID == pinnedID {
			c := candidates[i]
			target = &c
			break
		}
	}
	if target == nil || !target.Permitted {
		dec.Reason = fmt.Sprintf("pinned connector %s is not found or not permitted", pinnedID)
		dec.LoadedSuggestion = findLoadedSuggestion(modelName, 1<<30, candidates)
		return dec, fmt.Errorf("%w: %s", ErrPinnedUnavailable, dec.Reason)
	}
	if !target.Connected || !target.Healthy || target.Draining {
		dec.Reason = fmt.Sprintf("pinned connector %s (%s) is offline or draining", target.DeviceName, target.ConnectorID)
		dec.LoadedSuggestion = findLoadedSuggestion(modelName, 1<<30, candidates)
		return dec, fmt.Errorf("%w: %s", ErrPinnedUnavailable, dec.Reason)
	}
	if target.InferencePaused {
		dec.Reason = fmt.Sprintf("pinned connector %s (%s) is paused for inference (Gaming/DND mode)", target.DeviceName, target.ConnectorID)
		dec.LoadedSuggestion = findLoadedSuggestion(modelName, 1<<30, candidates)
		return dec, fmt.Errorf("%w: %s", ErrPinnedUnavailable, dec.Reason)
	}

	snap, hasModel := target.HasModel(modelName)
	if !hasModel {
		dec.Reason = fmt.Sprintf("pinned connector %s does not have model %s installed", target.DeviceName, modelName)
		dec.LoadedSuggestion = findLoadedSuggestion(modelName, 1<<30, candidates)
		return dec, fmt.Errorf("%w: %s", ErrPinnedUnavailable, dec.Reason)
	}
	if req.ExpectedDigest != "" && snap.Digest != "" && snap.Digest != req.ExpectedDigest {
		dec.Reason = fmt.Sprintf("pinned connector %s has a different digest for %s", target.DeviceName, modelName)
		return dec, fmt.Errorf("%w: %s", ErrPinnedUnavailable, dec.Reason)
	}
	if !target.HasCapabilities(req.RequiredCapabilities, snap) {
		dec.Reason = fmt.Sprintf("pinned connector %s model %s lacks required capabilities", target.DeviceName, modelName)
		return dec, fmt.Errorf("%w: %s", ErrPinnedUnavailable, dec.Reason)
	}

	dec.Selected = target
	dec.Digest = snap.Digest
	if !target.HasCapacity() {
		if req.AllowQueueOnBusy {
			dec.Queued = true
			dec.Reason = fmt.Sprintf("pinned connector %s is at capacity (%d/%d); request queued on pinned device", target.DeviceName, target.ActiveCount, target.Capacity)
			dec.LoadedSuggestion = findLoadedSuggestion(modelName, target.EstimatedWaitMs+1000, candidates)
			return dec, nil
		}
		dec.Reason = fmt.Sprintf("pinned connector %s is at capacity (%d/%d); explicit pin is not silently replaced", target.DeviceName, target.ActiveCount, target.Capacity)
		dec.Selected = nil
		dec.LoadedSuggestion = findLoadedSuggestion(modelName, target.EstimatedWaitMs+1000, candidates)
		return dec, fmt.Errorf("%w: %s", ErrPinnedUnavailable, dec.Reason)
	}

	dec.Reason = fmt.Sprintf("routed to user-pinned connector %s", target.DeviceName)
	if !snap.Loaded {
		dec.LoadedSuggestion = findLoadedSuggestion(modelName, target.EstimatedWaitMs+500, candidates)
	}
	return dec, nil
}

func selectAuto(req RouteRequest, modelName string, excluded map[string]bool, candidates []Candidate) (RouteDecision, error) {
	dec := RouteDecision{
		Mode:   "auto",
		Model:  modelName,
		Pinned: false,
	}

	// Determine reference digest: explicit ExpectedDigest, or preferred connector's digest if present.
	refDigest := strings.TrimSpace(req.ExpectedDigest)
	if refDigest == "" && req.PreferredConnectorID != "" {
		for _, c := range candidates {
			if c.ConnectorID == req.PreferredConnectorID && c.Permitted {
				if snap, ok := c.HasModel(modelName); ok && snap.Digest != "" {
					refDigest = snap.Digest
					break
				}
			}
		}
	}

	priorityRank := make(map[string]int, len(req.PriorityOrder))
	for i, id := range req.PriorityOrder {
		priorityRank[id] = i
	}

	type scored struct {
		cand   Candidate
		snap   ModelSnapshot
		isBusy bool
	}

	var available []scored
	var busyEligible []scored

	for _, c := range candidates {
		if excluded[c.ConnectorID] {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "excluded_after_failure"})
			continue
		}
		if !c.Permitted {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "forbidden"})
			continue
		}
		if !c.Connected || !c.Healthy || c.Draining {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "offline_or_draining"})
			continue
		}
		if c.InferencePaused {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "inference_paused"})
			continue
		}
		snap, hasModel := c.HasModel(modelName)
		if !hasModel {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "model_not_installed"})
			continue
		}
		if refDigest != "" && snap.Digest != "" && snap.Digest != refDigest {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "digest_mismatch"})
			continue
		}
		if !c.HasCapabilities(req.RequiredCapabilities, snap) {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "missing_capability"})
			continue
		}

		if c.HasCapacity() {
			available = append(available, scored{cand: c, snap: snap})
		} else {
			busyEligible = append(busyEligible, scored{cand: c, snap: snap, isBusy: true})
		}
	}

	rankFn := func(list []scored) {
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			// 0. Strongly prefer devices whose GPU is NOT busy with an external app (e.g. gaming).
			if a.cand.ExternalGPUBusy != b.cand.ExternalGPUBusy {
				return !a.cand.ExternalGPUBusy
			}
			// 1. Prefer already-loaded model when wait is not worse.
			if a.snap.Loaded != b.snap.Loaded && a.cand.EstimatedWaitMs <= b.cand.EstimatedWaitMs {
				return a.snap.Loaded
			}
			// 2. Shorter estimated wait.
			if a.cand.EstimatedWaitMs != b.cand.EstimatedWaitMs {
				return a.cand.EstimatedWaitMs < b.cand.EstimatedWaitMs
			}
			// 3. Measured tokens/sec (when both have measurements and one is >=15% faster).
			if a.snap.MeasuredTPS > 0 && b.snap.MeasuredTPS > 0 {
				if a.snap.MeasuredTPS >= b.snap.MeasuredTPS*1.15 {
					return true
				}
				if b.snap.MeasuredTPS >= a.snap.MeasuredTPS*1.15 {
					return false
				}
			}
			// 4. VRAM headroom fit for unloaded models (prefer device where model fits in free VRAM).
			if !a.snap.Loaded && !b.snap.Loaded && a.cand.VRAMAvailableBytes > 0 && b.cand.VRAMAvailableBytes > 0 {
				aFits := a.snap.SizeBytes > 0 && a.cand.VRAMAvailableBytes >= a.snap.SizeBytes
				bFits := b.snap.SizeBytes > 0 && b.cand.VRAMAvailableBytes >= b.snap.SizeBytes
				if aFits != bFits {
					return aFits
				}
				// If one has meaningfully more free VRAM (>=2 GiB more), prefer it when priorities don't differ.
				const vramTieDelta = int64(2 << 30)
				if a.cand.VRAMAvailableBytes >= b.cand.VRAMAvailableBytes+vramTieDelta {
					return true
				}
				if b.cand.VRAMAvailableBytes >= a.cand.VRAMAvailableBytes+vramTieDelta {
					return false
				}
			}
			// 5. Explicit priority order.
			ra, oka := priorityRank[a.cand.ConnectorID]
			rb, okb := priorityRank[b.cand.ConnectorID]
			if oka != okb {
				return oka
			}
			if oka && okb && ra != rb {
				return ra < rb
			}
			// 6. User preferred connector.
			pa := a.cand.ConnectorID == req.PreferredConnectorID
			pb := b.cand.ConnectorID == req.PreferredConnectorID
			if pa != pb {
				return pa
			}
			// 7. Owner's own connector before shared connectors.
			oa := a.cand.OwnerUserID == req.UserID
			ob := b.cand.OwnerUserID == req.UserID
			if oa != ob {
				return oa
			}
			// 8. Lower active load ratio.
			return a.cand.ActiveCount < b.cand.ActiveCount
		})
	}

	if len(available) > 0 {
		rankFn(available)
		best := available[0]
		chosen := best.cand
		dec.Selected = &chosen
		dec.Digest = best.snap.Digest
		if len(req.ExcludeConnectorIDs) > 0 {
			dec.Mode = "fallback"
			dec.Reason = fmt.Sprintf("fell back to available connector %s before any output", chosen.DeviceName)
		} else if chosen.ConnectorID == req.PreferredConnectorID {
			dec.Mode = "preferred"
			dec.Reason = fmt.Sprintf("routed to preferred connector %s", chosen.DeviceName)
		} else {
			dec.Mode = "auto"
			if best.snap.Loaded {
				dec.Reason = fmt.Sprintf("auto-selected %s (model already loaded, %d/%d active)", chosen.DeviceName, chosen.ActiveCount, chosen.Capacity)
			} else {
				dec.Reason = fmt.Sprintf("auto-selected available connector %s (%d/%d active)", chosen.DeviceName, chosen.ActiveCount, chosen.Capacity)
			}
		}
		if !best.snap.Loaded {
			dec.LoadedSuggestion = findLoadedSuggestion(modelName, chosen.EstimatedWaitMs+500, candidates)
		}
		return dec, nil
	}

	if len(busyEligible) > 0 && req.AllowQueueOnBusy {
		rankFn(busyEligible)
		best := busyEligible[0]
		chosen := best.cand
		dec.Selected = &chosen
		dec.Digest = best.snap.Digest
		dec.Queued = true
		dec.Reason = fmt.Sprintf("all eligible connectors at capacity; queued on %s (estimated wait %dms)", chosen.DeviceName, chosen.EstimatedWaitMs)
		dec.LoadedSuggestion = findLoadedSuggestion(modelName, chosen.EstimatedWaitMs+500, candidates)
		return dec, nil
	}

	dec.Reason = fmt.Sprintf("no live permitted connector has compatible model %s with spare capacity", modelName)
	dec.LoadedSuggestion = findLoadedSuggestion(modelName, 1<<30, candidates)
	return dec, fmt.Errorf("%w: %s", ErrNoEligibleConnector, dec.Reason)
}

func findLoadedSuggestion(requestedModel string, currentWaitMs int64, candidates []Candidate) *LoadedModelSuggestion {
	var best *LoadedModelSuggestion
	for _, c := range candidates {
		if !c.Permitted || !c.Connected || !c.Healthy || c.Draining || !c.HasCapacity() {
			continue
		}
		for _, m := range c.Models {
			if !m.Loaded || m.Name == requestedModel {
				continue
			}
			if c.EstimatedWaitMs >= currentWaitMs {
				continue
			}
			if best == nil || c.EstimatedWaitMs < best.EstimatedWaitMs {
				best = &LoadedModelSuggestion{
					Model:           m.Name,
					ConnectorID:     c.ConnectorID,
					DeviceName:      c.DeviceName,
					EstimatedWaitMs: c.EstimatedWaitMs,
					Reason:          fmt.Sprintf("%s is already loaded on %s with shorter expected wait", m.Name, c.DeviceName),
				}
			}
		}
	}
	return best
}

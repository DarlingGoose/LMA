package routing

import (
	"fmt"
	"sort"
	"strings"
)

// WorkloadRole identifies the model routing role for reliability and chat workflows.
type WorkloadRole string

const (
	WorkloadGeneration      WorkloadRole = "generation"
	WorkloadVerification    WorkloadRole = "verification"
	WorkloadClaimExtraction WorkloadRole = "claim_extraction"
	WorkloadRepair          WorkloadRole = "repair"
	WorkloadClassification  WorkloadRole = "classification"
)

// WorkloadRouteRequest asks SelectForWorkload to pick an authorized connector
// and model for a specific workload role using existing inventory, capabilities,
// residency, and queue constraints (without hardcoded parameter-count thresholds).
type WorkloadRouteRequest struct {
	Role                   WorkloadRole `json:"role"`
	OriginConnectorID      string       `json:"origin_connector_id,omitempty"`
	OriginModel            string       `json:"origin_model,omitempty"`
	PinnedConnectorID      string       `json:"pinned_connector_id,omitempty"`
	PinnedModel            string       `json:"pinned_model,omitempty"`
	AllowPinnedFallback    bool         `json:"allow_pinned_fallback,omitempty"`
	PreferredModel         string       `json:"preferred_model,omitempty"`
	PreferredConnectorID   string       `json:"preferred_connector_id,omitempty"`
	RequiredCapabilities   []string     `json:"required_capabilities,omitempty"`
	RequireIndependent     bool         `json:"require_independent,omitempty"`
	AllowSameModelFallback bool         `json:"allow_same_model_fallback,omitempty"`
	AllowCrossDevice       bool         `json:"allow_cross_device,omitempty"`
	AllowQueueOnBusy       bool         `json:"allow_queue_on_busy,omitempty"`
}

// WorkloadRouteDecision records the selected route or explicit fallback-unavailable
// outcome (never silently routing to an external cloud provider).
type WorkloadRouteDecision struct {
	Selected            *Candidate          `json:"selected,omitempty"`
	Model               string              `json:"model,omitempty"`
	Digest              string              `json:"digest,omitempty"`
	Family              string              `json:"family,omitempty"`
	Role                WorkloadRole        `json:"role"`
	Independent         bool                `json:"independent"`
	SameModelFallback   bool                `json:"same_model_fallback"`
	CrossDevice         bool                `json:"cross_device"`
	Queued              bool                `json:"queued"`
	FallbackUnavailable bool                `json:"fallback_unavailable,omitempty"`
	Reason              string              `json:"reason"`
	Rejected            []RejectedCandidate `json:"rejected,omitempty"`
}

// ModelFamily extracts a normalized base model family name (e.g. "llama3.1:8b" -> "llama3.1").
func ModelFamily(model string) string {
	s := strings.ToLower(strings.TrimSpace(model))
	if s == "" {
		return ""
	}
	if idx := strings.IndexByte(s, ':'); idx > 0 {
		s = s[:idx]
	}
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return s
}

// SelectForWorkload chooses an authorized connector and model for req.Role.
// Explicit connector/model pins stay pinned unless AllowPinnedFallback is true.
// Cross-device transfer requires explicit AllowCrossDevice opt-in.
// Independent verifier selection is explicitly distinguished from same-model fallback.
func SelectForWorkload(req WorkloadRouteRequest, candidates []Candidate) (WorkloadRouteDecision, error) {
	dec := WorkloadRouteDecision{
		Role: req.Role,
	}

	originFamily := ModelFamily(req.OriginModel)
	pinnedConn := strings.TrimSpace(req.PinnedConnectorID)
	if strings.EqualFold(pinnedConn, "auto") {
		pinnedConn = ""
	}
	pinnedModel := strings.TrimSpace(req.PinnedModel)

	type option struct {
		cand              Candidate
		snap              ModelSnapshot
		family            string
		independent       bool
		sameModelFallback bool
		crossDevice       bool
		queued            bool
		preferredModel    bool
		preferredConn     bool
	}

	var viable []option

	for _, c := range candidates {
		if !c.Permitted {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "not permitted"})
			continue
		}
		if !c.Connected {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "offline"})
			continue
		}
		if !c.Healthy {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "unhealthy"})
			continue
		}
		if c.Draining {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "draining"})
			continue
		}

		// Explicit connector pin stays pinned unless policy permits fallback.
		if pinnedConn != "" && !req.AllowPinnedFallback && c.ConnectorID != pinnedConn {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "pinned_connector_mismatch"})
			continue
		}

		crossDevice := req.OriginConnectorID != "" && c.ConnectorID != req.OriginConnectorID
		if crossDevice && !req.AllowCrossDevice {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "cross_device_transfer_denied"})
			continue
		}

		queued := false
		if !c.HasCapacity() {
			if !req.AllowQueueOnBusy {
				dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "at capacity"})
				continue
			}
			queued = true
		}

		if len(c.Models) == 0 {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "no permitted models"})
			continue
		}

		matchedAnyModel := false
		for _, snap := range c.Models {
			if pinnedModel != "" && !req.AllowPinnedFallback && !strings.EqualFold(snap.Name, pinnedModel) {
				continue
			}
			if !c.HasCapabilities(req.RequiredCapabilities, snap) {
				continue
			}

			fam := ModelFamily(snap.Name)
			independent := originFamily != "" && fam != "" && fam != originFamily
			sameFamily := originFamily != "" && fam == originFamily

			if req.RequireIndependent && !independent {
				continue
			}
			if sameFamily && req.Role == WorkloadVerification && !req.AllowSameModelFallback && !strings.EqualFold(snap.Name, req.PreferredModel) {
				continue
			}

			matchedAnyModel = true
			viable = append(viable, option{
				cand:              c,
				snap:              snap,
				family:            fam,
				independent:       independent,
				sameModelFallback: sameFamily && req.Role == WorkloadVerification,
				crossDevice:       crossDevice,
				queued:            queued,
				preferredModel:    req.PreferredModel != "" && strings.EqualFold(snap.Name, req.PreferredModel),
				preferredConn:     req.PreferredConnectorID != "" && c.ConnectorID == req.PreferredConnectorID,
			})
		}

		if !matchedAnyModel {
			dec.Rejected = append(dec.Rejected, RejectedCandidate{ConnectorID: c.ConnectorID, DeviceName: c.DeviceName, Reason: "no matching model for workload role"})
		}
	}

	if len(viable) == 0 {
		dec.FallbackUnavailable = true
		if pinnedConn != "" && !req.AllowPinnedFallback {
			dec.Reason = fmt.Sprintf("pinned connector %s unavailable for role %s", pinnedConn, req.Role)
			return dec, ErrPinnedUnavailable
		}
		dec.Reason = fmt.Sprintf("no eligible authorized candidate available for role %s", req.Role)
		return dec, ErrNoEligibleConnector
	}

	sort.SliceStable(viable, func(i, j int) bool {
		a, b := viable[i], viable[j]
		if a.preferredModel != b.preferredModel {
			return a.preferredModel
		}
		if req.Role == WorkloadVerification && a.independent != b.independent {
			return a.independent
		}
		if a.preferredConn != b.preferredConn {
			return a.preferredConn
		}
		if a.queued != b.queued {
			return !a.queued
		}
		if a.snap.Loaded != b.snap.Loaded {
			return a.snap.Loaded
		}
		if a.cand.EstimatedWaitMs != b.cand.EstimatedWaitMs {
			return a.cand.EstimatedWaitMs < b.cand.EstimatedWaitMs
		}
		if a.cand.ConnectorID != b.cand.ConnectorID {
			return a.cand.ConnectorID < b.cand.ConnectorID
		}
		return a.snap.Name < b.snap.Name
	})

	chosen := viable[0]
	selected := chosen.cand
	dec.Selected = &selected
	dec.Model = chosen.snap.Name
	dec.Digest = chosen.snap.Digest
	dec.Family = chosen.family
	dec.Independent = chosen.independent
	dec.SameModelFallback = chosen.sameModelFallback
	dec.CrossDevice = chosen.crossDevice
	dec.Queued = chosen.queued
	switch {
	case chosen.preferredModel:
		dec.Reason = "matched explicit preferred model"
	case chosen.independent:
		dec.Reason = "selected independent model family"
	case chosen.sameModelFallback:
		dec.Reason = "same-model fallback permitted by policy"
	case chosen.snap.Loaded:
		dec.Reason = "selected resident loaded model"
	default:
		dec.Reason = "selected authorized candidate"
	}
	return dec, nil
}

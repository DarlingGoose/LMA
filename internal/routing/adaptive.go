package routing

import (
	"sort"
	"strings"
	"time"
)

// EvalSummary carries aggregated, privacy-safe evaluation metrics for a specific
// model digest, role, and dataset version.
type EvalSummary struct {
	Model               string       `json:"model"`
	Digest              string       `json:"digest"`
	Role                WorkloadRole `json:"role"`
	DatasetVersion      string       `json:"dataset_version"`
	SampleCount         int          `json:"sample_count"`
	FalseAcceptRate     float64      `json:"false_accept_rate"`
	FirstPassAcceptRate float64      `json:"first_pass_accept_rate"`
	AvgLatencyMS        float64      `json:"avg_latency_ms"`
	MeasuredAt          time.Time    `json:"measured_at"`
}

// AdaptiveRoutingPolicy gates when evaluation metrics may influence candidate
// ranking. Insufficient samples, stale measurements, or mismatched model digests
// are ignored so routing falls back cleanly to SelectForWorkload.
type AdaptiveRoutingPolicy struct {
	MinSamples             int
	MaxAge                 time.Duration
	ExpectedDatasetVersion string
	MaxFalseAcceptRate     float64 // 0 disables ceiling
}

// DefaultAdaptiveRoutingPolicy returns conservative thresholds to prevent overfitting.
func DefaultAdaptiveRoutingPolicy() AdaptiveRoutingPolicy {
	return AdaptiveRoutingPolicy{
		MinSamples:             20,
		MaxAge:                 14 * 24 * time.Hour,
		ExpectedDatasetVersion: "eval-v1",
		MaxFalseAcceptRate:     0.15,
	}
}

// SelectForWorkloadAdaptive optionally uses fresh, sufficiently sampled,
// digest-matched evaluation metrics to prefer higher-reliability models among
// already-eligible authorized candidates. When no qualifying evaluation exists,
// it falls back directly to SelectForWorkload.
func SelectForWorkloadAdaptive(
	req WorkloadRouteRequest,
	candidates []Candidate,
	evals []EvalSummary,
	adaptive AdaptiveRoutingPolicy,
	now time.Time,
) (WorkloadRouteDecision, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if adaptive.MinSamples <= 0 {
		adaptive.MinSamples = DefaultAdaptiveRoutingPolicy().MinSamples
	}
	if adaptive.MaxAge <= 0 {
		adaptive.MaxAge = DefaultAdaptiveRoutingPolicy().MaxAge
	}

	// Index fresh, sufficiently sampled, dataset-matched evaluations by model+digest.
	validEvals := make(map[string]EvalSummary)
	for _, ev := range evals {
		if ev.SampleCount < adaptive.MinSamples {
			continue
		}
		if adaptive.ExpectedDatasetVersion != "" && ev.DatasetVersion != adaptive.ExpectedDatasetVersion {
			continue
		}
		if ev.Role != "" && req.Role != "" && ev.Role != req.Role {
			continue
		}
		if ev.MeasuredAt.IsZero() || now.Sub(ev.MeasuredAt) > adaptive.MaxAge {
			continue
		}
		if adaptive.MaxFalseAcceptRate > 0 && ev.FalseAcceptRate > adaptive.MaxFalseAcceptRate {
			continue
		}
		key := evalKey(ev.Model, ev.Digest)
		if existing, ok := validEvals[key]; !ok || ev.MeasuredAt.After(existing.MeasuredAt) {
			validEvals[key] = ev
		}
	}

	if len(validEvals) == 0 || req.PreferredModel != "" || (req.PinnedModel != "" && !req.AllowPinnedFallback) {
		return SelectForWorkload(req, candidates)
	}

	// Score eligible models using SelectForWorkload's exact authorization/pin/privacy rules,
	// ranking digest-matched evaluated models by lowest FalseAcceptRate then highest FirstPassAcceptRate.
	type scoredModel struct {
		model string
		eval  EvalSummary
	}
	var ranked []scoredModel
	seen := make(map[string]bool)
	for _, c := range candidates {
		if !c.Permitted || !c.Connected || !c.Healthy || c.Draining {
			continue
		}
		if req.OriginConnectorID != "" && c.ConnectorID != req.OriginConnectorID && !req.AllowCrossDevice {
			continue
		}
		for _, snap := range c.Models {
			ev, ok := validEvals[evalKey(snap.Name, snap.Digest)]
			if !ok {
				continue
			}
			// Model digest must match the installed snapshot digest when both are present.
			if snap.Digest != "" && ev.Digest != "" && snap.Digest != ev.Digest {
				continue
			}
			if seen[snap.Name] {
				continue
			}
			seen[snap.Name] = true
			ranked = append(ranked, scoredModel{model: snap.Name, eval: ev})
		}
	}

	if len(ranked) == 0 {
		return SelectForWorkload(req, candidates)
	}

	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i].eval, ranked[j].eval
		if a.FalseAcceptRate != b.FalseAcceptRate {
			return a.FalseAcceptRate < b.FalseAcceptRate
		}
		if a.FirstPassAcceptRate != b.FirstPassAcceptRate {
			return a.FirstPassAcceptRate > b.FirstPassAcceptRate
		}
		if a.AvgLatencyMS != b.AvgLatencyMS {
			return a.AvgLatencyMS < b.AvgLatencyMS
		}
		return ranked[i].model < ranked[j].model
	})

	for _, pick := range ranked {
		tryReq := req
		tryReq.PreferredModel = pick.model
		dec, err := SelectForWorkload(tryReq, candidates)
		if err == nil && dec.Selected != nil && strings.EqualFold(dec.Model, pick.model) {
			dec.Reason = "selected via fresh digest-matched evaluation metrics"
			return dec, nil
		}
	}

	return SelectForWorkload(req, candidates)
}

func evalKey(model, digest string) string {
	return strings.ToLower(strings.TrimSpace(model)) + "|" + strings.TrimSpace(digest)
}

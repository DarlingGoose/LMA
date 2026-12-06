package routing

import (
	"testing"
	"time"
)

func TestSelectForWorkloadAdaptiveFreshnessDigestAndFallback(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	candidates := []Candidate{
		{
			ConnectorID: "conn-1",
			Permitted:   true,
			Connected:   true,
			Healthy:     true,
			Capacity:    2,
			Models: map[string]ModelSnapshot{
				"model-a:8b":  {Name: "model-a:8b", Digest: "sha256:aaa", Loaded: true},
				"model-b:14b": {Name: "model-b:14b", Digest: "sha256:bbb", Loaded: false},
			},
		},
	}

	req := WorkloadRouteRequest{
		Role:              WorkloadVerification,
		OriginConnectorID: "conn-1",
		OriginModel:       "origin:7b",
	}

	t.Run("fresh digest-matched eval prefers lower false-accept model over loaded default", func(t *testing.T) {
		evals := []EvalSummary{
			{Model: "model-a:8b", Digest: "sha256:aaa", Role: WorkloadVerification, DatasetVersion: "eval-v1", SampleCount: 30, FalseAcceptRate: 0.12, FirstPassAcceptRate: 0.80, MeasuredAt: now.Add(-24 * time.Hour)},
			{Model: "model-b:14b", Digest: "sha256:bbb", Role: WorkloadVerification, DatasetVersion: "eval-v1", SampleCount: 30, FalseAcceptRate: 0.02, FirstPassAcceptRate: 0.92, MeasuredAt: now.Add(-24 * time.Hour)},
		}
		dec, err := SelectForWorkloadAdaptive(req, candidates, evals, DefaultAdaptiveRoutingPolicy(), now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dec.Model != "model-b:14b" {
			t.Fatalf("expected eval-preferred model-b:14b, got %q (reason=%q)", dec.Model, dec.Reason)
		}
	})

	t.Run("mismatched digest invalidates eval and falls back to resident SelectForWorkload", func(t *testing.T) {
		staleDigest := []EvalSummary{
			{Model: "model-b:14b", Digest: "sha256:OLD_DIGEST", Role: WorkloadVerification, DatasetVersion: "eval-v1", SampleCount: 50, FalseAcceptRate: 0.01, MeasuredAt: now.Add(-1 * time.Hour)},
		}
		dec, err := SelectForWorkloadAdaptive(req, candidates, staleDigest, DefaultAdaptiveRoutingPolicy(), now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Falls back to SelectForWorkload, which prefers loaded model-a:8b.
		if dec.Model != "model-a:8b" {
			t.Fatalf("expected fallback to loaded model-a:8b when digest mismatched, got %q", dec.Model)
		}
	})

	t.Run("insufficient samples or stale measurement falls back cleanly", func(t *testing.T) {
		notEnough := []EvalSummary{
			{Model: "model-b:14b", Digest: "sha256:bbb", Role: WorkloadVerification, DatasetVersion: "eval-v1", SampleCount: 5, FalseAcceptRate: 0.0, MeasuredAt: now.Add(-1 * time.Hour)},
			{Model: "model-b:14b", Digest: "sha256:bbb", Role: WorkloadVerification, DatasetVersion: "eval-v1", SampleCount: 50, FalseAcceptRate: 0.0, MeasuredAt: now.Add(-30 * 24 * time.Hour)},
		}
		dec, err := SelectForWorkloadAdaptive(req, candidates, notEnough, DefaultAdaptiveRoutingPolicy(), now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dec.Model != "model-a:8b" {
			t.Fatalf("expected fallback to loaded model-a:8b, got %q", dec.Model)
		}
	})

	t.Run("cross-device restriction is never bypassed by eval metrics", func(t *testing.T) {
		withRemote := append(candidates, Candidate{
			ConnectorID: "conn-remote",
			Permitted:   true,
			Connected:   true,
			Healthy:     true,
			Capacity:    2,
			Models:      map[string]ModelSnapshot{"model-remote:32b": {Name: "model-remote:32b", Digest: "sha256:rrr", Loaded: true}},
		})
		evals := []EvalSummary{
			{Model: "model-remote:32b", Digest: "sha256:rrr", Role: WorkloadVerification, DatasetVersion: "eval-v1", SampleCount: 100, FalseAcceptRate: 0.0, MeasuredAt: now.Add(-1 * time.Hour)},
		}
		dec, err := SelectForWorkloadAdaptive(req, withRemote, evals, DefaultAdaptiveRoutingPolicy(), now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dec.Selected.ConnectorID != "conn-1" || dec.CrossDevice {
			t.Fatalf("cross-device restriction must not be bypassed by eval metrics: %+v", dec)
		}
	})
}

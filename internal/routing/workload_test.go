package routing

import (
	"errors"
	"testing"
)

func TestSelectForWorkloadRolesIndependencePinsAndCrossDevice(t *testing.T) {
	candidates := []Candidate{
		{
			ConnectorID: "conn-local",
			DeviceName:  "GPU-A",
			Permitted:   true,
			Connected:   true,
			Healthy:     true,
			Capacity:    2,
			ActiveCount: 0,
			Models: map[string]ModelSnapshot{
				"llama3.1:8b": {Name: "llama3.1:8b", Loaded: true},
				"qwen2.5:14b": {Name: "qwen2.5:14b", Loaded: false},
			},
		},
		{
			ConnectorID: "conn-remote",
			DeviceName:  "GPU-B",
			Permitted:   true,
			Connected:   true,
			Healthy:     true,
			Capacity:    2,
			ActiveCount: 0,
			Models: map[string]ModelSnapshot{
				"mistral:7b": {Name: "mistral:7b", Loaded: true},
			},
		},
	}

	t.Run("verification prefers independent family on same device when cross-device disabled", func(t *testing.T) {
		dec, err := SelectForWorkload(WorkloadRouteRequest{
			Role:              WorkloadVerification,
			OriginConnectorID: "conn-local",
			OriginModel:       "llama3.1:8b",
			AllowCrossDevice:  false,
		}, candidates)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dec.Selected.ConnectorID != "conn-local" || dec.Model != "qwen2.5:14b" {
			t.Fatalf("got %s/%s, want conn-local/qwen2.5:14b", dec.Selected.ConnectorID, dec.Model)
		}
		if !dec.Independent || dec.SameModelFallback || dec.CrossDevice {
			t.Fatalf("unexpected flags: independent=%v sameModel=%v crossDevice=%v", dec.Independent, dec.SameModelFallback, dec.CrossDevice)
		}
	})

	t.Run("same-model fallback is distinguishable from independent verifier", func(t *testing.T) {
		onlySame := []Candidate{{
			ConnectorID: "conn-local",
			Permitted:   true,
			Connected:   true,
			Healthy:     true,
			Capacity:    1,
			Models: map[string]ModelSnapshot{
				"llama3.1:8b": {Name: "llama3.1:8b", Loaded: true},
			},
		}}

		// Without AllowSameModelFallback -> fallback unavailable.
		decUnavail, err := SelectForWorkload(WorkloadRouteRequest{
			Role:                   WorkloadVerification,
			OriginConnectorID:      "conn-local",
			OriginModel:            "llama3.1:8b",
			AllowSameModelFallback: false,
		}, onlySame)
		if !errors.Is(err, ErrNoEligibleConnector) || !decUnavail.FallbackUnavailable {
			t.Fatalf("expected FallbackUnavailable, got dec=%+v err=%v", decUnavail, err)
		}

		// With AllowSameModelFallback -> succeeds with SameModelFallback=true, Independent=false.
		decFallback, err := SelectForWorkload(WorkloadRouteRequest{
			Role:                   WorkloadVerification,
			OriginConnectorID:      "conn-local",
			OriginModel:            "llama3.1:8b",
			AllowSameModelFallback: true,
		}, onlySame)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if decFallback.Independent || !decFallback.SameModelFallback {
			t.Fatalf("expected SameModelFallback=true Independent=false, got %+v", decFallback)
		}
	})

	t.Run("cross-device opt-in permits remote loaded independent model", func(t *testing.T) {
		dec, err := SelectForWorkload(WorkloadRouteRequest{
			Role:              WorkloadVerification,
			OriginConnectorID: "conn-local",
			OriginModel:       "llama3.1:8b",
			AllowCrossDevice:  true,
		}, candidates)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// conn-remote has mistral:7b already Loaded=true, so residency ranks it ahead of unloaded qwen2.5:14b.
		if dec.Selected.ConnectorID != "conn-remote" || dec.Model != "mistral:7b" || !dec.CrossDevice || !dec.Independent {
			t.Fatalf("expected conn-remote/mistral:7b cross-device independent, got %+v", dec)
		}
	})

	t.Run("explicit connector pin stays pinned unless fallback permitted", func(t *testing.T) {
		offlinePinned := []Candidate{
			{
				ConnectorID: "conn-pinned",
				Permitted:   true,
				Connected:   false,
				Healthy:     false,
				Models:      map[string]ModelSnapshot{"qwen2.5:14b": {Name: "qwen2.5:14b"}},
			},
			candidates[0],
		}
		dec, err := SelectForWorkload(WorkloadRouteRequest{
			Role:                WorkloadRepair,
			PinnedConnectorID:   "conn-pinned",
			AllowPinnedFallback: false,
			AllowCrossDevice:    true,
		}, offlinePinned)
		if !errors.Is(err, ErrPinnedUnavailable) || !dec.FallbackUnavailable {
			t.Fatalf("expected ErrPinnedUnavailable, got dec=%+v err=%v", dec, err)
		}
	})

	t.Run("revoked permission excludes candidate", func(t *testing.T) {
		revoked := []Candidate{{
			ConnectorID: "conn-local",
			Permitted:   false,
			Connected:   true,
			Healthy:     true,
			Models:      map[string]ModelSnapshot{"qwen2.5:14b": {Name: "qwen2.5:14b"}},
		}}
		dec, err := SelectForWorkload(WorkloadRouteRequest{
			Role: WorkloadRepair,
		}, revoked)
		if !errors.Is(err, ErrNoEligibleConnector) || !dec.FallbackUnavailable {
			t.Fatalf("expected revoked candidate rejected with FallbackUnavailable, got dec=%+v err=%v", dec, err)
		}
	})
}

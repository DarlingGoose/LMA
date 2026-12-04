package shares

import (
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
)

func TestEvaluateAccessModelAllowlistAppDelegationAndWindows(t *testing.T) {
	now := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC) // 10:00 America/New_York
	rec := ShareRecord{
		ID:              "share-1",
		OwnerUserID:     "alice",
		ConnectorID:     "conn-x",
		RecipientUserID: "bob",
		Status:          StatusActive,
		Capabilities: map[string]CapabilityGrant{
			string(authz.ModelUse): {Enabled: true, AllowAppUse: false},
			string(authz.MCPCall):  {Enabled: true, AllowAppUse: true},
		},
		ModelAllowlist:      []string{"llama3:latest"},
		ToolAllowlist:       []string{"calc/sum"},
		Timezone:            "America/New_York",
		DailyWindowStart:    "09:00",
		DailyWindowEnd:      "17:00",
		DailyRuntimeMinutes: 10,
		MaxConcurrency:      2,
		CreatedAt:           now.Add(-24 * time.Hour),
	}

	// 1. Permitted model inside daily window -> allowed with remaining allowance.
	dec := EvaluateAccess(now, rec, DailyUsage{ActiveSeconds: 120, ActiveRequests: 0}, AccessRequest{
		Action: authz.ModelUse,
		Model:  "llama3:latest",
	})
	if !dec.Allowed || dec.RemainingSeconds == nil || *dec.RemainingSeconds != 480 {
		t.Fatalf("expected allowed with 480s remaining, got %+v", dec)
	}

	// 2. Unlisted model -> denied.
	dec = EvaluateAccess(now, rec, DailyUsage{}, AccessRequest{
		Action: authz.ModelUse,
		Model:  "qwen2.5:7b",
	})
	if dec.Allowed {
		t.Fatal("expected unlisted model to be denied")
	}

	// 3. Empty model allowlist without allow_all_models_confirmed -> denied.
	emptyModels := rec
	emptyModels.ModelAllowlist = nil
	dec = EvaluateAccess(now, emptyModels, DailyUsage{}, AccessRequest{
		Action: authz.ModelUse,
		Model:  "llama3:latest",
	})
	if dec.Allowed {
		t.Fatal("empty model allowlist must grant no models")
	}

	// 4. App delegation denied for model.use (allow_app_use=false), allowed for mcp.call (allow_app_use=true).
	dec = EvaluateAccess(now, rec, DailyUsage{}, AccessRequest{
		Action: authz.ModelUse,
		Model:  "llama3:latest",
		ViaApp: true,
	})
	if dec.Allowed {
		t.Fatal("expected viaApp=true to be denied when allow_app_use=false")
	}
	dec = EvaluateAccess(now, rec, DailyUsage{}, AccessRequest{
		Action: authz.MCPCall,
		Tool:   "calc/sum",
		ViaApp: true,
	})
	if !dec.Allowed {
		t.Fatalf("expected viaApp=true mcp.call calc/sum to be allowed, got %+v", dec)
	}

	// 5. Outside daily window (23:00 UTC = 18:00 America/New_York) -> denied with next window.
	closedTime := time.Date(2026, 12, 4, 23, 0, 0, 0, time.UTC)
	dec = EvaluateAccess(closedTime, rec, DailyUsage{}, AccessRequest{
		Action: authz.ModelUse,
		Model:  "llama3:latest",
	})
	if dec.Allowed || dec.NextAvailableWindow == "" {
		t.Fatalf("expected closed window denial with NextAvailableWindow, got %+v", dec)
	}

	// 6. Exhausted daily runtime allowance -> denied.
	dec = EvaluateAccess(now, rec, DailyUsage{ActiveSeconds: 600}, AccessRequest{
		Action: authz.ModelUse,
		Model:  "llama3:latest",
	})
	if dec.Allowed {
		t.Fatal("expected exhausted daily runtime allowance to deny request")
	}

	// 7. Max lifespan expired -> denied.
	shortLife := rec
	shortLife.MaxLifespanDays = 1
	shortLife.CreatedAt = now.Add(-25 * time.Hour)
	dec = EvaluateAccess(now, shortLife, DailyUsage{}, AccessRequest{
		Action: authz.ModelUse,
		Model:  "llama3:latest",
	})
	if dec.Allowed {
		t.Fatal("expected expired max lifespan to deny request")
	}
}

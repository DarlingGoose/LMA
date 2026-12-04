package itemshares

import (
	"testing"
	"time"
)

func TestItemShareValidationAndExactItemEnforcement(t *testing.T) {
	// Empty item_ids must be rejected (no wildcard/future-item shares).
	bad := ItemShare{
		OwnerUserID:     "alice",
		RecipientUserID: "bob",
		ProjectID:       "proj-1",
		ItemKind:        KindConversation,
		ItemIDs:         nil,
	}
	if err := validateItemShare(&bad); err == nil {
		t.Fatal("expected empty item_ids to fail validation")
	}

	// Self-share must be rejected.
	self := ItemShare{
		OwnerUserID:     "alice",
		RecipientUserID: "alice",
		ProjectID:       "proj-1",
		ItemKind:        KindConversation,
		ItemIDs:         []string{"conv-1"},
	}
	if err := validateItemShare(&self); err == nil {
		t.Fatal("expected self-share to fail validation")
	}

	// Valid share defaults to live, no reshare, no app access.
	now := time.Now().UTC()
	end := now.Add(1 * time.Hour)
	good := ItemShare{
		OwnerUserID:     "alice",
		RecipientUserID: "bob",
		ProjectID:       "proj-1",
		ItemKind:        KindMemory,
		ItemIDs:         []string{"mem-1", "mem-2"},
		CanViewMemory:   true,
		CanRecallMemory: false,
		AllowReshare:    true, // forced false by validation
		AllowAppUse:     true, // forced false by validation
		Status:          StatusActive,
		AccessEndAt:     &end,
	}
	if err := validateItemShare(&good); err != nil {
		t.Fatal(err)
	}
	if good.AllowReshare || good.AllowAppUse {
		t.Fatal("default item share must disable reshare and app access")
	}
	if !good.ContainsItem("mem-1") || good.ContainsItem("mem-3") {
		t.Fatal("exact item_id matching failed")
	}
	if ok, _ := good.IsActiveAt(now); !ok {
		t.Fatal("expected share active before end time")
	}
	if ok, _ := good.IsActiveAt(end.Add(time.Minute)); ok {
		t.Fatal("expected expired share to be inactive")
	}
}

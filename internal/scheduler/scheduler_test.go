package scheduler

import (
	"testing"
	"time"
)

func TestPriorityAgingResidentPreferenceAndIdleOwnerReservation(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	pol := QueuePolicy{
		ConnectorID:         "c1",
		OwnerUserID:         "owner",
		MaxActive:           2,
		MaxQueued:           10,
		OwnerReservedSlots:  1,
		OwnerPriority:       90,
		FriendPriority:      50,
		AppPriority:         30,
		AgingPointsPerSec:   2,
		ResidentBonusPoints: 15,
	}

	// 1. Idle reserved owner slot is available to friend when NO owner work is waiting.
	friendItem := QueueItem{ID: "f1", PrincipalKind: "browser", PrincipalUserID: "bob", Model: "m1", BasePriority: 50, EnqueuedAt: now}
	winner := SelectNextCandidate(now, pol, 1, []QueueItem{friendItem}, nil)
	if winner == nil || winner.ID != "f1" {
		t.Fatalf("idle owner reserved slot should be usable by friend when no owner waits, got %+v", winner)
	}

	// 2. When owner IS waiting and only 1 slot remains (<= OwnerReservedSlots), owner wins!
	ownerItem := QueueItem{ID: "o1", PrincipalKind: "browser", PrincipalUserID: "owner", Model: "m1", BasePriority: 90, EnqueuedAt: now}
	winner = SelectNextCandidate(now, pol, 1, []QueueItem{friendItem, ownerItem}, nil)
	if winner == nil || winner.ID != "o1" {
		t.Fatalf("expected owner to win reserved slot, got %+v", winner)
	}

	// 3. Aging prevents starvation: an app waiting 40s (30 + 40*2 = 110) overtakes a fresh owner request (90) when capacity is unreserved.
	polNoReserve := pol
	polNoReserve.OwnerReservedSlots = 0
	oldApp := QueueItem{ID: "a1", PrincipalKind: "app", PrincipalUserID: "bob", Model: "m2", BasePriority: 30, EnqueuedAt: now.Add(-40 * time.Second)}
	winner = SelectNextCandidate(now, polNoReserve, 0, []QueueItem{ownerItem, oldApp}, nil)
	if winner == nil || winner.ID != "a1" {
		t.Fatalf("expected aged app item to prevent starvation, got %+v", winner)
	}

	// 4. Resident model bonus prefers already-loaded model among equal-priority requests without breaking fairness.
	coldReq := QueueItem{ID: "c-cold", PrincipalKind: "browser", PrincipalUserID: "bob", Model: "cold-model", BasePriority: 50, EnqueuedAt: now.Add(-2 * time.Second)}
	warmReq := QueueItem{ID: "c-warm", PrincipalKind: "browser", PrincipalUserID: "carol", Model: "warm-model", BasePriority: 50, EnqueuedAt: now}
	winner = SelectNextCandidate(now, polNoReserve, 0, []QueueItem{coldReq, warmReq}, map[string]bool{"warm-model": true})
	if winner == nil || winner.ID != "c-warm" {
		t.Fatalf("expected resident warm-model request to be preferred, got %+v", winner)
	}
}

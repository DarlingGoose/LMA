package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/scheduler"
)

func TestSharedCapacityQueueTwoPodStrictLimitCrashRecoveryAndCancel(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("q", 48)
	peerSecret := strings.Repeat("v", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "sched-pod-a", sessionSecret, peerSecret, 60)
	podB, urlB := startMCPRegistryPod(t, dsn, "sched-pod-b", sessionSecret, peerSecret, 60)

	_, aliceConnID, _, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_sched", "AliceSchedPass!2026")
	_, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_sched", "BobSchedPass!2026")

	var aliceID, bobID string
	_ = podA.DB.QueryRowContext(context.Background(), `SELECT id FROM users WHERE username='alice_sched'`).Scan(&aliceID)
	_ = podA.DB.QueryRowContext(context.Background(), `SELECT id FROM users WHERE username='bob_sched'`).Scan(&bobID)
	_, err := podA.DB.ExecContext(context.Background(),
		`INSERT INTO lma_connectors (id, owner_user_id, device_name, protocol_version, generation, connected, draining, healthy, owner_pod_id, owner_peer_url, capacity, active_count, capabilities_json, tasks_json, updated_at)
		 VALUES (?,?, 'alice-sched-rig', 1, 1, 1, 0, 1, 'sched-pod-a', 'http://127.0.0.1:1', 4, 0, '{}', '[]', NOW(6))`,
		aliceConnID, aliceID,
	)
	if err != nil {
		t.Fatal(err)
	}

	httpClient := &http.Client{Timeout: 10 * time.Second}
	doJSON := func(method, target string, cookies []*http.Cookie, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, target, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	// 1. Owner sets max_active=1, max_queued=3 on Pod A; Bob cannot modify policy on Pod B (403).
	status, body := doJSON(http.MethodPut, urlA+"/v1/connectors/"+aliceConnID+"/queue/policy", aliceCookies, map[string]any{
		"max_active":            1,
		"max_queued":            3,
		"owner_reserved_slots":  0,
		"owner_priority":        90,
		"friend_priority":       50,
		"app_priority":          30,
		"aging_points_per_sec":  2,
		"resident_bonus_points": 15,
		"keep_alive":            "5m",
	})
	if status != http.StatusOK {
		t.Fatalf("save queue policy status=%d body=%s", status, string(body))
	}
	status, _ = doJSON(http.MethodPut, urlB+"/v1/connectors/"+aliceConnID+"/queue/policy", bobCookies, map[string]any{"max_active": 10})
	if status != http.StatusForbidden {
		t.Fatalf("bob updating queue policy expected 403, got %d", status)
	}

	pol, err := podA.Scheduler.Store.GetPolicy(context.Background(), aliceConnID, aliceID, 4)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Enqueue 3 items (owner, friend, app) across Pod A and Pod B; 4th item returns ErrCapacityFull!
	ctx := context.Background()
	_, err = podA.Scheduler.Store.Enqueue(ctx, scheduler.QueueItem{
		ConnectorID: aliceConnID, ConnectorGeneration: 1, OwnerUserID: aliceID,
		PrincipalKind: "browser", PrincipalUserID: aliceID, Model: "llama3:latest", ExactModel: true, BasePriority: 90,
	}, pol)
	if err != nil {
		t.Fatal(err)
	}
	friendItem, err := podB.Scheduler.Store.Enqueue(ctx, scheduler.QueueItem{
		ConnectorID: aliceConnID, ConnectorGeneration: 1, OwnerUserID: aliceID,
		PrincipalKind: "browser", PrincipalUserID: bobID, Model: "llama3:latest", ExactModel: true, BasePriority: 50,
	}, pol)
	if err != nil {
		t.Fatal(err)
	}
	_, err = podB.Scheduler.Store.Enqueue(ctx, scheduler.QueueItem{
		ConnectorID: aliceConnID, ConnectorGeneration: 1, OwnerUserID: aliceID,
		PrincipalKind: "app", PrincipalUserID: bobID, AppID: "app-1", Model: "llama3:latest", ExactModel: true, BasePriority: 30,
	}, pol)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := podA.Scheduler.Store.Enqueue(ctx, scheduler.QueueItem{
		ConnectorID: aliceConnID, ConnectorGeneration: 1, OwnerUserID: aliceID,
		PrincipalKind: "app", PrincipalUserID: bobID, Model: "llama3:latest", BasePriority: 30,
	}, pol); !errors.Is(err, scheduler.ErrCapacityFull) {
		t.Fatalf("4th queued item expected ErrCapacityFull, got %v", err)
	}

	// 3. Race Pod A and Pod B concurrently calling TryClaimNext with max_active=1 -> EXACTLY ONE succeeds (the owner)!
	var claimed atomic.Int32
	var claimedByOwner atomic.Int32
	var wg sync.WaitGroup
	for _, st := range []scheduler.Store{podA.Scheduler.Store, podB.Scheduler.Store} {
		wg.Add(1)
		go func(store scheduler.Store) {
			defer wg.Done()
			it, err := store.TryClaimNext(ctx, aliceConnID, 1, "pod-race", pol, map[string]bool{"llama3:latest": true}, 200*time.Millisecond)
			if err == nil && it != nil {
				claimed.Add(1)
				if it.PrincipalUserID == aliceID {
					claimedByOwner.Add(1)
				}
			}
		}(st)
	}
	wg.Wait()
	if claimed.Load() != 1 || claimedByOwner.Load() != 1 {
		t.Fatalf("expected exactly 1 claim (owner), got claimed=%d owner=%d", claimed.Load(), claimedByOwner.Load())
	}

	// 4. Simulate pod crash (wait 250ms for 200ms lease to expire) -> next claim reconciles stuck slot and dispatches friend!
	time.Sleep(250 * time.Millisecond)
	next, err := podB.Scheduler.Store.TryClaimNext(ctx, aliceConnID, 1, "sched-pod-b", pol, nil, 5*time.Second)
	if err != nil || next == nil || next.ID != friendItem.ID {
		t.Fatalf("expected friend item %s after crashed pod lease expiry, got %+v err=%v", friendItem.ID, next, err)
	}

	// 5. Bob can cancel his own queued/running item via Pod A HTTP API.
	status, _ = doJSON(http.MethodDelete, urlA+"/v1/connectors/"+aliceConnID+"/queue/"+friendItem.ID, bobCookies, nil)
	if status != http.StatusNoContent {
		t.Fatalf("bob cancelling own queue item expected 204, got %d", status)
	}
}

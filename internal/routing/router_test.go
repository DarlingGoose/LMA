package routing

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeCandidate(id, name, owner string, active, capacity int, model, digest string, loaded bool, caps []string) Candidate {
	return Candidate{
		ConnectorID:     id,
		DeviceName:      name,
		OwnerUserID:     owner,
		Permitted:       true,
		Connected:       true,
		Healthy:         true,
		Capacity:        capacity,
		ActiveCount:     active,
		EstimatedWaitMs: int64(active * 400),
		Models: map[string]ModelSnapshot{
			model: {
				Name:         model,
				Digest:       digest,
				Loaded:       loaded,
				Capabilities: caps,
			},
		},
	}
}

func TestSelectRouteExplicitPinAndBusyPin(t *testing.T) {
	c1 := makeCandidate("c1", "gpu-busy", "u1", 2, 2, "llama3:latest", "sha256:aaa", true, []string{"tools"})
	c2 := makeCandidate("c2", "gpu-free", "u1", 0, 2, "llama3:latest", "sha256:aaa", true, []string{"tools"})

	// Explicit pin on busy device with AllowQueueOnBusy=false -> MUST NOT silently move to c2!
	_, err := SelectRoute(RouteRequest{
		UserID:           "u1",
		ConnectorID:      "c1",
		Model:            "llama3:latest",
		AllowQueueOnBusy: false,
	}, []Candidate{c1, c2})
	if !errors.Is(err, ErrPinnedUnavailable) {
		t.Fatalf("expected ErrPinnedUnavailable for busy pinned connector, got %v", err)
	}

	// Explicit pin on busy device with AllowQueueOnBusy=true -> queues on c1, never switches to c2.
	dec, err := SelectRoute(RouteRequest{
		UserID:           "u1",
		ConnectorID:      "c1",
		Model:            "llama3:latest",
		AllowQueueOnBusy: true,
	}, []Candidate{c1, c2})
	if err != nil {
		t.Fatalf("unexpected error queueing on pinned connector: %v", err)
	}
	if dec.Selected == nil || dec.Selected.ConnectorID != "c1" || !dec.Queued || !dec.Pinned {
		t.Fatalf("expected queued pin on c1, got %+v", dec)
	}
}

func TestSelectRouteAutoCapacityFallbackAndDigestIsolation(t *testing.T) {
	busy := makeCandidate("c-busy", "desktop-1", "u1", 2, 2, "llama3:latest", "sha256:aaa", true, []string{"tools"})
	diffDigest := makeCandidate("c-diff", "desktop-diff", "u1", 0, 2, "llama3:latest", "sha256:bbb", true, []string{"tools"})
	noTools := makeCandidate("c-notools", "desktop-notools", "u1", 0, 2, "llama3:latest", "sha256:aaa", true, nil)
	forbidden := makeCandidate("c-forbid", "other-user", "u2", 0, 2, "llama3:latest", "sha256:aaa", true, []string{"tools"})
	forbidden.Permitted = false
	good := makeCandidate("c-good", "desktop-2", "u1", 0, 2, "llama3:latest", "sha256:aaa", false, []string{"tools"})

	dec, err := SelectRoute(RouteRequest{
		UserID:               "u1",
		ConnectorID:          "auto",
		Model:                "llama3:latest",
		ExpectedDigest:       "sha256:aaa",
		RequiredCapabilities: []string{"tools"},
		PreferredConnectorID: "c-busy",
	}, []Candidate{busy, diffDigest, noTools, forbidden, good})
	if err != nil {
		t.Fatalf("expected auto route to pick c-good, got err=%v", err)
	}
	if dec.Selected == nil || dec.Selected.ConnectorID != "c-good" {
		t.Fatalf("expected c-good, got %+v", dec.Selected)
	}
	// Verify digest_mismatch, missing_capability, and forbidden were rejected.
	reasons := map[string]string{}
	for _, rej := range dec.Rejected {
		reasons[rej.ConnectorID] = rej.Reason
	}
	if reasons["c-diff"] != "digest_mismatch" {
		t.Fatalf("expected c-diff digest_mismatch, got %q", reasons["c-diff"])
	}
	if reasons["c-notools"] != "missing_capability" {
		t.Fatalf("expected c-notools missing_capability, got %q", reasons["c-notools"])
	}
	if reasons["c-forbid"] != "forbidden" {
		t.Fatalf("expected c-forbid forbidden, got %q", reasons["c-forbid"])
	}
}

func TestSelectRoutePreferredAndLoadedSuggestion(t *testing.T) {
	c1 := makeCandidate("c1", "pref-cold", "u1", 0, 2, "llama3:latest", "sha256:aaa", false, nil)
	c2 := makeCandidate("c2", "other-warm", "u1", 0, 2, "qwen2.5:7b", "sha256:qqq", true, nil)

	dec, err := SelectRoute(RouteRequest{
		UserID:               "u1",
		ConnectorID:          "auto",
		Model:                "llama3:latest",
		PreferredConnectorID: "c1",
	}, []Candidate{c1, c2})
	if err != nil {
		t.Fatal(err)
	}
	if dec.Mode != "preferred" || dec.Selected.ConnectorID != "c1" {
		t.Fatalf("expected preferred c1, got mode=%s selected=%+v", dec.Mode, dec.Selected)
	}
	if dec.LoadedSuggestion == nil || dec.LoadedSuggestion.Model != "qwen2.5:7b" {
		t.Fatalf("expected loaded suggestion qwen2.5:7b, got %+v", dec.LoadedSuggestion)
	}
}

func TestSelectRoutePausedExternalGPUBusyTPSAndVRAM(t *testing.T) {
	t.Run("paused device is skipped in auto and rejected when pinned", func(t *testing.T) {
		c1 := makeCandidate("c1", "Gaming-PC", "u1", 0, 2, "llama3:8b", "d1", true, nil)
		c1.InferencePaused = true
		c2 := makeCandidate("c2", "Server-GPU", "u1", 0, 2, "llama3:8b", "d1", false, nil)

		dec, err := SelectRoute(RouteRequest{UserID: "u1", ConnectorID: "auto", Model: "llama3:8b"}, []Candidate{c1, c2})
		if err != nil || dec.Selected == nil || dec.Selected.ConnectorID != "c2" {
			t.Fatalf("expected auto to skip paused c1 and pick c2, got dec=%+v err=%v", dec, err)
		}
		_, pinErr := SelectRoute(RouteRequest{UserID: "u1", ConnectorID: "c1", Model: "llama3:8b"}, []Candidate{c1, c2})
		if pinErr == nil {
			t.Fatalf("expected error when pinning paused device c1")
		}
	})

	t.Run("external GPU busy (gaming) is avoided even if model was loaded there", func(t *testing.T) {
		c1 := makeCandidate("c1", "Gaming-PC", "u1", 0, 2, "llama3:8b", "d1", true, nil)
		c1.ExternalGPUBusy = true
		c1.ExternalGPUBusyReason = "external app using 9.0 GiB VRAM (56%)"
		c2 := makeCandidate("c2", "Server-GPU", "u1", 0, 2, "llama3:8b", "d1", false, nil)

		dec, err := SelectRoute(RouteRequest{UserID: "u1", ConnectorID: "auto", Model: "llama3:8b"}, []Candidate{c1, c2})
		if err != nil || dec.Selected == nil || dec.Selected.ConnectorID != "c2" {
			t.Fatalf("expected auto to avoid external-GPU-busy c1 and pick c2, got dec=%+v err=%v", dec, err)
		}
	})

	t.Run("significantly faster measured TPS wins over slower device", func(t *testing.T) {
		c1 := makeCandidate("c1", "Slow-Laptop", "u1", 0, 2, "llama3:8b", "d1", false, nil)
		m1 := c1.Models["llama3:8b"]
		m1.MeasuredTPS = 22.0
		c1.Models["llama3:8b"] = m1

		c2 := makeCandidate("c2", "Fast-Desktop", "u1", 0, 2, "llama3:8b", "d1", false, nil)
		m2 := c2.Models["llama3:8b"]
		m2.MeasuredTPS = 85.0
		c2.Models["llama3:8b"] = m2

		dec, err := SelectRoute(RouteRequest{UserID: "u1", ConnectorID: "auto", Model: "llama3:8b"}, []Candidate{c1, c2})
		if err != nil || dec.Selected == nil || dec.Selected.ConnectorID != "c2" {
			t.Fatalf("expected faster TPS device c2, got dec=%+v err=%v", dec, err)
		}
	})

	t.Run("device where model fits in free VRAM beats one that spills to CPU", func(t *testing.T) {
		c1 := makeCandidate("c1", "Small-8GB", "u1", 0, 2, "qwen2.5:14b", "d1", false, nil)
		c1.VRAMAvailableBytes = 6 << 30
		m1 := c1.Models["qwen2.5:14b"]
		m1.SizeBytes = 9 << 30
		c1.Models["qwen2.5:14b"] = m1

		c2 := makeCandidate("c2", "Big-24GB", "u1", 0, 2, "qwen2.5:14b", "d1", false, nil)
		c2.VRAMAvailableBytes = 20 << 30
		m2 := c2.Models["qwen2.5:14b"]
		m2.SizeBytes = 9 << 30
		c2.Models["qwen2.5:14b"] = m2

		dec, err := SelectRoute(RouteRequest{UserID: "u1", ConnectorID: "auto", Model: "qwen2.5:14b"}, []Candidate{c1, c2})
		if err != nil || dec.Selected == nil || dec.Selected.ConnectorID != "c2" {
			t.Fatalf("expected VRAM-fit device c2, got dec=%+v err=%v", dec, err)
		}
	})
}

func TestFallbackPolicyBeforeAndAfterOutputOrSideEffects(t *testing.T) {
	if !CanFallback(false, false) {
		t.Fatal("disconnect before output and before side effects must allow fallback")
	}
	if CanFallback(true, false) {
		t.Fatal("disconnect after partial output must NOT allow fallback")
	}
	if CanFallback(false, true) {
		t.Fatal("disconnect after tool side effect must NOT allow fallback")
	}

	guard := NewSideEffectGuard()
	if !guard.Record("turn-1:remote-calc:sum:0") {
		t.Fatal("first tool execution should be allowed")
	}
	if guard.Record("turn-1:remote-calc:sum:0") {
		t.Fatal("duplicate side-effectful tool call must be blocked")
	}
	if !guard.HasAny() {
		t.Fatal("expected guard.HasAny() == true")
	}
}

func TestDividedTaskSequentialAndCancelAllSubtasks(t *testing.T) {
	// 1. Two-model sequential planner + reviewer with provenance.
	res, err := RunDividedTask(context.Background(), DividedTaskRequest{
		Mode:   "sequential",
		Prompt: "Design a backup plan",
		Roles: []DividedRoleSpec{
			{Name: "Planner", Model: "llama3:latest", ConnectorID: "c1", Prompt: "Outline steps"},
			{Name: "Reviewer", Model: "qwen2.5:7b", ConnectorID: "c2", Prompt: "Critique plan"},
		},
	}, func(_ context.Context, role DividedRoleSpec, input string) (string, string, string, error) {
		if role.Name == "Reviewer" && !strings.Contains(input, "Planner") {
			return "", "", "", errors.New("reviewer did not receive planner output")
		}
		return "Output from " + role.Name, role.ConnectorID, "dev-" + role.ConnectorID, nil
	}, nil)
	if err != nil {
		t.Fatalf("sequential divided task failed: %v", err)
	}
	if len(res.Subtasks) != 2 || !strings.Contains(res.FinalAnswer, "llama3:latest") || !strings.Contains(res.FinalAnswer, "qwen2.5:7b") {
		t.Fatalf("unexpected divided result: %+v", res)
	}

	// 2. Parallel divided task cancellation stops all active subtasks.
	ctx, cancel := context.WithCancel(context.Background())
	var cancelledCount atomic.Int32
	done := make(chan DividedTaskResult, 1)
	go func() {
		r, _ := RunDividedTask(ctx, DividedTaskRequest{
			Mode:   "parallel",
			Prompt: "Run two slow subtasks",
			Roles: []DividedRoleSpec{
				{Name: "SubA", Model: "m1", ConnectorID: "c1"},
				{Name: "SubB", Model: "m2", ConnectorID: "c2"},
			},
		}, func(subCtx context.Context, role DividedRoleSpec, _ string) (string, string, string, error) {
			<-subCtx.Done()
			cancelledCount.Add(1)
			return "", role.ConnectorID, "dev", subCtx.Err()
		}, nil)
		done <- r
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()
	r := <-done
	if !r.Cancelled || cancelledCount.Load() != 2 {
		t.Fatalf("expected both parallel subtasks cancelled, got cancelled=%v count=%d", r.Cancelled, cancelledCount.Load())
	}
}

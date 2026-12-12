package wrouting_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/routing"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/wrouting"
)

type fakeAuth struct {
	actorID          string
	scopeID          string
	allowCrossDevice bool
}

func (a fakeAuth) ActorID() string        { return a.actorID }
func (a fakeAuth) ScopeID() string        { return a.scopeID }
func (a fakeAuth) AllowCrossDevice() bool { return a.allowCrossDevice }
func (a fakeAuth) Opaque() any            { return a }

type staticCandidates struct {
	list []routing.Candidate
}

func (s staticCandidates) ListCandidates(_ context.Context, _ reliability.AuthContext, _ workflow.Scope) ([]routing.Candidate, error) {
	return s.list, nil
}

type trackingAdmitter struct {
	acquired atomic.Int32
	released atomic.Int32
}

type leaseHandle struct{ parent *trackingAdmitter }

func (h leaseHandle) Release() { h.parent.released.Add(1) }

func (a *trackingAdmitter) Acquire(_ context.Context, _ reliability.AuthContext, _ workflow.Scope, _ workflow.TaskSpec) (workflow.ResourceAdmission, error) {
	a.acquired.Add(1)
	return leaseHandle{parent: a}, nil
}

type fakeInvoker struct {
	err error
}

type captureInvoker struct {
	request workflow.ModelCallRequest
	route   wrouting.RouteDecision
}

func (c *captureInvoker) Invoke(_ context.Context, _ reliability.AuthContext, route wrouting.RouteDecision, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	c.request = req
	c.route = route
	return workflow.ModelCallResult{MediaType: "text/plain", Payload: []byte("ok")}, nil
}

func TestRouterUsesPerRunContextAllocation(t *testing.T) {
	invoker := &captureInvoker{}
	router, err := wrouting.NewRouter(wrouting.RouterConfig{
		Candidates: staticCandidates{list: []routing.Candidate{{ConnectorID: "conn-1", Permitted: true, Connected: true, Healthy: true, Capacity: 1, Models: modelsMap(routing.ModelSnapshot{Name: "model:latest", ContextLength: 8192, MaxContextLength: 32768})}}},
		Invoker:    invoker,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode      string
		max, want int
	}{
		{"auto", 16384, 4096},
		{"fixed", 16384, 16384},
		{"fixed", 65536, 32768},
		{"default", 0, 0},
	} {
		_, err := router.RunModel(context.Background(), fakeAuth{actorID: "user-1", scopeID: "proj-1"}, workflow.ModelCallRequest{
			RunID: "run-1", TaskID: "task-1", Scope: baseScope(), Objective: "Short task",
			Task:        workflow.TaskSpec{ID: "task-1", Name: "Task", Model: &workflow.ModelRequirement{Role: workflow.ModelRoleGenerator}},
			ContextMode: tc.mode, ContextMaxTokens: tc.max,
		})
		if err != nil {
			t.Fatalf("%s: %v", tc.mode, err)
		}
		if invoker.route.ContextWindow != tc.want {
			t.Fatalf("%s max %d: context = %d, want %d", tc.mode, tc.max, invoker.route.ContextWindow, tc.want)
		}
	}
}

func TestRouterCompactsOversizedInputsBeforeInference(t *testing.T) {
	invoker := &captureInvoker{}
	router, err := wrouting.NewRouter(wrouting.RouterConfig{
		Candidates:         staticCandidates{list: []routing.Candidate{{ConnectorID: "conn-1", Permitted: true, Connected: true, Healthy: true, Capacity: 1, Models: modelsMap(routing.ModelSnapshot{Name: "small:1b"})}}},
		Invoker:            invoker,
		ModelContextWindow: func(_, _ string) int { return 2048 },
		CompactionPolicy:   compaction.Policy{StrategyName: "sliding_window"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = router.RunModel(context.Background(), fakeAuth{actorID: "user-1", scopeID: "proj-1"}, workflow.ModelCallRequest{
		RunID: "run-1", TaskID: "review", Scope: baseScope(), Objective: "Review accepted outputs",
		Task:           workflow.TaskSpec{ID: "review", Name: "Review", Model: &workflow.ModelRequirement{Role: workflow.ModelRoleGenerator}},
		ResolvedInputs: map[string][]byte{"first": []byte(strings.Repeat("first source ", 300)), "second": []byte(strings.Repeat("second source ", 300))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(invoker.request.ResolvedInputs) != 1 || !strings.Contains(string(invoker.request.ResolvedInputs["compacted_context"]), "Archived input IDs:") {
		t.Fatalf("model did not receive compacted context with provenance: %+v", invoker.request.ResolvedInputs)
	}
}

func (f fakeInvoker) Invoke(_ context.Context, _ reliability.AuthContext, _ wrouting.RouteDecision, _ workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	if f.err != nil {
		return workflow.ModelCallResult{}, f.err
	}
	return workflow.ModelCallResult{
		MediaType: "application/json",
		Payload:   []byte(`{"ok":true}`),
		Audit:     workflow.RouteAudit{InputTokens: 100, OutputTokens: 50},
	}, nil
}

type denyTransfer struct{}

func (denyTransfer) AuthorizeTransfer(_ context.Context, _ reliability.AuthContext, _ workflow.Scope, _, _, _ string) error {
	return errors.New("stage transfer not approved")
}

type denyAppLimit struct{}

func (denyAppLimit) CheckAppLimits(_ context.Context, _ reliability.AuthContext, _ workflow.Scope, _, _ string) error {
	return errors.New("app daily quota exceeded")
}

func baseScope() workflow.Scope {
	return workflow.Scope{
		ProjectID:     "proj-1",
		PrincipalID:   "user-1",
		PrincipalKind: workflow.PrincipalBrowser,
		StorageMode:   workflow.StorageModeHosted,
	}
}

func modelsMap(snaps ...routing.ModelSnapshot) map[string]routing.ModelSnapshot {
	m := make(map[string]routing.ModelSnapshot, len(snaps))
	for _, s := range snaps {
		m[s.Name] = s
	}
	return m
}

func TestPinnedUnavailableAutoFallbackSameDigestAndRoleConstraints(t *testing.T) {
	ctx := context.Background()
	auth := fakeAuth{actorID: "user-1", scopeID: "proj-1", allowCrossDevice: true}

	t.Run("pinned_unavailable_route_fails_closed", func(t *testing.T) {
		r, _ := wrouting.NewRouter(wrouting.RouterConfig{
			Candidates: staticCandidates{list: []routing.Candidate{
				{
					ConnectorID: "conn-1", Permitted: true, Connected: false, Healthy: true, Capacity: 2,
					Models: modelsMap(routing.ModelSnapshot{Name: "qwen2.5:7b", Digest: "sha256:aaa"}),
				},
				{
					ConnectorID: "conn-2", Permitted: true, Connected: true, Healthy: true, Capacity: 2,
					Models: modelsMap(routing.ModelSnapshot{Name: "qwen2.5:7b", Digest: "sha256:aaa"}),
				},
			}},
		})
		_, err := r.ResolveRoute(ctx, auth, wrouting.RouteRequest{
			Scope: baseScope(),
			Requirement: &workflow.ModelRequirement{
				Role: workflow.ModelRoleGenerator,
				PreferredModel: &reliability.ModelRef{
					ConnectorID: "conn-1",
					Model:       "qwen2.5:7b",
					Pinned:      true,
				},
				AllowCrossDevice: true,
			},
		})
		if err == nil {
			t.Fatalf("expected pinned offline connector to fail closed without falling back to conn-2")
		}
	})

	t.Run("auto_fallback_matches_verified_same_digest", func(t *testing.T) {
		r, _ := wrouting.NewRouter(wrouting.RouterConfig{
			Candidates: staticCandidates{list: []routing.Candidate{
				{
					ConnectorID: "conn-1", Permitted: true, Connected: true, Healthy: true, Capacity: 1, ActiveCount: 1, // busy
					Models: modelsMap(routing.ModelSnapshot{Name: "qwen2.5:7b", Digest: "sha256:exact"}),
				},
				{
					ConnectorID: "conn-wrong-digest", Permitted: true, Connected: true, Healthy: true, Capacity: 2,
					Models: modelsMap(routing.ModelSnapshot{Name: "qwen2.5:7b", Digest: "sha256:different"}),
				},
				{
					ConnectorID: "conn-same-digest", Permitted: true, Connected: true, Healthy: true, Capacity: 2,
					Models: modelsMap(routing.ModelSnapshot{Name: "qwen2.5:7b", Digest: "sha256:exact"}),
				},
			}},
		})
		dec, err := r.ResolveRoute(ctx, auth, wrouting.RouteRequest{
			Scope:                     baseScope(),
			OriginConnectorID:         "conn-1",
			OriginModel:               "qwen2.5:7b",
			OriginDigest:              "sha256:exact",
			RequireSameDigestFallback: true,
			Requirement: &workflow.ModelRequirement{
				Role:             workflow.ModelRoleGenerator,
				AllowCrossDevice: true,
			},
		})
		if err != nil {
			t.Fatalf("ResolveRoute: %v", err)
		}
		if dec.ConnectorID != "conn-same-digest" || dec.Digest != "sha256:exact" {
			t.Fatalf("expected fallback to conn-same-digest with sha256:exact, got %+v", dec)
		}
	})

	t.Run("role_tool_calling_constraint_and_structured_fallback", func(t *testing.T) {
		r, _ := wrouting.NewRouter(wrouting.RouterConfig{
			Candidates: staticCandidates{list: []routing.Candidate{
				{
					ConnectorID: "conn-1", Permitted: true, Connected: true, Healthy: true, Capacity: 1,
					Models: modelsMap(routing.ModelSnapshot{Name: "tiny-model:3b", Digest: "sha256:t3", Capabilities: []string{"completion"}}),
				},
			}},
		})
		// Requiring tool calling fails closed.
		if _, err := r.ResolveRoute(ctx, auth, wrouting.RouteRequest{
			Scope: baseScope(),
			Requirement: &workflow.ModelRequirement{
				Role:               workflow.ModelRoleGenerator,
				RequireToolCalling: true,
			},
		}); err == nil {
			t.Fatalf("expected failure when model lacks verified tools capability")
		}
		// Without RequireToolCalling, structured-only fallback is selected cleanly.
		dec, err := r.ResolveRoute(ctx, auth, wrouting.RouteRequest{
			Scope: baseScope(),
			Requirement: &workflow.ModelRequirement{
				Role:                    workflow.ModelRolePlanner,
				RequireStructuredOutput: true,
			},
		})
		if err != nil {
			t.Fatalf("expected structured-only fallback to succeed: %v", err)
		}
		if !dec.UseStructuredOnly {
			t.Fatalf("expected UseStructuredOnly=true for non-tool model")
		}
	})
}

func TestGrantsAppLimitsStrictIndependenceCrossDeviceAndLeaseCleanup(t *testing.T) {
	ctx := context.Background()
	auth := fakeAuth{actorID: "user-1", scopeID: "proj-1", allowCrossDevice: true}

	t.Run("revoked_grant_denied", func(t *testing.T) {
		r, _ := wrouting.NewRouter(wrouting.RouterConfig{
			Candidates: staticCandidates{list: []routing.Candidate{
				{
					ConnectorID: "conn-1", Permitted: false, Connected: true, Healthy: true, Capacity: 1,
					Models: modelsMap(routing.ModelSnapshot{Name: "qwen2.5:7b"}),
				},
			}},
		})
		_, err := r.ResolveRoute(ctx, auth, wrouting.RouteRequest{
			Scope:       baseScope(),
			Requirement: &workflow.ModelRequirement{Role: workflow.ModelRoleGenerator},
		})
		if workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden for revoked grant, got %v", err)
		}
	})

	t.Run("app_limits_enforced", func(t *testing.T) {
		r, _ := wrouting.NewRouter(wrouting.RouterConfig{
			Candidates: staticCandidates{list: []routing.Candidate{
				{
					ConnectorID: "conn-1", Permitted: true, Connected: true, Healthy: true, Capacity: 1,
					Models: modelsMap(routing.ModelSnapshot{Name: "qwen2.5:7b"}),
				},
			}},
			AppLimits: denyAppLimit{},
		})
		_, err := r.ResolveRoute(ctx, auth, wrouting.RouteRequest{
			Scope:       baseScope(),
			Requirement: &workflow.ModelRequirement{Role: workflow.ModelRoleGenerator},
		})
		if workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden for app limit denial, got %v", err)
		}
	})

	t.Run("strict_independent_verifier_absent_fails_closed", func(t *testing.T) {
		r, _ := wrouting.NewRouter(wrouting.RouterConfig{
			Candidates: staticCandidates{list: []routing.Candidate{
				{
					ConnectorID: "conn-1", Permitted: true, Connected: true, Healthy: true, Capacity: 1,
					Models: modelsMap(routing.ModelSnapshot{Name: "qwen2.5:7b"}),
				},
			}},
		})
		_, err := r.ResolveRoute(ctx, auth, wrouting.RouteRequest{
			Scope:             baseScope(),
			OriginConnectorID: "conn-1",
			OriginModel:       "qwen2.5:7b",
			Requirement: &workflow.ModelRequirement{
				Role:                       workflow.ModelRoleReviewer,
				RequireIndependentVerifier: true,
			},
		})
		if err == nil {
			t.Fatalf("strict independent verifier must not be satisfied by same model")
		}
	})

	t.Run("cross_device_stage_transfer_denied", func(t *testing.T) {
		r, _ := wrouting.NewRouter(wrouting.RouterConfig{
			Candidates: staticCandidates{list: []routing.Candidate{
				{
					ConnectorID: "conn-2", Permitted: true, Connected: true, Healthy: true, Capacity: 1,
					Models: modelsMap(routing.ModelSnapshot{Name: "llama3.1:8b"}),
				},
			}},
			TransferAuth: denyTransfer{},
		})
		_, err := r.ResolveRoute(ctx, auth, wrouting.RouteRequest{
			Scope:             baseScope(),
			TaskID:            "t-synth",
			OriginConnectorID: "conn-1",
			Requirement: &workflow.ModelRequirement{
				Role:             workflow.ModelRoleSynthesizer,
				AllowCrossDevice: true,
			},
		})
		if workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden for unapproved cross-device transfer, got %v", err)
		}
	})

	t.Run("single_model_sequential_roles_and_lease_cleanup_on_success_and_error", func(t *testing.T) {
		adm := &trackingAdmitter{}
		cands := staticCandidates{list: []routing.Candidate{
			{
				ConnectorID: "conn-1", Permitted: true, Connected: true, Healthy: true, Capacity: 1,
				Models: modelsMap(routing.ModelSnapshot{Name: "qwen2.5:7b", Digest: "sha256:q7"}),
			},
		}}
		rOK, _ := wrouting.NewRouter(wrouting.RouterConfig{Candidates: cands, Admitter: adm, Invoker: fakeInvoker{}})
		for _, role := range []workflow.ModelRole{workflow.ModelRolePlanner, workflow.ModelRoleGenerator, workflow.ModelRoleReviewer} {
			res, err := rOK.RunModel(ctx, auth, workflow.ModelCallRequest{
				RunID: "run-1", TaskID: "t-" + string(role), Scope: baseScope(),
				Task: workflow.TaskSpec{ID: "t-" + string(role), Model: &workflow.ModelRequirement{Role: role}},
			})
			if err != nil {
				t.Fatalf("RunModel %s: %v", role, err)
			}
			if res.Audit.ModelDigest != "sha256:q7" || res.Audit.ConnectorID != "conn-1" {
				t.Fatalf("missing audit metadata: %+v", res.Audit)
			}
		}

		// Error path still releases scheduler lease.
		rErr, _ := wrouting.NewRouter(wrouting.RouterConfig{Candidates: cands, Admitter: adm, Invoker: fakeInvoker{err: errors.New("backend boom")}})
		if _, err := rErr.RunModel(ctx, auth, workflow.ModelCallRequest{
			RunID: "run-1", TaskID: "t-err", Scope: baseScope(),
			Task: workflow.TaskSpec{ID: "t-err", Model: &workflow.ModelRequirement{Role: workflow.ModelRoleGenerator}},
		}); err == nil {
			t.Fatalf("expected invoke error")
		}

		if adm.acquired.Load() != 4 || adm.released.Load() != 4 {
			t.Fatalf("lease leak detected: acquired=%d released=%d", adm.acquired.Load(), adm.released.Load())
		}
	})
}

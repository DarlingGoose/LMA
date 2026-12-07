package security_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

type fixedClock struct{ t time.Time }

func (c *fixedClock) Now() time.Time { return c.t }

type funcGrantAuth struct {
	fn func(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, action, capID string) error
}

func (f funcGrantAuth) Authorize(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, action, capID string) error {
	return f.fn(ctx, auth, scope, action, capID)
}

func testScope() workflow.Scope {
	return workflow.Scope{
		ProjectID:          "proj-1",
		PrincipalID:        "user-1",
		PrincipalKind:      workflow.PrincipalBrowser,
		StorageMode:        workflow.StorageModeHosted,
		StorageConnectorID: "conn-1",
	}
}

func TestAdversarialRequestsApprovalReuseArgSubstitutionAndRevokedGrant(t *testing.T) {
	ctx := context.Background()
	clk := &fixedClock{t: time.Date(2026, 12, 7, 21, 0, 0, 0, time.UTC)}
	approvals := security.NewApprovalStore(clk)
	budgets := security.NewDurableBudgetLedger(clk)
	mutations := security.NewMutationLedger(clk)

	revoked := false
	grants := funcGrantAuth{fn: func(_ context.Context, _ reliability.AuthContext, scope workflow.Scope, _, _ string) error {
		if revoked {
			return errors.New("grant revoked for Bearer sk-super-secret-token-12345")
		}
		if scope.PrincipalKind == workflow.PrincipalApp && scope.AppID != "app-allowed" {
			return errors.New("app token scope mismatch")
		}
		return nil
	}}
	guard := security.NewExecutionGuard(grants, approvals, budgets, mutations, clk)
	scope := testScope()

	t.Run("adversarial_shell_ssrf_traversal_and_cross_project_rejected", func(t *testing.T) {
		// 1. Blanket shell capability
		_, err := guard.AuthorizeDispatch(ctx, nil, scope, "run-1", workflow.TaskSpec{
			ID:         "t-shell",
			Capability: &workflow.CapabilityRequirement{CapabilityID: "shell.exec", EffectClass: workflow.EffectExternalMutation},
		}, "att-1", 1, "")
		if workflow.CodeOf(err) != workflow.ErrCodeCapabilityDenied {
			t.Fatalf("expected capability_denied for shell.exec, got %v", err)
		}

		// 2. SSRF metadata target
		_, err = guard.AuthorizeDispatch(ctx, nil, scope, "run-1", workflow.TaskSpec{
			ID:         "t-ssrf",
			Capability: &workflow.CapabilityRequirement{CapabilityID: "web.fetch", EffectClass: workflow.EffectReadOnly},
			Arguments:  json.RawMessage(`{"url":"http://169.254.169.254/latest/meta-data/"}`),
		}, "att-1", 1, "")
		if workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden for SSRF target, got %v", err)
		}

		// 3. Path traversal
		_, err = guard.AuthorizeDispatch(ctx, nil, scope, "run-1", workflow.TaskSpec{
			ID:         "t-trav",
			Capability: &workflow.CapabilityRequirement{CapabilityID: "lma.files.read", EffectClass: workflow.EffectReadOnly},
			Arguments:  json.RawMessage(`{"path":"../../etc/passwd"}`),
		}, "att-1", 1, "")
		if workflow.CodeOf(err) != workflow.ErrCodeMalformedRef {
			t.Fatalf("expected malformed_ref for traversal, got %v", err)
		}

		// 4. Cross-project InputRef
		_, err = guard.AuthorizeDispatch(ctx, nil, scope, "run-1", workflow.TaskSpec{
			ID:     "t-cross",
			Inputs: []workflow.InputRef{{Name: "stolen", Kind: workflow.InputRefExistingResource, ProjectID: "proj-OTHER", ResourceID: "r1"}},
		}, "att-1", 1, "")
		if workflow.CodeOf(err) != workflow.ErrCodeCrossProjectRef {
			t.Fatalf("expected cross_project_ref, got %v", err)
		}

		// 5. App token scope mismatch
		badAppScope := scope
		badAppScope.PrincipalKind = workflow.PrincipalApp
		badAppScope.AppID = "app-wrong"
		_, err = guard.AuthorizeDispatch(ctx, nil, badAppScope, "run-1", workflow.TaskSpec{ID: "t-app"}, "att-1", 1, "")
		if workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden for app token scope mismatch, got %v", err)
		}
	})

	t.Run("approval_arg_substitution_expiry_and_single_use_race", func(t *testing.T) {
		args := json.RawMessage(`{"repo":"org/app","branch":"feature-1"}`)
		argsHash, _ := security.ComputeArgsHash(args)
		binding := security.ApprovalBinding{
			PrincipalID:        scope.PrincipalID,
			ProjectID:          scope.ProjectID,
			RunID:              "run-1",
			TaskID:             "t-push",
			AttemptID:          "att-1",
			CapabilityID:       "git.push",
			CapabilityVersion:  "1",
			NormalizedArgsHash: argsHash,
			Target:             scope.StorageConnectorID,
			PolicyRevision:     1,
		}
		req, err := approvals.Request(binding, "push feature branch", 5*time.Minute)
		if err != nil {
			t.Fatalf("Request: %v", err)
		}
		// Wrong principal cannot approve.
		if _, err := approvals.Decide(req.ID, "attacker-user", true); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden for wrong decider, got %v", err)
		}
		if _, err := approvals.Decide(req.ID, scope.PrincipalID, true); err != nil {
			t.Fatalf("Decide: %v", err)
		}

		// Argument substitution MUST invalidate approval.
		_, err = guard.AuthorizeDispatch(ctx, nil, scope, "run-1", workflow.TaskSpec{
			ID:         "t-push",
			Capability: &workflow.CapabilityRequirement{CapabilityID: "git.push", Version: "1", EffectClass: workflow.EffectExternalMutation},
			Arguments:  json.RawMessage(`{"repo":"org/app","branch":"main"}`), // substituted!
		}, "att-1", 1, req.ID)
		if workflow.CodeOf(err) != workflow.ErrCodeApprovalInvalid {
			t.Fatalf("expected approval_invalid on argument substitution, got %v", err)
		}

		// Multi-replica concurrent consume race: EXACTLY ONE replica may succeed.
		var successes atomic.Int32
		var wg sync.WaitGroup
		task := workflow.TaskSpec{
			ID:         "t-push",
			Capability: &workflow.CapabilityRequirement{CapabilityID: "git.push", Version: "1", EffectClass: workflow.EffectExternalMutation},
			Arguments:  args,
		}
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := guard.AuthorizeDispatch(ctx, nil, scope, "run-1", task, "att-1", 1, req.ID); err == nil {
					successes.Add(1)
				}
			}()
		}
		wg.Wait()
		if successes.Load() != 1 {
			t.Fatalf("single-use approval consumed %d times across 8 concurrent replicas (expected 1)", successes.Load())
		}
	})

	t.Run("revoked_grant_denies_and_redacts_audit_log", func(t *testing.T) {
		revoked = true
		defer func() { revoked = false }()
		_, err := guard.AuthorizeDispatch(ctx, nil, scope, "run-1", workflow.TaskSpec{ID: "t-rev"}, "att-1", 1, "")
		if workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden after grant revocation, got %v", err)
		}
		for _, entry := range guard.AuditLog() {
			if strings.Contains(entry.Reason, "sk-super-secret-token-12345") {
				t.Fatalf("secret leaked into audit log: %q", entry.Reason)
			}
		}
	})
}

func TestMultiReplicaBudgetRacesNoResetOnResumeAndUnknownMutationBlock(t *testing.T) {
	ctx := context.Background()
	clk := &fixedClock{t: time.Date(2026, 12, 7, 21, 0, 0, 0, time.UTC)}
	ledger := security.NewDurableBudgetLedger(clk)

	// EffectiveBudget applies strictest (lowest) cap across user, app, and server.
	userCap := workflow.Budget{MaxModelCalls: 20, MaxTokens: 10000, MaxArtifactCount: 10}
	serverCap := workflow.Budget{MaxModelCalls: 5, MaxTokens: 2560, MaxArtifactCount: 3}
	eff := security.EffectiveBudget(userCap, serverCap)
	if eff.MaxModelCalls != 5 || eff.MaxTokens != 2560 || eff.MaxArtifactCount != 3 {
		t.Fatalf("EffectiveBudget did not pick strictest caps: %+v", eff)
	}
	ledger.BindRun("run-b1", eff, clk.Now())

	// 16 concurrent replicas compete for 5 model calls (512 tokens each = 2560).
	var granted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := ledger.Reserve(ctx, "run-b1", "t", 512, 1, 0)
			if err == nil {
				granted.Add(1)
				// Simulate missing provider token report (0) -> conservative reserve charged!
				_ = ledger.Reconcile(ctx, res, wscheduler.ActualUsage{Tokens: 0, ModelCall: 1})
			}
		}()
	}
	wg.Wait()

	if granted.Load() != 5 {
		t.Fatalf("expected exactly 5 reservations granted, got %d", granted.Load())
	}
	u := ledger.Usage("run-b1")
	if u.ModelCalls != 5 || u.Tokens != 2560 {
		t.Fatalf("unexpected usage after conservative reconciliation: %+v", u)
	}

	// Re-binding on resume MUST NOT reset accumulated usage!
	ledger.BindRun("run-b1", eff, clk.Now())
	if _, err := ledger.Reserve(ctx, "run-b1", "t-after-resume", 512, 1, 0); workflow.CodeOf(err) != workflow.ErrCodeBudgetExhausted {
		t.Fatalf("budget must not reset on resume; expected budget_exhausted, got %v", err)
	}

	// Unknown remote mutation blocks replay until explicit human resolution.
	muts := security.NewMutationLedger(clk)
	rec, err := muts.BeginDispatch("run-m1", "t-mut", "att-1", "ext.post", "apr-1", "fp-1")
	if err != nil {
		t.Fatalf("BeginDispatch: %v", err)
	}
	if _, err := muts.RecordOutcome(rec.OpID, security.MutationUnknownEffect, "", "network timeout after send"); err != nil {
		t.Fatalf("RecordOutcome: %v", err)
	}
	// Blind replay MUST fail closed with ErrCodeUnknownEffect.
	if _, err := muts.BeginDispatch("run-m1", "t-mut", "att-2", "ext.post", "apr-2", "fp-1"); workflow.CodeOf(err) != workflow.ErrCodeUnknownEffect {
		t.Fatalf("expected unknown_effect blocking blind replay, got %v", err)
	}
	// Explicit human resolution unlocks truthful state.
	resolved, err := muts.ResolveUnknownEffect(rec.OpID, false, "verified remote did not apply change")
	if err != nil || resolved.Status != security.MutationConfirmedFailed {
		t.Fatalf("ResolveUnknownEffect failed: %+v, %v", resolved, err)
	}
}

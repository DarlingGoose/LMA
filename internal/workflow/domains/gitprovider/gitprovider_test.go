package gitprovider_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
	"github.com/DarlingGoose/lma/internal/workflow/domains/gitprovider"
	"github.com/DarlingGoose/lma/internal/workflow/security"
)

func TestPRSnapshotCapabilityReadsSelectedPR(t *testing.T) {
	provider := gitprovider.NewMockGitProvider("github", nil)
	provider.Snapshots["repo-1#42"] = gitprovider.PRSnapshot{
		Repo:         gitprovider.RepositoryMeta{ImmutableID: "repo-1"},
		PR:           gitprovider.PullRequest{Number: 42, RepoImmutableID: "repo-1", HeadSHA: "head-42"},
		ChangedFiles: []gitprovider.PRFileChange{{Path: "src/fix.go", Status: "modified", Patch: "+fixed"}},
	}
	registry := capability.NewRegistry(capability.RegistryOptions{})
	if err := gitprovider.RegisterCapabilities(registry, gitprovider.NewGitBrokerService(provider, nil, nil, nil, nil), "proj-1"); err != nil {
		t.Fatal(err)
	}
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "user-1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}
	result, err := registry.Execute(context.Background(), nil, workflow.CapabilityCallRequest{RunID: "run-1", TaskID: "inspect", AttemptID: "att-1", Scope: scope, CapabilityID: "git.pr.snapshot", Version: "1", Arguments: json.RawMessage(`{"repo_id":"repo-1","pr_number":42}`)})
	if err != nil || result.Receipt.Status != workflow.ReceiptSucceeded || !strings.Contains(string(result.Payload), "src/fix.go") {
		t.Fatalf("snapshot result=%+v err=%v", result, err)
	}
}

type toggleGrant struct{ allow bool }

func (g *toggleGrant) Authorize(_ context.Context, _ reliability.AuthContext, _ workflow.Scope, _, _ string) error {
	if !g.allow {
		return errors.New("grant revoked")
	}
	return nil
}

func issueApproval(t *testing.T, store *security.ApprovalStore, scope workflow.Scope, runID, taskID, attID, capID, target string, argsObj any) string {
	t.Helper()
	b, _ := json.Marshal(argsObj)
	h, err := security.ComputeArgsHash(b)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.Request(security.ApprovalBinding{
		PrincipalID:        scope.PrincipalID,
		ProjectID:          scope.ProjectID,
		RunID:              runID,
		TaskID:             taskID,
		AttemptID:          attID,
		CapabilityID:       capID,
		CapabilityVersion:  "1",
		NormalizedArgsHash: h,
		Target:             target,
		PolicyRevision:     1,
	}, "test approval", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Decide(app.ID, scope.PrincipalID, true); err != nil {
		t.Fatal(err)
	}
	return app.ID
}

func TestFeatureBranchPushDraftPRAndPostTimeoutReconciliation(t *testing.T) {
	ctx := context.Background()
	mgr, err := coding.NewSessionManager("", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	src := fstest.MapFS{"app/main.go": &fstest.MapFile{Data: []byte("package app\nfunc V() int { return 1 }\n")}}
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}
	sess, err := mgr.OpenSession(coding.OpenSessionRequest{
		RunID: "run-42", Scope: scope, Repo: coding.RepoIdentity{ID: "gh-repo-999", BaseCommit: "base000011112222333344445555666677778888"},
		SourceFS: src, Autonomy: coding.AutonomyImplement,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ApplyEdit(scope, sess.ID, coding.FileEditRequest{
		Op: coding.OpEdit, Path: "app/main.go", ExpectedSessionRevision: 1, Content: "package app\nfunc V() int { return 2 }\n",
	}); err != nil {
		t.Fatal(err)
	}
	_, _, treeHash, _ := mgr.SnapshotFiles(scope, sess.ID)

	mockProv := gitprovider.NewMockGitProvider("github", nil)
	mockProv.SeedRepo(gitprovider.RepositoryMeta{
		ImmutableID: "gh-repo-999",
		Provider:    "github",
		Origin:      "https://github.com",
		Owner:       "acme",
		Name:        "demo",
		Protection: gitprovider.BranchProtectionPolicy{
			DefaultBranch:      "main",
			ProtectionVerified: true,
			RequiresPR:         true,
			AgentOnBypassList:  false,
			ProtectedPatterns:  []string{"main", "release/*"},
		},
	}, "base000011112222333344445555666677778888")

	approvals := security.NewApprovalStore(nil)
	mutations := security.NewMutationLedger(nil)
	grant := &toggleGrant{allow: true}
	svc := gitprovider.NewGitBrokerService(mockProv, mgr, approvals, mutations, grant)

	targetRef, err := gitprovider.BuildRunBranchRef("", "run-42", "fix-v2")
	if err != nil || targetRef != "refs/heads/lma/run-42-fix-v2" {
		t.Fatalf("unexpected run branch ref: %q %v", targetRef, err)
	}

	// Simulate network timeout AFTER provider accepted push -> must reconcile cleanly!
	mockProv.SimulatePushTimeout = true
	pushAppID := issueApproval(t, approvals, scope, "run-42", "push-1", "att-1", "git.branch.push", "gh-repo-999", map[string]any{
		"repo_id":    "gh-repo-999",
		"target_ref": targetRef,
		"tree_hash":  treeHash,
	})
	pushRes, err := svc.PushFeatureBranch(ctx, nil, scope, gitprovider.PublishBranchRequest{
		RunID:            "run-42",
		TaskID:           "push-1",
		AttemptID:        "att-1",
		SessionID:        sess.ID,
		ExpectedRepoID:   "gh-repo-999",
		ExpectedOrigin:   "https://github.com",
		ExpectedOwner:    "acme",
		ExpectedName:     "demo",
		Slug:             "fix-v2",
		CommitMessage:    "feat: bump V to 2",
		VerifiedTreeHash: treeHash,
		ApprovalID:       pushAppID,
		PolicyRevision:   1,
	})
	if err != nil {
		t.Fatalf("expected post-timeout push reconciliation to succeed, got %v", err)
	}
	if pushRes.RequestID != "reconciled" || pushRes.RemoteRef != targetRef {
		t.Fatalf("unexpected reconciled push result: %+v", pushRes)
	}

	// Default branch must remain completely unchanged.
	mainSHA, _, _ := mockProv.GetRefSHA(ctx, "gh-repo-999", "refs/heads/main")
	if mainSHA != "base000011112222333344445555666677778888" {
		t.Fatalf("default branch was modified!")
	}

	// Simulate network timeout AFTER provider created PR -> must reconcile cleanly with zero duplicates!
	mockProv.SimulatePRTimeout = true
	prAppID := issueApproval(t, approvals, scope, "run-42", "pr-1", "att-1", "git.pr.create", "gh-repo-999", map[string]any{
		"repo_id":  "gh-repo-999",
		"head_ref": targetRef,
		"head_sha": pushRes.CommitSHA,
		"base":     "main",
	})
	pr, err := svc.CreateDraftPullRequest(ctx, nil, scope, gitprovider.CreateDraftPRRequest{
		RunID:          "run-42",
		TaskID:         "pr-1",
		AttemptID:      "att-1",
		ExpectedRepoID: "gh-repo-999",
		HeadRef:        targetRef,
		HeadSHA:        pushRes.CommitSHA,
		Title:          "Bump V to 2",
		Body:           "Summary of verified changes.",
		Draft:          true,
		ApprovalID:     prAppID,
		PolicyRevision: 1,
	})
	if err != nil {
		t.Fatalf("expected post-timeout PR reconciliation to succeed, got %v", err)
	}
	if !pr.Draft || pr.Number != 1 || pr.BaseBranch != "main" || !strings.Contains(pr.Body, "collaborators") {
		t.Fatalf("unexpected reconciled PR: %+v", pr)
	}
	if len(mockProv.PRs["gh-repo-999"]) != 1 {
		t.Fatalf("expected exactly 1 PR, got %d", len(mockProv.PRs["gh-repo-999"]))
	}
}

func TestBranchPolicyAdversarialDenialsAndIdentityRevocationChecks(t *testing.T) {
	repo := gitprovider.RepositoryMeta{
		ImmutableID: "repo-1",
		Provider:    "forgejo", // non-GitHub provider proves zero GitHub-only branches
		Origin:      "https://git.example.org",
		Owner:       "org",
		Name:        "app",
		Protection: gitprovider.BranchProtectionPolicy{
			DefaultBranch:      "trunk",
			ProtectionVerified: true,
			RequiresPR:         true,
			AgentOnBypassList:  false,
			ProtectedPatterns:  []string{"trunk", "lma/protected-*"},
		},
	}

	// All protected, default, non-run-owned, injected, tag, force, and delete targets must be rejected.
	cases := []struct {
		name      string
		ref       string
		force     bool
		deleteRef bool
	}{
		{"main", "refs/heads/main", false, false},
		{"master", "refs/heads/master", false, false},
		{"custom_default", "refs/heads/trunk", false, false},
		{"protected_lma_prefix", "refs/heads/lma/protected-run-1-x", false, false},
		{"other_run_branch", "refs/heads/lma/other-run-fix", false, false},
		{"tag_write", "refs/tags/v1.0.0", false, false},
		{"refspec_injection", "refs/heads/lma/run-1-a:refs/heads/main", false, false},
		{"force_push", "refs/heads/lma/run-1-a", true, false},
		{"delete_ref", "refs/heads/lma/run-1-a", false, true},
		{"release_branch", "refs/heads/release/2026", false, false},
	}
	for _, tc := range cases {
		if err := gitprovider.ValidatePushTarget(repo, "run-1", tc.ref, tc.force, tc.deleteRef); err == nil {
			t.Errorf("case %s (%q): expected rejection, got nil", tc.name, tc.ref)
		}
	}

	// Unknown protection policy fails closed.
	unverified := repo
	unverified.Protection.ProtectionVerified = false
	if err := gitprovider.ValidatePushTarget(unverified, "run-1", "refs/heads/lma/run-1-fix", false, false); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden when protection unverified, got %v", err)
	}

	// Agent on bypass list fails closed.
	bypass := repo
	bypass.Protection.AgentOnBypassList = true
	if err := gitprovider.ValidatePushTarget(bypass, "run-1", "refs/heads/lma/run-1-fix", false, false); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden when agent on bypass list, got %v", err)
	}

	// Secret scan & CI workflow edit rejection.
	if err := gitprovider.ValidateCandidateTreeForPublish(map[string][]byte{
		".github/workflows/deploy.yml": []byte("name: evil\n"),
	}, "ok"); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden for .github/workflows edit, got %v", err)
	}
	if err := gitprovider.ValidateCandidateTreeForPublish(map[string][]byte{
		"config.go": []byte("const tok = \"LMA_CANARY_TOKEN_abc123\"\n"),
	}, "ok"); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden for canary secret in file, got %v", err)
	}
}

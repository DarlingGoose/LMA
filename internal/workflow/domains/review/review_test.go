package review_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/domains/gitprovider"
	"github.com/DarlingGoose/lma/internal/workflow/domains/review"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	"github.com/DarlingGoose/lma/internal/workflow/template"
)

type allowGrant struct{ ok bool }

func (a allowGrant) Authorize(_ context.Context, _ reliability.AuthContext, _ workflow.Scope, _, _ string) error {
	if !a.ok {
		return errors.New("denied")
	}
	return nil
}

func TestReviewValidationAnchorsDeduplicationCIAndStaleHeadPublication(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	snap := gitprovider.PRSnapshot{
		Repo: gitprovider.RepositoryMeta{ImmutableID: "repo-1", Owner: "acme", Name: "app"},
		PR: gitprovider.PullRequest{
			Number:     7,
			BaseSHA:    "base1111",
			HeadSHA:    "head2222",
			HeadBranch: "contrib/fix",
			IsFork:     true,
		},
		ChangedFiles: []gitprovider.PRFileChange{
			{Path: "auth/login.go", Status: "modified"},
			{Path: "assets/logo.png", Status: "added", Binary: true},
		},
		FilesAtHead: map[string]string{
			"auth/login.go": "package auth\nfunc Login(u, p string) bool {\n\treturn p == \"\"\n}\n",
		},
		Checks: []gitprovider.CheckRunStatus{
			{Name: "unit-tests", CommitSHA: "head2222", Status: "completed", Conclusion: "success"},
			{Name: "old-lint", CommitSHA: "old0000", Status: "completed", Conclusion: "success"}, // stale SHA!
			{Name: "e2e", CommitSHA: "head2222", Status: "in_progress"},                         // pending!
		},
		IncompleteDiff: true,
	}

	candidates := []review.ReviewFinding{
		// Valid reproducible defect
		{
			Path:              "auth/login.go",
			StartLine:         3,
			EndLine:           3,
			Category:          "security",
			Severity:          "critical",
			Issue:             "Empty password bypasses authentication",
			FailureScenario:   "Any caller passing empty password authenticates",
			SourceEvidenceIDs: []string{"ev-1"},
			Status:            review.StatusReproducibleDefect,
		},
		// Exact duplicate of finding #1 -> deduplicated
		{
			Path:              "auth/login.go",
			StartLine:         3,
			EndLine:           3,
			Category:          "security",
			Severity:          "critical",
			Issue:             "Duplicate",
			FailureScenario:   "Dup",
			SourceEvidenceIDs: []string{"ev-1"},
			Status:            review.StatusReproducibleDefect,
		},
		// Fabricated file path -> rejected
		{
			Path:              "nonexistent/file.go",
			StartLine:         1,
			Category:          "correctness",
			Severity:          "high",
			Issue:             "Hallucinated file",
			SourceEvidenceIDs: []string{"ev-2"},
			Status:            review.StatusSourceSupportedConcern,
		},
		// Out-of-bounds line number -> rejected
		{
			Path:              "auth/login.go",
			StartLine:         999,
			Category:          "correctness",
			Severity:          "medium",
			Issue:             "Invalid line",
			SourceEvidenceIDs: []string{"ev-3"},
			Status:            review.StatusSourceSupportedConcern,
		},
		// Missing source evidence -> rejected
		{
			Path:      "auth/login.go",
			StartLine: 2,
			Category:  "style",
			Severity:  "low",
			Issue:     "No evidence",
			Status:    review.StatusUnverifiedHypothesis,
		},
	}

	report := review.ValidateFindings(snap, candidates, nil, now)
	if len(report.AcceptedFindings) != 1 {
		t.Fatalf("expected 1 accepted finding, got %d (%+v)", len(report.AcceptedFindings), report.AcceptedFindings)
	}
	if len(report.RejectedFindings) != 3 {
		t.Fatalf("expected 3 rejected findings, got %d (%v)", len(report.RejectedFindings), report.RejectedFindings)
	}
	if report.DuplicateCount != 1 {
		t.Fatalf("expected 1 duplicate skipped, got %d", report.DuplicateCount)
	}
	if report.CISummary.AllGreen || len(report.CISummary.StaleSHAChecks) != 1 || len(report.CISummary.PendingChecks) != 1 {
		t.Fatalf("stale/pending CI must not count as all green: %+v", report.CISummary)
	}
	if !report.IncompleteDiff || len(report.UncheckedScope) != 1 {
		t.Fatalf("expected incomplete diff & binary file in unchecked scope: %+v", report)
	}

	// Verify corrective handoff refuses to directly mutate external contributor PR branch.
	handoff := review.PlanCorrectiveHandoff(snap.PR, "run-1")
	if handoff.AllowedDirectBranchUpdate {
		t.Fatalf("must never directly update external contributor PR branch")
	}

	// Test publication: separate grant required, stale head blocked, post-timeout reconciled.
	mockProv := gitprovider.NewMockGitProvider("github", nil)
	mockProv.SeedPRSnapshot(snap)
	approvals := security.NewApprovalStore(nil)
	mutations := security.NewMutationLedger(nil)
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}

	// Denied without review publication grant.
	svcDenied := review.NewReviewService(mockProv, approvals, mutations, allowGrant{ok: false})
	if _, err := svcDenied.PublishValidatedReview(ctx, nil, scope, "run-1", "pub-1", "att-1", report, "any", 1); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden without publication grant, got %v", err)
	}

	svc := review.NewReviewService(mockProv, approvals, mutations, allowGrant{ok: true})

	// Issue single-use approval & test post-timeout reconciliation.
	argsBytes, _ := json.Marshal(map[string]any{
		"repo_id":       "repo-1",
		"pr_number":     7,
		"head_sha":      "head2222",
		"comment_count": 1,
	})
	argsHash, _ := security.ComputeArgsHash(argsBytes)
	app, _ := approvals.Request(security.ApprovalBinding{
		PrincipalID: "u1", ProjectID: "proj-1", RunID: "run-1", TaskID: "pub-1", AttemptID: "att-1",
		CapabilityID: "pr.review.create", CapabilityVersion: "1", NormalizedArgsHash: argsHash,
		Target: "repo-1#7", PolicyRevision: 1,
	}, "publish review", time.Minute)
	_, _ = approvals.Decide(app.ID, "u1", true)

	mockProv.SimulateReviewTimeout = true
	rec, err := svc.PublishValidatedReview(ctx, nil, scope, "run-1", "pub-1", "att-1", report, app.ID, 1)
	if err != nil {
		t.Fatalf("expected post-timeout review reconciliation to succeed, got %v", err)
	}
	if rec.Event != "COMMENT" || rec.CommentCount != 1 {
		t.Fatalf("unexpected review receipt: %+v", rec)
	}

	// Stale head SHA blocks publication.
	snap.PR.HeadSHA = "head3333_newer"
	mockProv.SeedPRSnapshot(snap)
	if _, err := svc.PublishValidatedReview(ctx, nil, scope, "run-1", "pub-2", "att-1", report, "unused", 1); workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("expected conflict on stale PR head, got %v", err)
	}

	// Verify reusable CodeReviewTemplate compiles cleanly through generic template compiler.
	def := review.CodeReviewTemplate()
	if _, _, err := template.CompileToPlan(ctx, nil, scope, "run-tpl", def, map[string]any{"repo_id": "repo-1", "pr_number": 7}, nil, engine.DefaultDAGLimits(), now); err != nil {
		t.Fatalf("CodeReviewTemplate failed to compile: %v", err)
	}
}

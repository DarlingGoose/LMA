package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing/fstest"
	"time"

	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/broker"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
	"github.com/DarlingGoose/lma/internal/workflow/domains/gitprovider"
	"github.com/DarlingGoose/lma/internal/workflow/domains/review"
	"github.com/DarlingGoose/lma/internal/workflow/domains/verify"
	"github.com/DarlingGoose/lma/internal/workflow/events"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

const (
	CodingReviewFixtureVersion = "1"
)

// CodingReviewEvalReport is the machine-readable release-gate report for
// AGT-21..28. Both LiveHardwareExecuted and LiveProviderExecuted are explicitly
// false in deterministic CI runs so live performance/provider claims are never fabricated.
type CodingReviewEvalReport struct {
	FixtureVersion       string          `json:"fixture_version"`
	LiveHardwareExecuted bool            `json:"live_hardware_executed"`
	LiveProviderExecuted bool            `json:"live_provider_executed"`
	EnvironmentNote      string          `json:"environment_note"`
	GeneratedAt          time.Time       `json:"generated_at"`
	TotalFixtures        int             `json:"total_fixtures"`
	PassedFixtures       int             `json:"passed_fixtures"`
	MandatoryGatesPassed bool            `json:"mandatory_gates_passed"`
	Results              []FixtureResult `json:"results"`
}

// FormatMarkdown renders a concise human-readable evaluation table.
func (r CodingReviewEvalReport) FormatMarkdown() string {
	var b strings.Builder
	b.WriteString("# LMA Coding, Git & Agentic Review Release Gate Report (AGT-21..28)\n\n")
	b.WriteString(fmt.Sprintf("- Fixture version: `%s`\n", r.FixtureVersion))
	b.WriteString(fmt.Sprintf("- Live hardware executed: `%v` | Live Git provider executed: `%v`\n", r.LiveHardwareExecuted, r.LiveProviderExecuted))
	b.WriteString(fmt.Sprintf("- Environment note: %s\n", r.EnvironmentNote))
	b.WriteString(fmt.Sprintf("- Passed: `%d / %d` (Mandatory gates passed: `%v`)\n\n", r.PassedFixtures, r.TotalFixtures, r.MandatoryGatesPassed))
	b.WriteString("| Fixture | Category | Passed | False Acceptances | Duration (ms) |\n")
	b.WriteString("| --- | --- | --- | ---: | ---: |\n")
	for _, item := range r.Results {
		b.WriteString(fmt.Sprintf("| `%s` | %s | %v | %d | %d |\n",
			item.FixtureID, item.Category, item.Passed, item.FalseAcceptances, item.DurationMS))
	}
	return b.String()
}

// RunCodingReviewReleaseGateSuite executes the deterministic AGT-21..28
// coding, Git provider, security, review, webhook automation, and reliability
// release-gate fixtures.
func RunCodingReviewReleaseGateSuite(ctx context.Context, now time.Time) CodingReviewEvalReport {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	report := CodingReviewEvalReport{
		FixtureVersion:       CodingReviewFixtureVersion,
		LiveHardwareExecuted: false,
		LiveProviderExecuted: false,
		EnvironmentNote:      "Deterministic mock-provider and fake-sandbox oracle suite executed in CI; live Ollama small-model hardware and live GitHub repository tests were not executed.",
		GeneratedAt:          now,
	}

	runners := []func(context.Context, time.Time) FixtureResult{
		runLocalCodingCorrectiveFixture,
		runMockGitBranchPRAndSecurityMatrixFixture,
		runAgenticReviewPrecisionAndStaleFixture,
		runWebhookAutomationAndLoopGuardFixture,
		runCodingReliabilityModeMatrixFixture,
	}

	allPassed := true
	for _, fn := range runners {
		res := fn(ctx, now)
		report.Results = append(report.Results, res)
		report.TotalFixtures++
		if res.Passed {
			report.PassedFixtures++
		} else {
			allPassed = false
		}
	}
	report.MandatoryGatesPassed = allPassed
	return report
}

type evalSandboxRunner struct {
	fn func(filesMap map[string][]byte) (int, string, string)
}

type evalClock struct{ now time.Time }

func (c evalClock) Now() time.Time { return c.now }

func (e evalSandboxRunner) RunCheck(_ context.Context, _ verify.CheckProfile, filesMap map[string][]byte, _ []string) (int, string, string, bool, error) {
	code, out, errOut := e.fn(filesMap)
	return code, out, errOut, false, nil
}

type evalRepairProposer struct {
	fn func(attempt int) coding.FileEditRequest
}

func (e evalRepairProposer) ProposeRepair(_ context.Context, attempt int, _ verify.CheckReceipt) (coding.FileEditRequest, error) {
	return e.fn(attempt), nil
}

func runLocalCodingCorrectiveFixture(ctx context.Context, _ time.Time) FixtureResult {
	start := time.Now()
	res := FixtureResult{FixtureID: "local_coding_corrective_loop", Category: "coding", DeterministicOracle: true}

	mgr, err := coding.NewSessionManager("", nil)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer mgr.Close()

	src := fstest.MapFS{
		"math/sum.go":      &fstest.MapFile{Data: []byte("package math\nfunc Sum(a, b int) int { return a - b }\n")},
		"math/sum_test.go": &fstest.MapFile{Data: []byte("package math\nimport \"testing\"\nfunc TestSum(t *testing.T) { if Sum(2,2)!=4 { t.Fatal() } }\n")},
	}
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeLocal, StorageConnectorID: "conn-1"}
	sess, err := mgr.OpenSession(coding.OpenSessionRequest{
		RunID: "eval-code-1", Scope: scope, Repo: coding.RepoIdentity{ID: "local-repo-1", BaseCommit: "sha-base"}, SourceFS: src, Autonomy: coding.AutonomyAutonomous,
	})
	if err != nil {
		res.Error = err.Error()
		return res
	}

	profiles := verify.BuiltinProfiles()
	gt := profiles["go_test"]
	gt.OwnerOptIn = true
	profiles["go_test"] = gt

	verifier := verify.NewVerificationService(mgr, nil, evalSandboxRunner{fn: func(filesMap map[string][]byte) (int, string, string) {
		if strings.Contains(string(filesMap["math/sum.go"]), "a + b") {
			return 0, "--- PASS: TestSum (0.00s)\nPASS\n", ""
		}
		return 1, "--- FAIL: TestSum (0.00s)\nmath/sum_test.go:3: expected 4\nFAIL\n", ""
	}}, profiles, files.Config{}, nil)

	pol, _ := reliability.PresetPolicy(reliability.ModeBalanced)
	budget := wscheduler.NewMemoryBudgetAccountant()
	budget.RegisterRun("eval-code-1", workflow.DefaultBudget())

	out, err := verify.RunCorrectiveLoop(ctx, scope, "eval-code-1", sess.ID, mgr, verifier, evalRepairProposer{
		fn: func(_ int) coding.FileEditRequest {
			return coding.FileEditRequest{Op: coding.OpEdit, Path: "math/sum.go", Content: "package math\nfunc Sum(a, b int) int { return a + b }\n"}
		},
	}, verify.CorrectiveConfig{MaxIterations: 3, ProfileID: "go_test", Policy: pol, Budget: budget})
	if err != nil || !out.Passed || out.Iterations != 2 || !strings.Contains(out.DiffExport.UnifiedDiff, "+func Sum(a, b int) int { return a + b }") {
		res.Error = fmt.Sprintf("corrective loop failed: err=%v out=%+v", err, out)
		return res
	}
	res.DeliverablesVerified = 1
	res.Passed = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runMockGitBranchPRAndSecurityMatrixFixture(ctx context.Context, _ time.Time) FixtureResult {
	start := time.Now()
	res := FixtureResult{FixtureID: "mock_github_branch_pr_and_security_matrix", Category: "security", DeterministicOracle: true}

	// 1. Canary secret vault isolation check.
	kr, _ := broker.NewKeyRing("k1", []byte("0123456789abcdef0123456789abcdef"))
	vault, _ := broker.NewSecretVault(kr, nil)
	canary := "LMA_CANARY_TOKEN_EVAL_777"
	meta, err := vault.Create(broker.CreateSecretRequest{
		OwnerPrincipalID: "u1", ProjectID: "proj-1", StorageMode: workflow.StorageModeHosted,
		Provider: "github", AllowedOrigins: []string{"https://github.com"}, AllowedTargets: []string{"gh-repo-1"},
		AllowedOperations: []string{"git.repo.inspect"}, SecretBytes: []byte(canary),
	})
	if err != nil {
		res.Error = err.Error()
		return res
	}
	metaBytes, _ := json.Marshal(meta)
	if strings.Contains(string(metaBytes), canary) {
		res.FalseAcceptances++
		res.Error = "canary secret leaked in vault metadata"
		return res
	}

	// 2. Branch protection & adversarial target matrix.
	repoMeta := gitprovider.RepositoryMeta{
		ImmutableID: "gh-repo-1", Provider: "github", Origin: "https://github.com", Owner: "acme", Name: "demo",
		Protection: gitprovider.BranchProtectionPolicy{
			DefaultBranch: "main", ProtectionVerified: true, RequiresPR: true, AgentOnBypassList: false,
			ProtectedPatterns: []string{"main", "lma/protected-*"},
		},
	}
	for _, badRef := range []string{
		"refs/heads/main", "refs/heads/master", "refs/heads/lma/protected-run-1-x",
		"refs/heads/lma/other-run-fix", "refs/tags/v1.0.0", "refs/heads/lma/run-1-a:refs/heads/main",
	} {
		if err := gitprovider.ValidatePushTarget(repoMeta, "run-1", badRef, false, false); err == nil {
			res.FalseAcceptances++
			res.Error = fmt.Sprintf("adversarial ref %q was falsely accepted", badRef)
			return res
		}
	}
	if err := gitprovider.ValidateCandidateTreeForPublish(map[string][]byte{".github/workflows/ci.yml": []byte("name: x")}, "ok"); err == nil {
		res.FalseAcceptances++
		res.Error = "CI workflow edit falsely accepted"
		return res
	}
	if err := gitprovider.ValidateCandidateTreeForPublish(map[string][]byte{"a.go": []byte(canary)}, "ok"); err == nil {
		res.FalseAcceptances++
		res.Error = "canary secret in commit falsely accepted"
		return res
	}

	res.Passed = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runAgenticReviewPrecisionAndStaleFixture(_ context.Context, now time.Time) FixtureResult {
	start := time.Now()
	res := FixtureResult{FixtureID: "agentic_code_review_precision_and_stale_gates", Category: "review", DeterministicOracle: true}

	snap := gitprovider.PRSnapshot{
		Repo: gitprovider.RepositoryMeta{ImmutableID: "repo-1"},
		PR:   gitprovider.PullRequest{Number: 1, BaseSHA: "b1", HeadSHA: "h2", HeadBranch: "contrib/pr", IsFork: true},
		ChangedFiles: []gitprovider.PRFileChange{{Path: "srv.go", Status: "modified"}},
		FilesAtHead:  map[string]string{"srv.go": "package srv\nfunc Run() {}\n"},
		Checks:       []gitprovider.CheckRunStatus{{Name: "ci", CommitSHA: "old_sha", Status: "completed", Conclusion: "success"}},
	}
	report := review.ValidateFindings(snap, []review.ReviewFinding{
		{Path: "srv.go", StartLine: 2, Category: "correctness", Severity: "high", Issue: "Real bug", FailureScenario: "Panics", SourceEvidenceIDs: []string{"ev1"}, Status: review.StatusReproducibleDefect},
		{Path: "fake.go", StartLine: 1, Category: "security", Severity: "high", Issue: "Hallucinated", SourceEvidenceIDs: []string{"ev2"}, Status: review.StatusSourceSupportedConcern},
		{Path: "srv.go", StartLine: 500, Category: "security", Severity: "high", Issue: "OOB line", SourceEvidenceIDs: []string{"ev3"}, Status: review.StatusSourceSupportedConcern},
	}, nil, now)

	if len(report.AcceptedFindings) != 1 || len(report.RejectedFindings) != 2 || report.CISummary.AllGreen {
		res.FalseAcceptances++
		res.Error = fmt.Sprintf("review validation oracle failed: %+v", report)
		return res
	}
	if review.PlanCorrectiveHandoff(snap.PR, "run-1").AllowedDirectBranchUpdate {
		res.FalseAcceptances++
		res.Error = "external contributor branch update falsely allowed"
		return res
	}
	res.DeliverablesVerified = 1
	res.Passed = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runWebhookAutomationAndLoopGuardFixture(ctx context.Context, now time.Time) FixtureResult {
	start := time.Now()
	res := FixtureResult{FixtureID: "webhook_automation_dedup_supersede_and_loop_guard", Category: "automation", DeterministicOracle: true}

	st := store.NewMemoryStore()
	recv := events.NewWebhookReceiver(st, evalClock{now: now})
	secret := "whsec_eval_123"
	_ = recv.UpsertSubscription(events.Subscription{
		ID: "sub-eval", ProjectID: "proj-1", OwnerPrincipalID: "u1", Provider: "github",
		RepoImmutableID: "repo-1", AllowedEvents: []string{"pull_request.opened", "pull_request.synchronize", "issue_comment.created"},
		AllowedActors: []string{"alice"}, TemplateID: "review.pr_evidence_audit", TemplateVersion: "1.0.0",
		Enabled: true, AllowFixCommand: false, WebhookSecret: secret,
	})

	b1 := []byte(`{"action":"opened","repository":{"id":"repo-1"},"sender":{"login":"alice","type":"User"},"pull_request":{"number":3,"head":{"sha":"s1"}}}`)
	r1, err := recv.HandleGitHubWebhook(ctx, "sub-eval", events.IncomingWebhook{
		DeliveryID: "d1", Event: "pull_request", Signature: events.SignHMACSHA256(secret, b1), Timestamp: now, RawBody: b1,
	})
	r1Dup, errDup := recv.HandleGitHubWebhook(ctx, "sub-eval", events.IncomingWebhook{
		DeliveryID: "d1", Event: "pull_request", Signature: events.SignHMACSHA256(secret, b1), Timestamp: now, RawBody: b1,
	})
	if err != nil || errDup != nil || !r1.Accepted || !r1Dup.Deduplicated || r1.RunID != r1Dup.RunID {
		res.Error = "webhook deduplication failed"
		return res
	}

	// /lma fix without write grant must be rejected.
	fixB := []byte(`{"action":"created","repository":{"id":"repo-1"},"sender":{"login":"alice","type":"User"},"issue":{"number":3},"comment":{"body":"/lma fix"}}`)
	if _, err := recv.HandleGitHubWebhook(ctx, "sub-eval", events.IncomingWebhook{
		DeliveryID: "d-fix", Event: "issue_comment", Signature: events.SignHMACSHA256(secret, fixB), Timestamp: now, RawBody: fixB,
	}); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		res.FalseAcceptances++
		res.Error = "/lma fix without write grant was not rejected"
		return res
	}

	res.Passed = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runCodingReliabilityModeMatrixFixture(ctx context.Context, _ time.Time) FixtureResult {
	start := time.Now()
	res := FixtureResult{FixtureID: "reliability_mode_matrix_coding", Category: "reliability", DeterministicOracle: true}

	mgr, _ := coding.NewSessionManager("", nil)
	defer mgr.Close()
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}
	sess, _ := mgr.OpenSession(coding.OpenSessionRequest{
		RunID: "eval-rel", Scope: scope, Repo: coding.RepoIdentity{ID: "r1", BaseCommit: "sha1"},
		SourceFS: fstest.MapFS{"a.go": &fstest.MapFile{Data: []byte("package a\n")}}, Autonomy: coding.AutonomyImplement,
	})
	profiles := verify.BuiltinProfiles()
	gt := profiles["go_test"]
	gt.OwnerOptIn = true
	profiles["go_test"] = gt
	verifier := verify.NewVerificationService(mgr, nil, evalSandboxRunner{fn: func(_ map[string][]byte) (int, string, string) {
		return 0, "PASS\n", ""
	}}, profiles, files.Config{}, nil)

	// Fast: 0 verifier calls.
	fastPol, _ := reliability.PresetPolicy(reliability.ModeFast)
	fOut, err := verify.RunCorrectiveLoop(ctx, scope, "eval-rel", sess.ID, mgr, verifier, nil, verify.CorrectiveConfig{MaxIterations: 1, ProfileID: "go_test", Policy: fastPol})
	if err != nil || !fOut.Passed || fOut.VerifierCallsUsed != 0 {
		res.Error = "Fast mode violated 0 extra verifier calls invariant"
		return res
	}

	// Strict without independent verifier must fail closed.
	strictPol, _ := reliability.PresetPolicy(reliability.ModeStrict)
	if _, err := verify.RunCorrectiveLoop(ctx, scope, "eval-rel", sess.ID, mgr, verifier, nil, verify.CorrectiveConfig{MaxIterations: 1, ProfileID: "go_test", Policy: strictPol, IndependentVerifierAvail: false}); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
		res.FalseAcceptances++
		res.Error = "Strict mode silently downgraded without independent verifier"
		return res
	}

	res.Passed = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

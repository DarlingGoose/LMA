package verify_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
	"github.com/DarlingGoose/lma/internal/workflow/domains/verify"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

type fakeSandboxRunner struct {
	run func(ctx context.Context, profile verify.CheckProfile, filesMap map[string][]byte, dockerArgs []string) (int, string, string, bool, error)
}

func (f fakeSandboxRunner) RunCheck(ctx context.Context, profile verify.CheckProfile, filesMap map[string][]byte, dockerArgs []string) (int, string, string, bool, error) {
	return f.run(ctx, profile, filesMap, dockerArgs)
}

type fakeRepairProposer struct {
	propose func(ctx context.Context, attempt int, lastReceipt verify.CheckReceipt) (coding.FileEditRequest, error)
}

func (f fakeRepairProposer) ProposeRepair(ctx context.Context, attempt int, lastReceipt verify.CheckReceipt) (coding.FileEditRequest, error) {
	return f.propose(ctx, attempt, lastReceipt)
}

func TestCorrectiveCodingLoopFailureRepairAndReceiptVerification(t *testing.T) {
	ctx := context.Background()
	mgr, err := coding.NewSessionManager("", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	src := fstest.MapFS{
		"calc/add.go":      &fstest.MapFile{Data: []byte("package calc\nfunc Add(a, b int) int { return a - b }\n")},
		"calc/add_test.go": &fstest.MapFile{Data: []byte("package calc\nimport \"testing\"\nfunc TestAdd(t *testing.T) { if Add(2, 3) != 5 { t.Fatal(\"want 5\") } }\n")},
	}
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeLocal, StorageConnectorID: "conn-1"}
	sess, err := mgr.OpenSession(coding.OpenSessionRequest{
		RunID: "run-1", Scope: scope, Repo: coding.RepoIdentity{ID: "repo-1", BaseCommit: "base-sha"}, SourceFS: src, Autonomy: coding.AutonomyAutonomous,
	})
	if err != nil {
		t.Fatal(err)
	}

	profiles := verify.BuiltinProfiles()
	goTest := profiles["go_test"]
	goTest.OwnerOptIn = true
	profiles["go_test"] = goTest

	var capturedDockerArgs []string
	runner := fakeSandboxRunner{run: func(_ context.Context, _ verify.CheckProfile, filesMap map[string][]byte, dockerArgs []string) (int, string, string, bool, error) {
		capturedDockerArgs = dockerArgs
		if strings.Contains(string(filesMap["calc/add.go"]), "return a + b") {
			return 0, "--- PASS: TestAdd (0.00s)\nPASS\n", "", false, nil
		}
		return 1, "--- FAIL: TestAdd (0.00s)\ncalc/add_test.go:3: want 5\nFAIL\n", "", false, nil
	}}

	verifier := verify.NewVerificationService(mgr, nil, runner, profiles, files.Config{}, nil)
	proposer := fakeRepairProposer{propose: func(_ context.Context, _ int, lastReceipt verify.CheckReceipt) (coding.FileEditRequest, error) {
		if len(lastReceipt.Diagnostics) == 0 || lastReceipt.Diagnostics[0].Path != "calc/add_test.go" {
			t.Errorf("expected normalized diagnostic for calc/add_test.go, got %+v", lastReceipt.Diagnostics)
		}
		return coding.FileEditRequest{
			Op:      coding.OpEdit,
			Path:    "calc/add.go",
			Content: "package calc\nfunc Add(a, b int) int { return a + b }\n",
		}, nil
	}}

	balPol, _ := reliability.PresetPolicy(reliability.ModeBalanced)
	budget := wscheduler.NewMemoryBudgetAccountant()
	budget.RegisterRun("run-1", workflow.DefaultBudget())

	res, err := verify.RunCorrectiveLoop(ctx, scope, "run-1", sess.ID, mgr, verifier, proposer, verify.CorrectiveConfig{
		MaxIterations: 3,
		ProfileID:     "go_test",
		Policy:        balPol,
		Budget:        budget,
	})
	if err != nil {
		t.Fatalf("RunCorrectiveLoop failed: %v", err)
	}
	if !res.Passed || res.Iterations != 2 || res.FinalRevision != 2 {
		t.Fatalf("expected pass on iteration 2 rev 2, got %+v", res)
	}
	if len(res.Receipts) != 2 || res.Receipts[0].Outcome != verify.CheckFailed || res.Receipts[1].Outcome != verify.CheckPassed {
		t.Fatalf("unexpected receipts: %+v", res.Receipts)
	}
	if res.Receipts[1].TestsPassed == nil || *res.Receipts[1].TestsPassed != 1 {
		t.Fatalf("expected parsed TestsPassed=1, got %v", res.Receipts[1].TestsPassed)
	}
	// Verify hardened sandbox args from internal/files.
	joinedArgs := strings.Join(capturedDockerArgs, " ")
	for _, must := range []string{"--network=none", "--read-only", "--cap-drop=ALL", "--user=65534:65534"} {
		if !strings.Contains(joinedArgs, must) {
			t.Fatalf("expected hardened docker arg %q in %s", must, joinedArgs)
		}
	}
}

func TestVerificationApprovalReuseStaleRevisionTimeoutUnavailableAndModeMatrix(t *testing.T) {
	ctx := context.Background()
	mgr, err := coding.NewSessionManager("", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	src := fstest.MapFS{"main.go": &fstest.MapFile{Data: []byte("package main\n")}}
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted, StorageConnectorID: "conn-1"}
	sess, _ := mgr.OpenSession(coding.OpenSessionRequest{
		RunID: "r1", Scope: scope, Repo: coding.RepoIdentity{ID: "repo-1", BaseCommit: "sha1"}, SourceFS: src, Autonomy: coding.AutonomyImplement,
	})

	approvals := security.NewApprovalStore(nil)
	profiles := verify.BuiltinProfiles() // OwnerOptIn == false by default

	// 1. Missing approval is blocked.
	vNoRunner := verify.NewVerificationService(mgr, approvals, nil, profiles, files.Config{}, nil)
	if rec, err := vNoRunner.RunCheck(ctx, scope, verify.CheckRequest{
		RunID: "r1", TaskID: "t1", AttemptID: "a1", SessionID: sess.ID, ProfileID: "go_test", ExpectedSessionRevision: 1, PolicyRevision: 1,
	}); workflow.CodeOf(err) != workflow.ErrCodeApprovalRequired || rec.Outcome != verify.CheckBlocked {
		t.Fatalf("expected approval_required & blocked, got err=%v outcome=%s", err, rec.Outcome)
	}

	// Issue single-use approval bound to exact args.
	argsBytes, _ := json.Marshal(map[string]any{
		"session_id": sess.ID,
		"profile_id": "go_test",
		"command":    profiles["go_test"].Command,
		"revision":   1,
	})
	argsHash, _ := security.ComputeArgsHash(argsBytes)
	binding := security.ApprovalBinding{
		PrincipalID: "u1", ProjectID: "proj-1", RunID: "r1", TaskID: "t1", AttemptID: "a1",
		CapabilityID: "verify.check.run", CapabilityVersion: "1", NormalizedArgsHash: argsHash,
		Target: "conn-1", PolicyRevision: 1,
	}
	app, _ := approvals.Request(binding, "run go_test", time.Minute)
	_, _ = approvals.Decide(app.ID, "u1", true)

	// 2. First use succeeds (but nil runner reports unavailable, NOT passed).
	rec, err := vNoRunner.RunCheck(ctx, scope, verify.CheckRequest{
		RunID: "r1", TaskID: "t1", AttemptID: "a1", SessionID: sess.ID, ProfileID: "go_test", ExpectedSessionRevision: 1, ApprovalID: app.ID, PolicyRevision: 1,
	})
	if err != nil || rec.Outcome != verify.CheckUnavailable {
		t.Fatalf("expected unavailable for nil runner, got err=%v outcome=%s", err, rec.Outcome)
	}

	// 3. Approval reuse is denied.
	if _, err := vNoRunner.RunCheck(ctx, scope, verify.CheckRequest{
		RunID: "r1", TaskID: "t1", AttemptID: "a1", SessionID: sess.ID, ProfileID: "go_test", ExpectedSessionRevision: 1, ApprovalID: app.ID, PolicyRevision: 1,
	}); err == nil {
		t.Fatalf("expected approval reuse denial")
	}

	// 4. Stale revision is denied.
	if _, err := vNoRunner.RunCheck(ctx, scope, verify.CheckRequest{
		RunID: "r1", TaskID: "t1", AttemptID: "a1", SessionID: sess.ID, ProfileID: "go_test", ExpectedSessionRevision: 99, PolicyRevision: 1,
	}); workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("expected conflict for stale revision, got %v", err)
	}

	// 5. Mode matrix: Fast adds 0 verifier calls; Strict fails closed without independent verifier; Off still catches test weakening.
	optProfiles := verify.BuiltinProfiles()
	gt := optProfiles["go_test"]
	gt.OwnerOptIn = true
	optProfiles["go_test"] = gt

	passRunner := fakeSandboxRunner{run: func(_ context.Context, _ verify.CheckProfile, _ map[string][]byte, _ []string) (int, string, string, bool, error) {
		return 0, "PASS\n", "", false, nil
	}}
	vPass := verify.NewVerificationService(mgr, nil, passRunner, optProfiles, files.Config{}, nil)

	fastPol, _ := reliability.PresetPolicy(reliability.ModeFast)
	fastRes, err := verify.RunCorrectiveLoop(ctx, scope, "r1", sess.ID, mgr, vPass, nil, verify.CorrectiveConfig{
		MaxIterations: 1, ProfileID: "go_test", Policy: fastPol,
	})
	if err != nil || !fastRes.Passed || fastRes.VerifierCallsUsed != 0 {
		t.Fatalf("Fast mode must pass with 0 verifier calls, got err=%v res=%+v", err, fastRes)
	}

	strictPol, _ := reliability.PresetPolicy(reliability.ModeStrict)
	if _, err := verify.RunCorrectiveLoop(ctx, scope, "r1", sess.ID, mgr, vPass, nil, verify.CorrectiveConfig{
		MaxIterations: 1, ProfileID: "go_test", Policy: strictPol, IndependentVerifierAvail: false,
	}); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
		t.Fatalf("Strict mode without independent verifier must fail closed, got %v", err)
	}

	// Test weakening detection (t.Skip) flags even in Off mode!
	if _, err := mgr.ApplyEdit(scope, sess.ID, coding.FileEditRequest{
		Op: coding.OpCreate, Path: "foo_test.go", ExpectedSessionRevision: 1,
		Content: "package main\nimport \"testing\"\nfunc TestFoo(t *testing.T) { t.Skip(\"skip\") }\n",
	}); err != nil {
		t.Fatal(err)
	}
	offPol, _ := reliability.PresetPolicy(reliability.ModeOff)
	offRes, err := verify.RunCorrectiveLoop(ctx, scope, "r1", sess.ID, mgr, vPass, nil, verify.CorrectiveConfig{
		MaxIterations: 1, ProfileID: "go_test", Policy: offPol,
	})
	if err != nil || offRes.Passed || len(offRes.TestWeakeningWarnings) == 0 {
		t.Fatalf("Off mode must still flag test weakening, got err=%v res=%+v", err, offRes)
	}

	// 6. Timeout and stagnation detection.
	timeoutRunner := fakeSandboxRunner{run: func(_ context.Context, _ verify.CheckProfile, _ map[string][]byte, _ []string) (int, string, string, bool, error) {
		return -1, "", "deadline exceeded", true, nil
	}}
	vTO := verify.NewVerificationService(mgr, nil, timeoutRunner, optProfiles, files.Config{}, nil)
	toRes, _ := verify.RunCorrectiveLoop(ctx, scope, "r1", sess.ID, mgr, vTO, fakeRepairProposer{
		propose: func(_ context.Context, attempt int, _ verify.CheckReceipt) (coding.FileEditRequest, error) {
			return coding.FileEditRequest{Op: coding.OpEdit, Path: "main.go", Content: fmt.Sprintf("package main\n// try %d\n", attempt)}, nil
		},
	}, verify.CorrectiveConfig{MaxIterations: 3, ProfileID: "go_test", Policy: fastPol})
	if toRes.Passed || toRes.Receipts[0].Outcome != verify.CheckTimedOut {
		t.Fatalf("expected timed_out receipt, got %+v", toRes)
	}
}

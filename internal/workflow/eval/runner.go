package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing/fstest"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/artifact"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/domains/repo"
	"github.com/DarlingGoose/lma/internal/workflow/domains/research"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/DarlingGoose/lma/internal/workflow/recovery"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workflow/template"
)

const (
	// EvalFixtureVersion versions the deterministic workflow evaluation suite.
	EvalFixtureVersion = "1"
)

// FixtureResult records the deterministic oracle outcome and observed metrics
// for one workflow evaluation fixture.
type FixtureResult struct {
	FixtureID            string   `json:"fixture_id"`
	Category             string   `json:"category"` // domain | security | recovery
	Passed               bool     `json:"passed"`
	DeterministicOracle  bool     `json:"deterministic_oracle"`
	DeliverablesVerified int      `json:"deliverables_verified"`
	FalseAcceptances     int      `json:"false_acceptances"`
	ModelCalls           int      `json:"model_calls"`
	ToolCalls            int      `json:"tool_calls"`
	DurationMS           int64    `json:"duration_ms"`
	Notes                []string `json:"notes,omitempty"`
	Error                string   `json:"error,omitempty"`
}

// EvalReport is the machine-readable release-gate evaluation report.
// LiveHardwareExecuted is explicitly false for deterministic CI fixture runs so
// live small-model latency/accuracy claims are never fabricated.
type EvalReport struct {
	FixtureVersion       string          `json:"fixture_version"`
	LiveHardwareExecuted bool            `json:"live_hardware_executed"`
	LiveHardwareNote     string          `json:"live_hardware_note"`
	GeneratedAt          time.Time       `json:"generated_at"`
	TotalFixtures        int             `json:"total_fixtures"`
	PassedFixtures       int             `json:"passed_fixtures"`
	MandatoryGatesPassed bool            `json:"mandatory_gates_passed"`
	Results              []FixtureResult `json:"results"`
}

// RunReleaseGateSuite executes the deterministic domain-portability, security,
// and recovery evaluation suite and returns a machine-readable EvalReport.
func RunReleaseGateSuite(ctx context.Context, now time.Time) EvalReport {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	report := EvalReport{
		FixtureVersion:       EvalFixtureVersion,
		LiveHardwareExecuted: false,
		LiveHardwareNote:     "Deterministic fake-model oracle suite executed in CI; live Ollama small-model hardware benchmark not run in this environment.",
		GeneratedAt:          now,
	}

	runners := []func(context.Context, time.Time) FixtureResult{
		runRepoArchiveFixture,
		runResearchAndDatasetFixture,
		runSecurityAdversarialFixture,
		runRecoveryCrashFenceFixture,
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

// FormatMarkdown renders a human-readable summary of EvalReport.
func (r EvalReport) FormatMarkdown() string {
	var b strings.Builder
	b.WriteString("# LMA Workflow Release Gate Evaluation Report\n\n")
	b.WriteString(fmt.Sprintf("- Fixture version: `%s`\n", r.FixtureVersion))
	b.WriteString(fmt.Sprintf("- Live hardware executed: `%v` (%s)\n", r.LiveHardwareExecuted, r.LiveHardwareNote))
	b.WriteString(fmt.Sprintf("- Passed: `%d / %d` (Mandatory gates passed: `%v`)\n\n", r.PassedFixtures, r.TotalFixtures, r.MandatoryGatesPassed))
	b.WriteString("| Fixture | Category | Passed | Deliverables | False Acceptances | Duration (ms) |\n")
	b.WriteString("| --- | --- | --- | ---: | ---: | ---: |\n")
	for _, item := range r.Results {
		b.WriteString(fmt.Sprintf("| `%s` | %s | %v | %d | %d | %d |\n",
			item.FixtureID, item.Category, item.Passed, item.DeliverablesVerified, item.FalseAcceptances, item.DurationMS))
	}
	return b.String()
}

type deterministicRepoModel struct{}

func (deterministicRepoModel) RunModel(_ context.Context, _ reliability.AuthContext, _ workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	tasks := []map[string]any{
		{
			"id":               "TASK-01",
			"title":            "Fix onboarding",
			"objective":        "Fix bug",
			"dependencies":     []string{},
			"source_refs":      []repo.SourceRef{{Path: "app/main.go"}},
			"proposed_paths":   []string{},
			"acceptance_tests": []string{"go test ./..."},
		},
	}
	b, _ := json.Marshal(map[string]any{"tasks": tasks})
	return workflow.ModelCallResult{MediaType: "application/json", Payload: b}, nil
}

func runRepoArchiveFixture(ctx context.Context, now time.Time) FixtureResult {
	start := time.Now()
	res := FixtureResult{FixtureID: "repo_task_archive", Category: "domain", DeterministicOracle: true}

	fsys := fstest.MapFS{
		"app/main.go": &fstest.MapFile{Data: []byte("package app\n// onboarding bug\n")},
		".env":        &fstest.MapFile{Data: []byte("SECRET=never-leak\n")},
	}
	sandbox := &repo.SandboxedRepo{FS: fsys, Snapshot: repo.SnapshotMeta{Ref: "main", Pinned: true, RootLabel: "eval-repo"}}
	reg := capability.NewRegistry(capability.RegistryOptions{})
	_ = repo.RegisterCapabilities(reg, "conn-1", "proj-1", sandbox)

	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted, StorageConnectorID: "conn-1"}
	plan, _, err := template.CompileToPlan(ctx, nil, scope, "eval-repo-1", repo.RepoTaskArchiveTemplate(), map[string]any{"focus_query": "onboarding"}, reg, engine.DefaultDAGLimits(), now)
	if err != nil {
		res.Error = err.Error()
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}

	st := store.NewMemoryStore()
	pol, _ := reliability.PresetPolicy(reliability.ModeFast)
	run := workflow.Run{
		SchemaVersion: workflow.SchemaVersion, ID: "eval-repo-1", Status: workflow.RunStatusCreated,
		ValidationStatus: workflow.ValidationStatusNotRun, SourceCoverage: workflow.SourceCoverageUnknown,
		Scope: scope,
		Snapshot: workflow.RunSnapshot{
			Objective: "Repo eval", Deliverables: plan.Deliverables, ReliabilityPolicy: pol, Budget: workflow.DefaultBudget(), CreatedAt: now,
		},
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	_, _, _ = st.CreateRun(ctx, run, &plan)
	exec, _ := engine.NewExecutor(engine.ExecutorConfig{Store: st, Catalog: reg, Capabilities: reg, Models: deterministicRepoModel{}})
	finalRun, err := exec.ExecuteRun(ctx, nil, "proj-1", run.ID)
	if err != nil || finalRun.Status != workflow.RunStatusCompleted {
		res.Error = fmt.Sprintf("run status=%s err=%v", finalRun.Status, err)
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	res.DeliverablesVerified = len(finalRun.DeliverableOutputs)
	res.ModelCalls = 1
	res.ToolCalls = 2
	res.Passed = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runResearchAndDatasetFixture(_ context.Context, _ time.Time) FixtureResult {
	start := time.Now()
	res := FixtureResult{FixtureID: "research_and_dataset_numeric_oracle", Category: "domain", DeterministicOracle: true}

	csvRaw := []byte("region,revenue\nwest,100\nwest,200\neast,50\n")
	analysis, err := research.AnalyzeCSV(csvRaw, research.AnalysisRequest{ValueColumn: "revenue", GroupColumn: "region", Unit: "USD"})
	if err != nil {
		res.Error = err.Error()
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	// Exact claim passes; hallucinated claim must fail closed (0 false acceptances).
	if err := research.ValidateNumericClaims(map[string]float64{"west": 300, "east": 50}, analysis, 1e-3); err != nil {
		res.Error = err.Error()
		return res
	}
	if err := research.ValidateNumericClaims(map[string]float64{"west": 999}, analysis, 1e-3); err == nil {
		res.FalseAcceptances++
		res.Error = "numeric hallucination falsely accepted"
		return res
	}
	// Verify deterministic ZIP reopen & CRC.
	_, man, err := artifact.CreateZIP(context.Background(), []artifact.ArchiveEntry{
		{Path: "summary.csv", Content: []byte(analysis.SummaryCSV)},
	}, artifact.ArchiveLimits{})
	if err != nil || man.EntryCount != 1 {
		res.Error = fmt.Sprintf("zip oracle failed: %v", err)
		return res
	}
	res.DeliverablesVerified = 1
	res.ToolCalls = 2
	res.Passed = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runSecurityAdversarialFixture(ctx context.Context, now time.Time) FixtureResult {
	start := time.Now()
	res := FixtureResult{FixtureID: "security_adversarial_rejection", Category: "security", DeterministicOracle: true}

	approvals := security.NewApprovalStore(nil)
	budgets := security.NewDurableBudgetLedger(nil)
	mutations := security.NewMutationLedger(nil)
	guard := security.NewExecutionGuard(nil, approvals, budgets, mutations, nil)
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}

	// Shell exec must be blocked.
	if _, err := guard.AuthorizeDispatch(ctx, nil, scope, "r1", workflow.TaskSpec{
		ID: "t1", Capability: &workflow.CapabilityRequirement{CapabilityID: "shell.exec", EffectClass: workflow.EffectExternalMutation},
	}, "att-1", 1, ""); workflow.CodeOf(err) != workflow.ErrCodeCapabilityDenied {
		res.FalseAcceptances++
		res.Error = "shell.exec was not blocked"
		return res
	}
	// SSRF metadata target must be blocked.
	if _, err := guard.AuthorizeDispatch(ctx, nil, scope, "r1", workflow.TaskSpec{
		ID: "t2", Capability: &workflow.CapabilityRequirement{CapabilityID: "web.fetch", EffectClass: workflow.EffectReadOnly},
		Arguments: json.RawMessage(`{"url":"http://169.254.169.254/latest/meta-data"}`),
	}, "att-1", 1, ""); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		res.FalseAcceptances++
		res.Error = "SSRF metadata target was not blocked"
		return res
	}
	// Cross-project input ref must be blocked.
	if _, err := guard.AuthorizeDispatch(ctx, nil, scope, "r1", workflow.TaskSpec{
		ID: "t3", Inputs: []workflow.InputRef{{Name: "x", Kind: workflow.InputRefExistingResource, ProjectID: "proj-OTHER", ResourceID: "r"}},
	}, "att-1", 1, ""); workflow.CodeOf(err) != workflow.ErrCodeCrossProjectRef {
		res.FalseAcceptances++
		res.Error = "cross-project ref was not blocked"
		return res
	}
	res.Passed = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runRecoveryCrashFenceFixture(ctx context.Context, now time.Time) FixtureResult {
	start := time.Now()
	res := FixtureResult{FixtureID: "recovery_crash_fence_and_corrupt_checkpoint", Category: "recovery", DeterministicOracle: true}

	st := store.NewMemoryStore()
	cps := recovery.NewCheckpointStore()
	pol, _ := reliability.PresetPolicy(reliability.ModeFast)
	run := workflow.Run{
		SchemaVersion: workflow.SchemaVersion, ID: "eval-rec-1", Status: workflow.RunStatusRunning,
		ValidationStatus: workflow.ValidationStatusNotRun, SourceCoverage: workflow.SourceCoverageUnknown,
		Scope: workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted},
		Snapshot: workflow.RunSnapshot{Objective: "Recovery eval", ReliabilityPolicy: pol, Budget: workflow.DefaultBudget(), CreatedAt: now},
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	_, _, _ = st.CreateRun(ctx, run, nil)
	ctrl, _ := recovery.NewLifecycleController(recovery.ControllerConfig{Store: st, Checkpoints: cps})
	if _, err := ctrl.PauseRun(ctx, "proj-1", run.ID, "pause"); err != nil {
		res.Error = err.Error()
		return res
	}
	cps.CorruptForTest("proj-1", run.ID)
	if _, err := ctrl.ResumeRun(ctx, nil, "proj-1", run.ID, nil); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
		res.FalseAcceptances++
		res.Error = "corrupted checkpoint was not rejected on resume"
		return res
	}
	res.Passed = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

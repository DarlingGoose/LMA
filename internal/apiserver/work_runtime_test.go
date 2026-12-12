package apiserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/planner"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	wfstore "github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

type workTestModel struct {
	calls        int
	inputTokens  int64
	outputTokens int64
}

func (m *workTestModel) RunModel(_ context.Context, _ reliability.AuthContext, _ workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	m.calls++
	return workflow.ModelCallResult{MediaType: "text/plain", Payload: []byte("ok"), Audit: workflow.RouteAudit{InputTokens: m.inputTokens, OutputTokens: m.outputTokens}}, nil
}

type pinModel struct {
	origins []string
	cross   []bool
}

func (m *pinModel) RunModel(_ context.Context, _ reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	m.origins = append(m.origins, req.Scope.StorageConnectorID)
	m.cross = append(m.cross, req.Task.Model != nil && req.Task.Model.AllowCrossDevice)
	return workflow.ModelCallResult{Audit: workflow.RouteAudit{ConnectorID: "conn-1"}, Payload: []byte("ok")}, nil
}

func TestWorkPinnedRunnerEnablesAuthorizedCrossDeviceStages(t *testing.T) {
	model := &pinModel{}
	runner := &workPinnedRunner{inner: model, allowCrossDevice: true}
	req := workflow.ModelCallRequest{Scope: workflow.Scope{ProjectID: "proj-1", PrincipalID: "user-1", StorageMode: workflow.StorageModeHosted}}
	if _, err := runner.RunModel(context.Background(), nil, req); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunModel(context.Background(), nil, req); err != nil {
		t.Fatal(err)
	}
	if len(model.cross) != 2 || !model.cross[0] || !model.cross[1] {
		t.Fatalf("cross-device flags = %v", model.cross)
	}
}
func TestWorkPinnedRunnerKeepsContextOnFirstDevice(t *testing.T) {
	model := &pinModel{}
	runner := &workPinnedRunner{inner: model}
	req := workflow.ModelCallRequest{Scope: workflow.Scope{ProjectID: "proj-1", PrincipalID: "user-1", StorageMode: workflow.StorageModeHosted}}
	if _, err := runner.RunModel(context.Background(), nil, req); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunModel(context.Background(), nil, req); err != nil {
		t.Fatal(err)
	}
	if len(model.origins) != 2 || model.origins[0] != "" || model.origins[1] != "conn-1" {
		t.Fatalf("route origins = %v", model.origins)
	}
}

func TestPlanningBudgetRunnerEnforcesRunLimit(t *testing.T) {
	ledger := security.NewDurableBudgetLedger(nil)
	budget := workflow.DefaultBudget()
	budget.MaxModelCalls = 1
	ledger.BindRun("run-1", budget, time.Now())
	model := &workTestModel{}
	runner := planningBudgetRunner{router: model, budgets: ledger}
	req := workflow.ModelCallRequest{RunID: "run-1", TaskID: "plan"}
	if _, err := runner.RunModel(context.Background(), nil, req); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunModel(context.Background(), nil, req); workflow.CodeOf(err) != workflow.ErrCodeBudgetExhausted {
		t.Fatalf("expected budget exhaustion, got %v", err)
	}
	if model.calls != 1 {
		t.Fatalf("model called %d times beyond budget", model.calls)
	}
}

func TestPlanningBudgetRunnerChargesObservedTokens(t *testing.T) {
	ledger := security.NewDurableBudgetLedger(nil)
	ledger.BindRun("run-observed", workflow.DefaultBudget(), time.Now())
	model := &workTestModel{inputTokens: 130, outputTokens: 25}
	runner := planningBudgetRunner{router: model, budgets: ledger}
	if _, err := runner.RunModel(context.Background(), nil, workflow.ModelCallRequest{RunID: "run-observed", TaskID: "plan"}); err != nil {
		t.Fatal(err)
	}
	usage := ledger.Usage("run-observed")
	if usage.Tokens != 155 || usage.ModelCalls != 1 {
		t.Fatalf("expected observed usage 155 tokens and one call, got %+v", usage)
	}
}

func TestGuardedCapabilitiesBlocksUnsafeArguments(t *testing.T) {
	reg := capability.NewRegistry(capability.RegistryOptions{})
	desc := capability.NewPureDescriptor("pure.echo", "1", "Echo", "Echoes a value", json.RawMessage(`{"type":"object","additionalProperties":true}`), nil)
	calls := 0
	if err := capability.RegisterPureFunc(reg, desc, func(_ context.Context, _ map[string]any, _ map[string][]byte) (string, []byte, error) {
		calls++
		return "text/plain", []byte("ok"), nil
	}); err != nil {
		t.Fatal(err)
	}
	guarded := guardedCapabilities{catalog: reg, inner: reg, guard: security.NewExecutionGuard(nil, nil, nil, nil, nil)}
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "user-1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}
	req := workflow.CapabilityCallRequest{RunID: "run-1", TaskID: "tool-1", AttemptID: "att-1", Scope: scope, CapabilityID: "pure.echo", Arguments: json.RawMessage(`{"path":"../secrets"}`)}
	if _, err := guarded.Execute(context.Background(), nil, req); err == nil {
		t.Fatal("unsafe path was executed")
	}
	if calls != 0 {
		t.Fatalf("unsafe capability called %d times", calls)
	}
	req.Arguments = json.RawMessage(`{"value":"hello"}`)
	if _, err := guarded.Execute(context.Background(), nil, req); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("safe capability called %d times", calls)
	}
}

type workflowScriptModel struct {
	draft           string
	generationCalls int
}

func (m *workflowScriptModel) RunModel(_ context.Context, _ reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	if req.TaskID == "plan-round-1" {
		return workflow.ModelCallResult{MediaType: "application/json", Payload: []byte(m.draft), Audit: workflow.RouteAudit{ConnectorID: "conn-1", Model: "local-model"}}, nil
	}
	m.generationCalls++
	return workflow.ModelCallResult{MediaType: "text/plain", Payload: []byte("completed"), Audit: workflow.RouteAudit{ConnectorID: "conn-1", Model: "local-model"}}, nil
}

func TestWorkflowPlanningThroughCoordinatorSingleAndToolStep(t *testing.T) {
	for _, tc := range []struct {
		name, draft string
		tools       int
	}{
		{"single", `{"schema_version":"1","status":"ready","summary":"Write answer","tasks":[{"id":"answer","name":"Answer","kind":"generate","expected_output":{"output_name":"text","media_type":"text/plain"}}],"deliverables":[{"name":"answer.txt","required":true,"media_type":"text/plain","source_task_id":"answer","output_name":"text"}]}`, 0},
		{"tool", `{"schema_version":"1","status":"ready","summary":"Read then answer","tasks":[{"id":"read","name":"Read data","kind":"tool","capability_id":"pure.read","arguments":{},"expected_output":{"output_name":"data","media_type":"text/plain"}},{"id":"answer","name":"Answer","kind":"generate","dependencies":["read"],"inputs":[{"name":"data","kind":"upstream_output","task_id":"read","output_name":"data"}],"expected_output":{"output_name":"text","media_type":"text/plain"}}],"deliverables":[{"name":"answer.txt","required":true,"media_type":"text/plain","source_task_id":"answer","output_name":"text"}]}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := wfstore.NewMemoryStore()
			reg := capability.NewRegistry(capability.RegistryOptions{})
			toolCalls := 0
			if err := capability.RegisterPureFunc(reg, capability.NewPureDescriptor("pure.read", "1", "Read", "Returns data", json.RawMessage(`{"type":"object","additionalProperties":false}`), nil), func(_ context.Context, _ map[string]any, _ map[string][]byte) (string, []byte, error) {
				toolCalls++
				return "text/plain", []byte("data"), nil
			}); err != nil {
				t.Fatal(err)
			}
			policy, _ := reliability.PresetPolicy(reliability.ModeOff)
			now := time.Now().UTC()
			budget := workflow.DefaultBudget()
			run := workflow.Run{SchemaVersion: workflow.SchemaVersion, ID: "run-" + tc.name, Status: workflow.RunStatusCreated, ValidationStatus: workflow.ValidationStatusNotRun, SourceCoverage: workflow.SourceCoverageUnknown, Scope: workflow.Scope{ProjectID: "proj-1", PrincipalID: "user-1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}, Snapshot: workflow.RunSnapshot{Objective: "Answer using available data", ReliabilityPolicy: policy, Budget: budget, CreatedAt: now}, Version: 1, CreatedAt: now, UpdatedAt: now}
			created, _, err := st.CreateRun(ctx, run, nil)
			if err != nil {
				t.Fatal(err)
			}
			ledger := security.NewDurableBudgetLedger(nil)
			ledger.BindRun(run.ID, budget, now)
			model := &workflowScriptModel{draft: tc.draft}
			p, err := planner.New(planner.Config{Models: planningBudgetRunner{router: model, budgets: ledger}, Catalog: reg, Capabilities: reg, Store: st})
			if err != nil {
				t.Fatal(err)
			}
			planned, err := p.Plan(ctx, nil, workflow.PlannerRequest{Run: created, AllowedCapabilities: []workflow.CapabilitySummary{{ID: "pure.read", Version: "1", EffectClass: workflow.EffectPure}}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = st.SavePlanRevision(ctx, created.Scope.ProjectID, planned.Plan, created.Version); err != nil {
				t.Fatal(err)
			}
			coordinator, err := wscheduler.NewCoordinator(wscheduler.CoordinatorConfig{Store: st, Catalog: reg, Capabilities: reg, Models: model, Budget: ledger})
			if err != nil {
				t.Fatal(err)
			}
			result, err := coordinator.ExecuteRun(ctx, nil, created.Scope.ProjectID, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != workflow.RunStatusCompleted || model.generationCalls != 1 || toolCalls != tc.tools {
				t.Fatalf("result status=%s model=%d tools=%d", result.Status, model.generationCalls, toolCalls)
			}
		})
	}
}

func TestSQLWorkflowBudgetSurvivesRestartAndCoordinatesWorkers(t *testing.T) {
	dsn := startTempMariaDB(t)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := security.MigrateSQLBudget(ctx, db); err != nil {
		t.Fatal(err)
	}
	budget := workflow.DefaultBudget()
	budget.MaxModelCalls = 1
	run := workflow.Run{ID: "run-budget-test", Snapshot: workflow.RunSnapshot{Budget: budget}, CreatedAt: time.Now().UTC()}
	a := &security.SQLBudgetAccountant{DB: db}
	b := &security.SQLBudgetAccountant{DB: db}
	if err := a.EnsureRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	reserved, err := a.Reserve(ctx, run.ID, "task-1", 512, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Reserve(ctx, run.ID, "task-2", 512, 1, 0); workflow.CodeOf(err) != workflow.ErrCodeBudgetExhausted {
		t.Fatalf("second worker bypassed reservation: %v", err)
	}
	if err := a.Reconcile(ctx, reserved, wscheduler.ActualUsage{Tokens: 600, ModelCall: 1}); err != nil {
		t.Fatal(err)
	}
	usage, err := b.Usage(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usage.ModelCalls != 1 || usage.Tokens != 600 {
		t.Fatalf("usage after restart = %+v", usage)
	}
	if _, err := b.Reserve(ctx, run.ID, "task-3", 512, 1, 0); workflow.CodeOf(err) != workflow.ErrCodeBudgetExhausted {
		t.Fatalf("budget reset after restart: %v", err)
	}
}

func TestSQLApprovalAndMutationAreSingleUseAcrossWorkers(t *testing.T) {
	dsn := startTempMariaDB(t)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := security.MigrateSQLApprovals(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := security.MigrateSQLMutations(ctx, db); err != nil {
		t.Fatal(err)
	}
	a := security.NewSQLApprovalStore(db, nil)
	b := security.NewSQLApprovalStore(db, nil)
	mutA := security.NewSQLMutationLedger(db, nil)
	mutB := security.NewSQLMutationLedger(db, nil)
	binding := security.ApprovalBinding{PrincipalID: "alice", ProjectID: "project", RunID: "run", TaskID: "publish", CapabilityID: "mcp.publish", CapabilityVersion: "v1", NormalizedArgsHash: "args", PolicyRevision: 1}
	rec, err := a.Request(binding, "Publish", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	again, err := b.Request(binding, "Publish", time.Minute)
	if err != nil || again.ID != rec.ID {
		t.Fatalf("request idempotency: %v %+v", err, again)
	}
	if _, err := b.Decide(rec.ID, "bob", true); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("wrong decider: %v", err)
	}
	if _, err := b.Decide(rec.ID, "alice", true); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, pair := range []struct {
		approvals *security.ApprovalStore
		mutations *security.MutationLedger
	}{{a, mutA}, {b, mutB}} {
		wg.Add(1)
		go func(p struct {
			approvals *security.ApprovalStore
			mutations *security.MutationLedger
		}) {
			defer wg.Done()
			_, err := p.approvals.ConsumeAndBeginMutation(ctx, rec.ID, binding, p.mutations, "attempt")
			results <- err
		}(pair)
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("external operation created %d times", successes)
	}
	stored, found, err := security.NewSQLApprovalStore(db, nil).FindForTask(ctx, "project", "run", "publish")
	if err != nil || !found || stored.State != security.ApprovalConsumed {
		t.Fatalf("approval after restart: %+v %v", stored, err)
	}
	var opID string
	if err := db.QueryRowContext(ctx, `SELECT op_id FROM lma_workflow_mutations WHERE run_id=? AND task_id=?`, "run", "publish").Scan(&opID); err != nil {
		t.Fatal(err)
	}
	if count, err := security.NewSQLMutationLedger(db, nil).MarkRunDispatchedUnknown(ctx, "run", time.Now().UTC().Add(time.Second)); err != nil || count != 1 {
		t.Fatalf("crashed dispatch was not marked unknown: count=%d err=%v", count, err)
	}
	if op, found := security.NewSQLMutationLedger(db, nil).Get(opID); !found || op.Status != security.MutationUnknownEffect {
		t.Fatalf("unknown effect not durable: op=%+v found=%v", op, found)
	}
	if _, err := security.NewSQLMutationLedger(db, nil).ResolveUnknownEffect(opID, true, "provider receipt checked"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConsumeAndBeginMutation(ctx, rec.ID, binding, mutA, "attempt-2"); err == nil {
		t.Fatal("replayed consumed approval")
	}
}

func TestSchedulerParksThenExecutesOneApprovedMutation(t *testing.T) {
	dsn := startTempMariaDB(t)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := security.MigrateSQLApprovals(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := security.MigrateSQLMutations(ctx, db); err != nil {
		t.Fatal(err)
	}
	approvals := security.NewSQLApprovalStore(db, nil)
	mutations := security.NewSQLMutationLedger(db, nil)
	st := wfstore.NewMemoryStore()
	now := time.Now().UTC()
	policy, _ := reliability.PresetPolicy(reliability.ModeOff)
	deliverable := workflow.DeliverableSpec{Name: "result.json", Required: true, MediaType: "application/json", SourceTaskID: "publish", OutputName: "result"}
	run := workflow.Run{SchemaVersion: workflow.SchemaVersion, ID: "run-approval", Status: workflow.RunStatusCreated, ValidationStatus: workflow.ValidationStatusNotRun, SourceCoverage: workflow.SourceCoverageUnknown, Scope: workflow.Scope{ProjectID: "project", PrincipalID: "alice", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}, Snapshot: workflow.RunSnapshot{Objective: "Publish", Budget: workflow.DefaultBudget(), ReliabilityPolicy: policy, Deliverables: []workflow.DeliverableSpec{deliverable}, CreatedAt: now}, Version: 1, CreatedAt: now, UpdatedAt: now}
	task := workflow.TaskSpec{ID: "publish", Name: "Publish", Kind: workflow.TaskKindTool, Capability: &workflow.CapabilityRequirement{CapabilityID: "mcp.conn-1.fixture.publish", Version: "1", EffectClass: workflow.EffectExternalMutation, Required: true}, Arguments: json.RawMessage(`{"value":"hello"}`), ExpectedOutput: workflow.OutputBounds{OutputName: "result", MediaType: "application/json"}, Approval: workflow.ApprovalRequirement{Required: true, Reason: "Publish externally"}, RetryClass: workflow.RetryNone}
	plan := workflow.PlanRevision{SchemaVersion: workflow.SchemaVersion, ID: "plan-approval", RunID: run.ID, Revision: 1, Tasks: []workflow.TaskSpec{task}, Deliverables: []workflow.DeliverableSpec{deliverable}, CreatedAt: now}
	if _, _, err := st.CreateRun(ctx, run, &plan); err != nil {
		t.Fatal(err)
	}
	reg := capability.NewRegistry(capability.RegistryOptions{AllowExternalMutations: true})
	calls := 0
	desc := capability.Descriptor{ID: "mcp.conn-1.fixture.publish", Version: "1", Name: "Publish", Description: "Publish result", EffectClass: workflow.EffectExternalMutation, Locality: capability.LocalityConnector, IdempotencySupport: capability.IdempotencyNone, InputSchema: json.RawMessage(`{"type":"object","additionalProperties":true}`)}
	if err := reg.Register(desc, capability.HandlerFunc(func(_ context.Context, _ reliability.AuthContext, _ capability.Descriptor, _ workflow.CapabilityCallRequest, _ map[string]any) (string, []byte, error) {
		calls++
		return "application/json", []byte(`{"ok":true}`), nil
	})); err != nil {
		t.Fatal(err)
	}
	guarded := guardedCapabilities{catalog: reg, inner: reg, guard: security.NewExecutionGuard(nil, approvals, nil, mutations, nil), mutations: mutations}
	coord, err := wscheduler.NewCoordinator(wscheduler.CoordinatorConfig{Store: st, Catalog: reg, Capabilities: guarded, Approvals: workApprovalGate{approvals: approvals}})
	if err != nil {
		t.Fatal(err)
	}
	parked, err := coord.ExecuteRun(ctx, nil, "project", run.ID)
	if err != nil || parked.Status != workflow.RunStatusWaitingApproval || calls != 0 {
		t.Fatalf("parked=%s calls=%d err=%v", parked.Status, calls, err)
	}
	apr, found, err := approvals.FindForTask(ctx, "project", run.ID, task.ID)
	if err != nil || !found {
		t.Fatalf("approval missing: %v", err)
	}
	if apr.Binding.Target != "conn-1" {
		t.Fatalf("approval target = %q, want connector ID", apr.Binding.Target)
	}
	if _, err := approvals.Decide(apr.ID, "alice", true); err != nil {
		t.Fatal(err)
	}
	final, err := coord.ExecuteRun(ctx, nil, "project", run.ID)
	if err != nil || final.Status != workflow.RunStatusCompleted || calls != 1 {
		t.Fatalf("final=%s calls=%d err=%v message=%s", final.Status, calls, err, final.ErrorMessage)
	}
	if _, err := coord.ExecuteRun(ctx, nil, "project", run.ID); err != nil || calls != 1 {
		t.Fatalf("mutation replayed: calls=%d err=%v", calls, err)
	}
}

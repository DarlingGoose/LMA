package wscheduler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

func TestTransformCapabilityConsumesAcceptedDAGOutputs(t *testing.T) {
	ctx := context.Background()
	run, plan := newDiamondRunAndPlan("run-transform", 2, workflow.DefaultBudget())
	plan.Deliverables[0].OutputName = "rows"
	run.Snapshot.Deliverables[0].OutputName = "rows"
	array := workflow.OutputBounds{OutputName: "rows", MediaType: "application/json", Schema: json.RawMessage(`{"type":"array"}`)}
	plan.Tasks = []workflow.TaskSpec{
		{ID: "people", Name: "People", Kind: workflow.TaskKindTool, Capability: &workflow.CapabilityRequirement{CapabilityID: "fixture.people", Version: "1", EffectClass: workflow.EffectPure, Required: true}, RetryClass: workflow.RetryNone, ExpectedOutput: array},
		{ID: "scores", Name: "Scores", Kind: workflow.TaskKindTool, Capability: &workflow.CapabilityRequirement{CapabilityID: "fixture.scores", Version: "1", EffectClass: workflow.EffectPure, Required: true}, RetryClass: workflow.RetryNone, ExpectedOutput: array},
		{ID: "join", Name: "Join", Kind: workflow.TaskKindTool, Dependencies: []string{"people", "scores"}, Inputs: []workflow.InputRef{{Name: "people", Kind: workflow.InputRefUpstreamOutput, TaskID: "people", OutputName: "rows"}, {Name: "scores", Kind: workflow.InputRefUpstreamOutput, TaskID: "scores", OutputName: "rows"}}, Capability: &workflow.CapabilityRequirement{CapabilityID: capability.TransformCapabilityID, Version: "1", EffectClass: workflow.EffectPure, Required: true}, Arguments: json.RawMessage(`{"op":"join","left":"people","right":"scores","left_key":"id","right_key":"person_id"}`), RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "rows", MediaType: "application/json", Schema: json.RawMessage(`{"type":"object","required":["rows","provenance"]}`)}},
	}
	reg := capability.NewRegistry(capability.RegistryOptions{})
	if err := capability.RegisterTransform(reg); err != nil {
		t.Fatal(err)
	}
	for id, payload := range map[string]string{"fixture.people": `[{"id":1,"name":"Ada"}]`, "fixture.scores": `[{"person_id":1,"score":9}]`} {
		value := payload
		if err := reg.Register(capability.Descriptor{ID: id, Version: "1", Name: id, EffectClass: workflow.EffectPure, Locality: capability.LocalityServer, IdempotencySupport: capability.IdempotencyKeyed}, capability.HandlerFunc(func(context.Context, reliability.AuthContext, capability.Descriptor, workflow.CapabilityCallRequest, map[string]any) (string, []byte, error) {
			return "application/json", []byte(value), nil
		})); err != nil {
			t.Fatal(err)
		}
	}
	st := store.NewMemoryStore()
	if _, _, err := st.CreateRun(ctx, run, &plan); err != nil {
		t.Fatal(err)
	}
	coord, err := wscheduler.NewCoordinator(wscheduler.CoordinatorConfig{Store: st, Catalog: reg, Capabilities: reg})
	if err != nil {
		t.Fatal(err)
	}
	final, err := coord.ExecuteRun(ctx, nil, run.Scope.ProjectID, run.ID)
	if err != nil || final.Status != workflow.RunStatusCompleted {
		t.Fatalf("run failed: %s %v", final.Status, err)
	}
	states, err := st.ListTaskStates(ctx, run.Scope.ProjectID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range states {
		if state.TaskID == "join" {
			if state.AcceptedOutput == nil {
				t.Fatal("join output not accepted")
			}
			_, data, err := st.ReadPayload(ctx, run.Scope.ProjectID, state.AcceptedOutput.PayloadID, false)
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				Rows       []map[string]any    `json:"rows"`
				Provenance []map[string]string `json:"provenance"`
			}
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Rows) != 1 || len(result.Provenance) != 2 {
				t.Fatalf("bad transform: %#v", result)
			}
			return
		}
	}
	t.Fatal("join task missing")
}

func TestTransformPlanRejectsStaticFanout(t *testing.T) {
	run, plan := newDiamondRunAndPlan("run-fanout", 1, workflow.DefaultBudget())
	root := workflow.TaskSpec{ID: "root", Name: "Root", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "rows", MediaType: "application/json"}}
	plan.Tasks = []workflow.TaskSpec{root}
	for i := 0; i < workflow.DefaultMaxFanOut+1; i++ {
		plan.Tasks = append(plan.Tasks, workflow.TaskSpec{ID: fmt.Sprintf("branch_%d", i), Name: "Branch", Kind: workflow.TaskKindGenerate, Dependencies: []string{"root"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "rows", MediaType: "application/json"}})
	}
	plan.Deliverables = nil
	if _, err := engine.ValidatePlan(context.Background(), nil, run.Scope, plan, nil, engine.DefaultDAGLimits()); workflow.CodeOf(err) != workflow.ErrCodePlanInvalid {
		t.Fatalf("fanout accepted: %v", err)
	}
}

package template_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/artifact"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/DarlingGoose/lma/internal/workflow/template"
)

func TestTemplateRoundTripCompilationProvenanceAndSecurity(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 23, 30, 0, 0, time.UTC)
	reg := capability.NewRegistry(capability.RegistryOptions{})
	if err := artifact.RegisterPureArtifactCapabilities(reg); err != nil {
		t.Fatalf("RegisterPureArtifactCapabilities: %v", err)
	}

	tReg := template.NewRegistry()
	builtin, err := tReg.Get("proj-1", "builtin.generic.report", "1.0.0")
	if err != nil {
		t.Fatalf("Get builtin: %v", err)
	}

	// 1. Export & import round-trip preserves canonical ContentHash and pinned version.
	exported, err := template.ExportJSON(builtin)
	if err != nil {
		t.Fatalf("ExportJSON: %v", err)
	}
	reimported, err := template.ParseDefinition(exported)
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}
	if reimported.ContentHash != builtin.ContentHash || reimported.Version != "1.0.0" {
		t.Fatalf("round-trip hash/version mismatch: %q vs %q", reimported.ContentHash, builtin.ContentHash)
	}

	scope := workflow.Scope{
		ProjectID:     "proj-1",
		PrincipalID:   "user-1",
		PrincipalKind: workflow.PrincipalBrowser,
		StorageMode:   workflow.StorageModeHosted,
	}

	// 2. Dynamic capability inspection reports Ready=true when artifact.write_markdown is registered.
	avail, err := template.InspectAvailability(ctx, nil, scope, reimported, reg)
	if err != nil || !avail.Ready {
		t.Fatalf("expected Ready=true, got %+v err=%v", avail, err)
	}

	// 3. Missing required parameter fails closed.
	if _, _, err := template.CompileToPlan(ctx, nil, scope, "run-1", reimported, map[string]any{}, reg, engine.DefaultDAGLimits(), now); workflow.CodeOf(err) != workflow.ErrCodeInvalidArguments {
		t.Fatalf("expected invalid_arguments for missing required param, got %v", err)
	}

	// 4. Valid instantiation compiles to validated PlanRevision with TemplateProvenance.
	plan, _, err := template.CompileToPlan(ctx, nil, scope, "run-1", reimported, map[string]any{"topic": "Q4 Review"}, reg, engine.DefaultDAGLimits(), now)
	if err != nil {
		t.Fatalf("CompileToPlan: %v", err)
	}
	if plan.Template == nil || plan.Template.TemplateID != "builtin.generic.report" || plan.Template.TemplateVersion != "1.0.0" || plan.Template.TemplateHash != reimported.ContentHash {
		t.Fatalf("missing or wrong template provenance: %+v", plan.Template)
	}

	// 5. Publishing v2.0.0 later does NOT alter existing pinned plan's version or hash.
	v2 := builtin
	v2.Version = "2.0.0"
	v2.Description = "Updated v2"
	if err := tReg.Publish("proj-1", v2); err != nil {
		t.Fatalf("Publish v2: %v", err)
	}
	if plan.Template.TemplateVersion != "1.0.0" {
		t.Fatalf("existing run plan version mutated after v2 publish")
	}

	// 6. Reject YAML alias bomb, unsafe expressions, privilege escalation, and cyclic graphs.
	yamlBomb := []byte("a: &a [\"lol\",\"lol\"]\nb: &b [*a,*a]\n")
	if _, err := template.ParseDefinition(yamlBomb); workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
		t.Fatalf("expected YAML alias bomb rejection, got %v", err)
	}

	privEsc := builtin
	privEsc.ID = "bad.shell"
	privEsc.Tasks = []workflow.TaskSpec{{ID: "t1", Name: "Shell", Kind: workflow.TaskKindTool, Capability: &workflow.CapabilityRequirement{CapabilityID: "shell.exec", EffectClass: workflow.EffectExternalMutation}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}}}
	if err := privEsc.Validate(); workflow.CodeOf(err) != workflow.ErrCodeCapabilityDenied {
		t.Fatalf("expected capability_denied for shell privilege escalation, got %v", err)
	}

	unsafeExpr := builtin
	unsafeExpr.ID = "bad.expr"
	unsafeExpr.Tasks = []workflow.TaskSpec{{ID: "t1", Name: "Eval", Description: "Run ${{ os.exec }}", Kind: workflow.TaskKindGenerate, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}}}
	if err := unsafeExpr.Validate(); workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
		t.Fatalf("expected invalid_contract for unsafe expression, got %v", err)
	}

	cyclic := builtin
	cyclic.ID = "bad.cycle"
	cyclic.Tasks = []workflow.TaskSpec{
		{ID: "a", Name: "A", Kind: workflow.TaskKindGenerate, Dependencies: []string{"b"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
		{ID: "b", Name: "B", Kind: workflow.TaskKindGenerate, Dependencies: []string{"a"}, RetryClass: workflow.RetryNone, ExpectedOutput: workflow.OutputBounds{OutputName: "o", MediaType: "text/plain"}},
	}
	cyclic.Deliverables = nil
	if _, _, err := template.CompileToPlan(ctx, nil, scope, "run-cyc", cyclic, map[string]any{"topic": "x"}, reg, engine.DefaultDAGLimits(), now); workflow.CodeOf(err) != workflow.ErrCodeCycleDetected {
		t.Fatalf("expected cycle_detected, got %v", err)
	}

	// 7. Project sharing isolation: proj-2 cannot read proj-1 private template until explicitly ShareCopy'd.
	if _, err := tReg.Get("proj-2", "builtin.generic.report", "2.0.0"); workflow.CodeOf(err) != workflow.ErrCodeNotFound {
		t.Fatalf("proj-2 must not see proj-1 private template v2.0.0, got %v", err)
	}
	if err := tReg.ShareCopy("proj-1", "proj-2", "builtin.generic.report", "2.0.0"); err != nil {
		t.Fatalf("ShareCopy: %v", err)
	}
	if _, err := tReg.Get("proj-2", "builtin.generic.report", "2.0.0"); err != nil {
		t.Fatalf("proj-2 should see shared copy: %v", err)
	}
	var _ json.RawMessage
}

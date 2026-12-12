package workflow_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

type stubAuthContext struct {
	actorID     string
	scopeID     string
	secretToken string
}

func (s stubAuthContext) ActorID() string        { return s.actorID }
func (s stubAuthContext) ScopeID() string        { return s.scopeID }
func (s stubAuthContext) AllowCrossDevice() bool { return false }
func (s stubAuthContext) Opaque() any            { return s.secretToken }

func sampleRunForDomain(t *testing.T, id, projectID, objective, capID, deliverableName, mediaType string) (workflow.Run, workflow.PlanRevision) {
	t.Helper()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	policy, err := reliability.PresetPolicy(reliability.ModeFast)
	if err != nil {
		t.Fatalf("PresetPolicy: %v", err)
	}
	run := workflow.Run{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               id,
		IdempotencyKey:   "idem-" + id,
		Status:           workflow.RunStatusCreated,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		Scope: workflow.Scope{
			WorkspaceID:   "ws-1",
			ProjectID:     projectID,
			PrincipalID:   "user-1",
			PrincipalKind: workflow.PrincipalBrowser,
			StorageMode:   workflow.StorageModeHosted,
		},
		Snapshot: workflow.RunSnapshot{
			Objective:   objective,
			Constraints: []string{"no unverified claims"},
			InitialInputs: []workflow.InputRef{
				{
					Name:       "primary_source",
					Kind:       workflow.InputRefExistingResource,
					ProjectID:  projectID,
					ResourceID: "res-1",
					MediaType:  "application/json",
				},
				{
					Name:    "options",
					Kind:    workflow.InputRefLiteral,
					Literal: json.RawMessage(`{"strict":true}`),
				},
			},
			Deliverables: []workflow.DeliverableSpec{
				{
					Name:         deliverableName,
					Required:     true,
					MediaType:    mediaType,
					SourceTaskID: "t2",
					OutputName:   "final",
				},
			},
			ReliabilityPolicy: policy,
			Budget:            workflow.DefaultBudget(),
			CreatedAt:         now,
		},
		ActivePlanRevision: 1,
		Version:            1,
		CreatedAt:          now,
		UpdatedAt:          now,
		Auth: stubAuthContext{
			actorID:     "user-1",
			scopeID:     projectID,
			secretToken: "super-secret-bearer-token-do-not-serialize",
		},
	}

	plan := workflow.PlanRevision{
		SchemaVersion: workflow.SchemaVersion,
		ID:            "plan-" + id,
		RunID:         id,
		Revision:      1,
		CreatedAt:     now,
		Tasks: []workflow.TaskSpec{
			{
				ID:   "t1",
				Name: "Inspect source",
				Kind: workflow.TaskKindTool,
				Capability: &workflow.CapabilityRequirement{
					CapabilityID: capID,
					Version:      "1",
					EffectClass:  workflow.EffectReadOnly,
					Required:     true,
				},
				Inputs: []workflow.InputRef{
					{
						Name:       "primary_source",
						Kind:       workflow.InputRefExistingResource,
						ProjectID:  projectID,
						ResourceID: "res-1",
					},
				},
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "extracted",
					MediaType:  "application/json",
					Schema:     json.RawMessage(`{"type":"object"}`),
					MaxBytes:   65536,
				},
				CompletionPredicates: []workflow.CompletionPredicate{
					{Kind: workflow.PredicateOutputCommitted},
					{Kind: workflow.PredicateSchemaValid},
				},
				RetryClass:  workflow.RetryIdempotent,
				MaxAttempts: 2,
			},
			{
				ID:           "t2",
				Name:         "Synthesize deliverable",
				Kind:         workflow.TaskKindGenerate,
				Dependencies: []string{"t1"},
				Model: &workflow.ModelRequirement{
					Role:                    workflow.ModelRoleSynthesizer,
					RequireStructuredOutput: true,
				},
				Inputs: []workflow.InputRef{
					{
						Name:       "extracted",
						Kind:       workflow.InputRefUpstreamOutput,
						TaskID:     "t1",
						OutputName: "extracted",
					},
					{
						Name:         "target_file",
						Kind:         workflow.InputRefProposedArtifact,
						ArtifactPath: "reports/output.md",
					},
				},
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "final",
					MediaType:  mediaType,
					MaxBytes:   131072,
				},
				Validation: workflow.ValidationRequirement{
					Profile:            reliability.ProfileFactual,
					RequireSchemaCheck: false,
				},
				RetryClass:  workflow.RetryTransient,
				MaxAttempts: 2,
			},
		},
		Deliverables: run.Snapshot.Deliverables,
	}
	return run, plan
}

func TestRoundTripTwoUnrelatedDomainsAndNoSecretSerialization(t *testing.T) {
	repoRun, repoPlan := sampleRunForDomain(
		t,
		"run-repo-1",
		"proj-a",
		"Inspect repository and generate task specifications archive",
		"repo.list_files",
		"tasks.zip",
		"application/zip",
	)
	dataRun, dataPlan := sampleRunForDomain(
		t,
		"run-data-1",
		"proj-b",
		"Analyze quarterly CSV sales dataset and produce summary report",
		"data.aggregate_csv",
		"summary.md",
		"text/markdown",
	)

	for _, tc := range []struct {
		name string
		run  workflow.Run
		plan workflow.PlanRevision
	}{
		{name: "repository_domain", run: repoRun, plan: repoPlan},
		{name: "dataset_domain", run: dataRun, plan: dataPlan},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run.Validate(); err != nil {
				t.Fatalf("run.Validate() failed: %v", err)
			}
			if err := tc.plan.Validate(tc.run.Scope.ProjectID); err != nil {
				t.Fatalf("plan.Validate() failed: %v", err)
			}

			rawRun, err := json.Marshal(tc.run)
			if err != nil {
				t.Fatalf("marshal run: %v", err)
			}
			if strings.Contains(string(rawRun), "super-secret-bearer-token") {
				t.Fatalf("serialized run leaked AuthContext secret: %s", string(rawRun))
			}

			var decodedRun workflow.Run
			if err := json.Unmarshal(rawRun, &decodedRun); err != nil {
				t.Fatalf("unmarshal run: %v", err)
			}
			if decodedRun.Auth != nil {
				t.Fatalf("expected Auth to remain nil after unmarshal")
			}
			if err := decodedRun.Validate(); err != nil {
				t.Fatalf("decoded run.Validate() failed: %v", err)
			}
			if decodedRun.ID != tc.run.ID || decodedRun.Snapshot.Objective != tc.run.Snapshot.Objective {
				t.Fatalf("round-trip mismatch: got %+v", decodedRun)
			}

			rawPlan, err := json.Marshal(tc.plan)
			if err != nil {
				t.Fatalf("marshal plan: %v", err)
			}
			var decodedPlan workflow.PlanRevision
			if err := json.Unmarshal(rawPlan, &decodedPlan); err != nil {
				t.Fatalf("unmarshal plan: %v", err)
			}
			if err := decodedPlan.Validate(decodedRun.Scope.ProjectID); err != nil {
				t.Fatalf("decoded plan.Validate() failed: %v", err)
			}
		})
	}
}

func TestFailClosedValidation(t *testing.T) {
	run, plan := sampleRunForDomain(t, "run-1", "proj-1", "Objective", "cap.read", "out.md", "text/markdown")

	t.Run("unsupported_schema_version", func(t *testing.T) {
		bad := run
		bad.SchemaVersion = "999"
		err := bad.Validate()
		if workflow.CodeOf(err) != workflow.ErrCodeUnsupportedVersion {
			t.Fatalf("expected %s, got %v", workflow.ErrCodeUnsupportedVersion, err)
		}
	})

	t.Run("unknown_run_status", func(t *testing.T) {
		bad := run
		bad.Status = "magic_status"
		err := bad.Validate()
		if workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
			t.Fatalf("expected %s, got %v", workflow.ErrCodeInvalidContract, err)
		}
	})

	t.Run("cross_project_input_ref", func(t *testing.T) {
		bad := run
		bad.Snapshot.InitialInputs = []workflow.InputRef{
			{
				Name:       "stolen",
				Kind:       workflow.InputRefExistingResource,
				ProjectID:  "proj-other",
				ResourceID: "res-secret",
			},
		}
		err := bad.Validate()
		if workflow.CodeOf(err) != workflow.ErrCodeCrossProjectRef {
			t.Fatalf("expected %s, got %v", workflow.ErrCodeCrossProjectRef, err)
		}
	})

	t.Run("malformed_proposed_artifact_traversal", func(t *testing.T) {
		ref := workflow.InputRef{
			Name:         "bad_path",
			Kind:         workflow.InputRefProposedArtifact,
			ArtifactPath: "../../etc/passwd",
		}
		err := ref.Validate("proj-1")
		if workflow.CodeOf(err) != workflow.ErrCodeMalformedRef {
			t.Fatalf("expected %s, got %v", workflow.ErrCodeMalformedRef, err)
		}
	})

	t.Run("oversized_objective", func(t *testing.T) {
		bad := run
		bad.Snapshot.Objective = strings.Repeat("a", workflow.DefaultMaxObjectiveBytes+1)
		err := bad.Validate()
		if workflow.CodeOf(err) != workflow.ErrCodePayloadTooLarge {
			t.Fatalf("expected %s, got %v", workflow.ErrCodePayloadTooLarge, err)
		}
	})

	t.Run("invalid_context_allocation", func(t *testing.T) {
		bad := run
		bad.Snapshot.ContextMode = "fixed"
		bad.Snapshot.ContextMaxTokens = 200000
		if err := bad.Validate(); workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
			t.Fatalf("expected invalid context size, got %v", err)
		}
		bad = run
		bad.Snapshot.ContextMode = "unlimited"
		if err := bad.Validate(); workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
			t.Fatalf("expected invalid context mode, got %v", err)
		}
	})

	t.Run("unknown_task_kind", func(t *testing.T) {
		badPlan := plan
		badPlan.Tasks = append([]workflow.TaskSpec(nil), plan.Tasks...)
		badPlan.Tasks[0].Kind = "eval_js"
		err := badPlan.Validate("proj-1")
		if workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
			t.Fatalf("expected %s, got %v", workflow.ErrCodeInvalidContract, err)
		}
	})

	t.Run("unknown_predicate_kind", func(t *testing.T) {
		badPlan := plan
		badPlan.Tasks = append([]workflow.TaskSpec(nil), plan.Tasks...)
		badPlan.Tasks[0].CompletionPredicates = []workflow.CompletionPredicate{{Kind: "js_expr"}}
		err := badPlan.Validate("proj-1")
		if workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
			t.Fatalf("expected %s, got %v", workflow.ErrCodeInvalidContract, err)
		}
	})

	t.Run("local_storage_requires_connector_id", func(t *testing.T) {
		bad := run
		bad.Scope.StorageMode = workflow.StorageModeLocal
		bad.Scope.StorageConnectorID = ""
		err := bad.Validate()
		if workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
			t.Fatalf("expected %s, got %v", workflow.ErrCodeInvalidContract, err)
		}
	})
}

func TestStateTransitionsAndTerminalInvariants(t *testing.T) {
	// Valid run lifecycle
	s, err := workflow.TransitionRun(workflow.RunStatusCreated, workflow.RunStatusQueued)
	if err != nil || s != workflow.RunStatusQueued {
		t.Fatalf("created -> queued failed: %v", err)
	}
	s, err = workflow.TransitionRun(s, workflow.RunStatusRunning)
	if err != nil || s != workflow.RunStatusRunning {
		t.Fatalf("queued -> running failed: %v", err)
	}
	s, err = workflow.TransitionRun(s, workflow.RunStatusCompleted)
	if err != nil || s != workflow.RunStatusCompleted {
		t.Fatalf("running -> completed failed: %v", err)
	}
	// Terminal state cannot transition
	if _, err := workflow.TransitionRun(workflow.RunStatusCompleted, workflow.RunStatusRunning); workflow.CodeOf(err) != workflow.ErrCodeInvalidTransition {
		t.Fatalf("expected invalid transition from terminal completed, got %v", err)
	}

	// Task transitions
	if _, err := workflow.TransitionTask(workflow.TaskStatusPending, workflow.TaskStatusAccepted); workflow.CodeOf(err) != workflow.ErrCodeInvalidTransition {
		t.Fatalf("expected pending -> accepted to fail, got %v", err)
	}
	if _, err := workflow.TransitionTask(workflow.TaskStatusUnknownEffect, workflow.TaskStatusReady); workflow.CodeOf(err) != workflow.ErrCodeInvalidTransition {
		t.Fatalf("expected unknown_effect -> ready to fail, got %v", err)
	}

	// Task acceptance invariant
	badAttempt := workflow.TaskAttempt{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               "att-1",
		RunID:            "run-1",
		TaskID:           "t1",
		PlanRevision:     1,
		AttemptNumber:    1,
		LeaseEpoch:       1,
		Status:           workflow.AttemptStatusAccepted,
		ValidationStatus: workflow.ValidationStatusFailed,
		SourceCoverage:   workflow.SourceCoverageNone,
		Output: &workflow.OutputRef{
			Name:        "out",
			TaskID:      "t1",
			AttemptID:   "att-1",
			PayloadID:   "pay-1",
			ContentHash: "abc123",
			MediaType:   "application/json",
			Published:   true,
		},
	}
	if err := workflow.ValidateTaskAcceptance(badAttempt); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
		t.Fatalf("expected failed validation to block acceptance, got %v", err)
	}

	// Run completion invariant
	run, plan := sampleRunForDomain(t, "run-1", "proj-1", "Obj", "cap.read", "report.md", "text/markdown")
	run.Status = workflow.RunStatusCompleted
	if err := workflow.ValidateRunCompletion(run, plan); workflow.CodeOf(err) != workflow.ErrCodeDeliverableMissing {
		t.Fatalf("expected missing required deliverable to fail completion invariant, got %v", err)
	}
	run.DeliverableOutputs = map[string]workflow.OutputRef{
		"report.md": {
			Name:        "final",
			TaskID:      "t2",
			AttemptID:   "att-2",
			PayloadID:   "pay-2",
			ContentHash: "deadbeef",
			MediaType:   "text/markdown",
			Published:   true,
		},
	}
	if err := workflow.ValidateRunCompletion(run, plan); err != nil {
		t.Fatalf("expected completion invariant to pass with published deliverable, got %v", err)
	}
}

func TestModelRoleToReliabilityRoleMapping(t *testing.T) {
	if r, ok := workflow.ModelRoleReviewer.ToReliabilityRole(); !ok || r != reliability.RoleVerification {
		t.Fatalf("expected reviewer -> verification, got %q (%v)", r, ok)
	}
	if r, ok := workflow.ModelRoleRepairer.ToReliabilityRole(); !ok || r != reliability.RoleRepair {
		t.Fatalf("expected repairer -> repair, got %q (%v)", r, ok)
	}
	if _, ok := workflow.ModelRole("unknown").ToReliabilityRole(); ok {
		t.Fatalf("expected unknown model role to fail mapping")
	}
}

func TestTransitionPrimitivesRace(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = workflow.CanTransitionRun(workflow.RunStatusCreated, workflow.RunStatusRunning)
				_, _ = workflow.TransitionRun(workflow.RunStatusQueued, workflow.RunStatusRunning)
				_ = workflow.CanTransitionTask(workflow.TaskStatusReady, workflow.TaskStatusLeased)
				_, _ = workflow.TransitionTask(workflow.TaskStatusValidating, workflow.TaskStatusAccepted)
				_, _ = workflow.TransitionAttempt(workflow.AttemptStatusRunning, workflow.AttemptStatusValidating)
			}
		}()
	}
	wg.Wait()
}

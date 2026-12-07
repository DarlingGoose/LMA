package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

// ExecutorConfig wires the narrow, testable ports used by Executor.
type ExecutorConfig struct {
	Store        workflow.RunStore
	Catalog      workflow.CapabilityCatalog
	Capabilities workflow.CapabilityExecutor
	Models       workflow.ModelRunner
	Validator    workflow.StageValidator
	Admitter     workflow.ResourceAdmitter
	Clock        workflow.Clock
	WorkerID     string
	Limits       DAGLimits
}

// Executor deterministically executes a validated workflow plan using durable
// state, lease fencing, staged payloads, mandatory structural validation, and
// configured reliability hooks.
//
// Phase 1 executes ready tasks sequentially (supporting single small local models).
// Parallel distributed scheduling extends this in AGT-08.
type Executor struct {
	cfg ExecutorConfig
}

// NewExecutor creates a new workflow Executor.
func NewExecutor(cfg ExecutorConfig) (*Executor, error) {
	if cfg.Store == nil {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "workflow store is required")
	}
	if cfg.Clock == nil {
		cfg.Clock = workflow.RealClock{}
	}
	if cfg.WorkerID == "" {
		cfg.WorkerID = "worker-" + uuid.NewString()
	}
	cfg.Limits = cfg.Limits.withDefaults()
	return &Executor{cfg: cfg}, nil
}

// ExecuteRun executes the active plan of a persisted run to a terminal state.
func (e *Executor) ExecuteRun(ctx context.Context, auth reliability.AuthContext, projectID, runID string) (workflow.Run, error) {
	run, err := e.cfg.Store.GetRun(ctx, projectID, runID)
	if err != nil {
		return workflow.Run{}, err
	}
	if run.Status.IsTerminal() {
		return run, nil
	}
	plan, err := e.cfg.Store.GetPlanRevision(ctx, projectID, runID, run.ActivePlanRevision)
	if err != nil {
		return workflow.Run{}, err
	}

	// Validate DAG fail-closed before any task effect occurs.
	dag, err := ValidatePlan(ctx, auth, run.Scope, plan, e.cfg.Catalog, e.cfg.Limits)
	if err != nil {
		failedRun := e.failRun(ctx, run, workflow.CodeOf(err), err.Error())
		return failedRun, err
	}

	// Transition run to running via CAS.
	if run.Status == workflow.RunStatusCreated {
		run, err = e.transitionRunStatus(ctx, run, workflow.RunStatusQueued, "run.queued")
		if err != nil {
			return workflow.Run{}, err
		}
	}
	if run.Status == workflow.RunStatusQueued || run.Status == workflow.RunStatusPaused {
		run, err = e.transitionRunStatus(ctx, run, workflow.RunStatusRunning, "run.running")
		if err != nil {
			return workflow.Run{}, err
		}
	}

	var runWarnings []string
	var unknownEffectSeen bool

	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			canceled := e.cancelRun(ctx, run, ctxErr.Error())
			return canceled, ctxErr
		}

		stateList, err := e.cfg.Store.ListTaskStates(ctx, projectID, runID)
		if err != nil {
			return run, err
		}
		states := make(map[string]workflow.TaskState, len(stateList))
		for _, ts := range stateList {
			states[ts.TaskID] = ts
			if ts.Status == workflow.TaskStatusUnknownEffect {
				unknownEffectSeen = true
			}
		}

		// Skip optional tasks whose dependencies cannot be satisfied.
		skippable := dag.SkippableOptionalTasks(states)
		for _, taskID := range skippable {
			ts, serr := e.cfg.Store.SkipTask(ctx, projectID, runID, taskID, "upstream dependency not accepted", e.cfg.Clock.Now())
			if serr == nil {
				states[taskID] = ts
			}
		}

		ready := dag.ReadyTasks(states)
		if len(ready) == 0 {
			break
		}

		// Deterministic sequential execution: pick lexicographically first ready task.
		taskID := ready[0]
		task := dag.TasksByID[taskID]

		warnings, unk, execErr := e.executeTask(ctx, auth, run, plan, task, states)
		if len(warnings) > 0 {
			runWarnings = append(runWarnings, warnings...)
		}
		if unk {
			unknownEffectSeen = true
		}
		if execErr != nil && (errors.Is(execErr, context.Canceled) || errors.Is(execErr, context.DeadlineExceeded)) {
			canceled := e.cancelRun(ctx, run, execErr.Error())
			return canceled, execErr
		}
	}

	return e.finalizeRun(ctx, run, dag, runWarnings, unknownEffectSeen)
}

func (e *Executor) executeTask(
	ctx context.Context,
	auth reliability.AuthContext,
	run workflow.Run,
	plan workflow.PlanRevision,
	task workflow.TaskSpec,
	states map[string]workflow.TaskState,
) (warnings []string, unknownEffect bool, err error) {
	now := e.cfg.Clock.Now()
	attemptID := "att-" + uuid.NewString()

	att, err := e.cfg.Store.LeaseTaskAttempt(ctx, run.Scope.ProjectID, run.ID, task.ID, plan.Revision, e.cfg.WorkerID, attemptID, now)
	if err != nil {
		return nil, false, err
	}

	// Bind immutable inputs strictly from initial literal inputs or accepted ancestor outputs.
	resolvedInputs, err := e.bindImmutableInputs(ctx, run, task, states)
	if err != nil {
		_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, workflow.CodeOf(err), err.Error(), e.cfg.Clock.Now())
		return nil, false, err
	}

	att, err = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusRunning, workflow.TaskStatusRunning, "", "", e.cfg.Clock.Now())
	if err != nil {
		return nil, false, err
	}

	if e.cfg.Admitter != nil {
		adm, aerr := e.cfg.Admitter.Acquire(ctx, auth, run.Scope, task)
		if aerr != nil {
			_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, workflow.CodeOf(aerr), aerr.Error(), e.cfg.Clock.Now())
			return nil, false, aerr
		}
		defer adm.Release()
	}

	var (
		mediaType string
		payload   []byte
		receipts  []workflow.ExecutionReceipt
		route     *workflow.RouteAudit
		runErr    error
	)

	switch task.Kind {
	case workflow.TaskKindTool, workflow.TaskKindArtifact:
		if e.cfg.Capabilities == nil {
			runErr = workflow.NewError(workflow.ErrCodeCapabilityNotFound, "capability executor is not configured")
		} else if task.Capability == nil {
			runErr = workflow.NewError(workflow.ErrCodeInvalidContract, "capability task missing capability spec")
		} else {
			res, cerr := e.cfg.Capabilities.Execute(ctx, auth, workflow.CapabilityCallRequest{
				RunID:        run.ID,
				TaskID:       task.ID,
				AttemptID:    att.ID,
				Scope:        run.Scope,
				CapabilityID: task.Capability.CapabilityID,
				Version:      task.Capability.Version,
				Arguments:    task.Arguments,
				Inputs:       resolvedInputs,
			})
			receipts = append(receipts, res.Receipt)
			if cerr != nil {
				runErr = cerr
			} else {
				mediaType = res.MediaType
				payload = res.Payload
			}
		}
	case workflow.TaskKindReason, workflow.TaskKindGenerate, workflow.TaskKindValidate, workflow.TaskKindDecision:
		if e.cfg.Models == nil {
			runErr = workflow.NewError(workflow.ErrCodeInternal, "model runner is not configured")
		} else {
			res, merr := e.cfg.Models.RunModel(ctx, auth, workflow.ModelCallRequest{
				RunID:          run.ID,
				TaskID:         task.ID,
				AttemptID:      att.ID,
				Scope:          run.Scope,
				Task:           task,
				Objective:      run.Snapshot.Objective,
				Constraints:    run.Snapshot.Constraints,
				ResolvedInputs: resolvedInputs,
			})
			if merr != nil {
				runErr = merr
			} else {
				mediaType = res.MediaType
				payload = res.Payload
				auditCopy := res.Audit
				route = &auditCopy
			}
		}
	case workflow.TaskKindApproval:
		runErr = workflow.NewError(workflow.ErrCodeApprovalRequired, "approval tasks require AGT-11 approval gates")
	default:
		runErr = workflow.NewError(workflow.ErrCodeInvalidContract, fmt.Sprintf("unsupported task kind %q", task.Kind))
	}

	if runErr != nil {
		return e.handleExecutionError(ctx, run, task, att, runErr)
	}

	// Stage output payload privately (published = false).
	payloadID := "pay-" + uuid.NewString()
	staged, err := e.cfg.Store.StagePayload(ctx, workflow.PayloadRecord{
		PayloadID: payloadID,
		RunID:     run.ID,
		ProjectID: run.Scope.ProjectID,
		TaskID:    task.ID,
		AttemptID: att.ID,
		MediaType: mediaType,
		CreatedAt: e.cfg.Clock.Now(),
	}, payload)
	if err != nil {
		_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, workflow.CodeOf(err), err.Error(), e.cfg.Clock.Now())
		return nil, false, err
	}

	att, err = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusValidating, workflow.TaskStatusValidating, "", "", e.cfg.Clock.Now())
	if err != nil {
		return nil, false, err
	}

	// 1. Always-on mandatory structural validation (runs even in reliability Off).
	if serr := validateStructuralOutput(task, mediaType, payload); serr != nil {
		nextTaskStatus := workflow.TaskStatusFailed
		if canRetryAttempt(task, att.AttemptNumber, serr) {
			nextTaskStatus = workflow.TaskStatusReady
		}
		_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusFailed, nextTaskStatus, workflow.ErrCodeValidationFailed, serr.Error(), e.cfg.Clock.Now())
		return nil, false, serr
	}

	// 2. Configured stage validator hook (AGT-10 reliability adapter).
	// Never mark unimplemented checks passed.
	valStatus := workflow.ValidationStatusBypassed
	srcCoverage := workflow.SourceCoverageUnknown
	var relReport *reliability.Report
	var stageWarnings []string

	if e.cfg.Validator != nil {
		vres, verr := e.cfg.Validator.ValidateStage(ctx, auth, workflow.StageValidationRequest{
			Run:       run,
			Task:      task,
			Attempt:   att,
			MediaType: mediaType,
			Payload:   payload,
			Receipts:  receipts,
		})
		if verr != nil {
			_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, workflow.CodeOf(verr), verr.Error(), e.cfg.Clock.Now())
			return nil, false, verr
		}
		valStatus = vres.Status
		if vres.SourceCoverage.Valid() {
			srcCoverage = vres.SourceCoverage
		}
		relReport = vres.Report
		stageWarnings = append(stageWarnings, vres.Warnings...)
		if !vres.Accepted {
			code := vres.ErrorCode
			if code == "" {
				code = workflow.ErrCodeValidationFailed
			}
			msg := vres.ErrorMessage
			if msg == "" {
				msg = "stage validation rejected candidate output"
			}
			_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, code, msg, e.cfg.Clock.Now())
			return stageWarnings, false, workflow.NewError(code, msg)
		}
	} else if task.Validation.RequireSemanticCheck {
		// Fail closed: never mark an unimplemented required check as passed.
		err := workflow.NewError(workflow.ErrCodeValidationFailed, "semantic validation required but no StageValidator is configured")
		_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, workflow.ErrCodeValidationFailed, err.Error(), e.cfg.Clock.Now())
		return nil, false, err
	} else {
		// Structural validation passed; reliability validator not attached.
		if len(task.ExpectedOutput.Schema) > 0 {
			valStatus = workflow.ValidationStatusPassed
		}
	}

	// Atomic acceptance commit guarded by lease epoch fencing.
	commitTime := e.cfg.Clock.Now()
	att.Status = workflow.AttemptStatusAccepted
	att.ValidationStatus = valStatus
	att.SourceCoverage = srcCoverage
	att.RouteAudit = route
	att.ReliabilityReport = relReport
	att.Warnings = stageWarnings
	att.UpdatedAt = commitTime
	att.Output = &workflow.OutputRef{
		Name:        task.ExpectedOutput.OutputName,
		TaskID:      task.ID,
		AttemptID:   att.ID,
		PayloadID:   staged.PayloadID,
		ContentHash: staged.ContentHash,
		MediaType:   staged.MediaType,
		ByteSize:    staged.ByteSize,
		Published:   true,
		CommittedAt: commitTime,
	}

	if _, err := e.cfg.Store.CommitAttemptAcceptance(ctx, run.Scope.ProjectID, att, &workflow.OutboxEvent{
		Type:      "task.accepted",
		Status:    string(workflow.TaskStatusAccepted),
		CreatedAt: commitTime,
	}); err != nil {
		return stageWarnings, false, err
	}
	return stageWarnings, false, nil
}

func (e *Executor) handleExecutionError(
	ctx context.Context,
	run workflow.Run,
	task workflow.TaskSpec,
	att workflow.TaskAttempt,
	runErr error,
) ([]string, bool, error) {
	code := workflow.CodeOf(runErr)
	now := e.cfg.Clock.Now()

	if code == workflow.ErrCodeUnknownEffect {
		_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusUnknownEffect, workflow.TaskStatusUnknownEffect, code, runErr.Error(), now)
		return nil, true, runErr
	}
	if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) || code == workflow.ErrCodeCanceled {
		_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusCanceled, workflow.TaskStatusCanceled, code, runErr.Error(), now)
		return nil, false, runErr
	}
	nextTaskStatus := workflow.TaskStatusFailed
	if canRetryAttempt(task, att.AttemptNumber, runErr) {
		nextTaskStatus = workflow.TaskStatusReady
	}
	_, _ = e.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusFailed, nextTaskStatus, code, runErr.Error(), now)
	return nil, false, runErr
}

func canRetryAttempt(task workflow.TaskSpec, attemptNumber int, err error) bool {
	if attemptNumber >= task.EffectiveMaxAttempts() {
		return false
	}
	if task.RetryClass == workflow.RetryNone || task.RetryClass == workflow.RetryReconcileOnly {
		return false
	}
	return workflow.IsRetryable(err)
}

func (e *Executor) bindImmutableInputs(
	ctx context.Context,
	run workflow.Run,
	task workflow.TaskSpec,
	states map[string]workflow.TaskState,
) (map[string][]byte, error) {
	resolved := make(map[string][]byte, len(task.Inputs))
	for _, in := range task.Inputs {
		switch in.Kind {
		case workflow.InputRefLiteral:
			resolved[in.Name] = append([]byte(nil), in.Literal...)
		case workflow.InputRefUpstreamOutput:
			st, ok := states[in.TaskID]
			if !ok || st.Status != workflow.TaskStatusAccepted || st.AcceptedOutput == nil || !st.AcceptedOutput.Published {
				return nil, workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("upstream task %q has no accepted published output", in.TaskID))
			}
			rec, data, err := e.cfg.Store.ReadPayload(ctx, run.Scope.ProjectID, st.AcceptedOutput.PayloadID, false)
			if err != nil {
				return nil, err
			}
			if rec.ContentHash != st.AcceptedOutput.ContentHash {
				return nil, workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("upstream payload hash mismatch for task %q", in.TaskID))
			}
			resolved[in.Name] = data
		case workflow.InputRefExistingResource:
			if in.ProjectID != run.Scope.ProjectID {
				return nil, workflow.NewError(workflow.ErrCodeCrossProjectRef, "input resource project mismatch")
			}
			resolved[in.Name] = []byte(in.ResourceID)
		case workflow.InputRefProposedArtifact:
			resolved[in.Name] = []byte(in.ArtifactPath)
		}
	}
	return resolved, nil
}

func validateStructuralOutput(task workflow.TaskSpec, mediaType string, payload []byte) error {
	bounds := task.ExpectedOutput
	size := int64(len(payload))
	if bounds.MinBytes > 0 && size < bounds.MinBytes {
		return workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("output size %d is below min_bytes %d", size, bounds.MinBytes))
	}
	maxBytes := bounds.MaxBytes
	if maxBytes <= 0 || maxBytes > workflow.DefaultMaxPayloadBytes {
		maxBytes = workflow.DefaultMaxPayloadBytes
	}
	if size > maxBytes {
		return workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("output size %d exceeds max_bytes %d", size, maxBytes))
	}
	if len(bytes.TrimSpace(bounds.Schema)) > 0 {
		res, err := reliability.ValidateJSONAgainstSchema(bounds.Schema, payload, reliability.SchemaOptions{})
		if err != nil {
			return workflow.WrapError(workflow.ErrCodeValidationFailed, "output schema validation error", err)
		}
		if res.Status != reliability.StatusPassed {
			return workflow.NewError(workflow.ErrCodeValidationFailed, "output failed JSON schema validation: "+res.Summary)
		}
	}
	for _, pred := range task.CompletionPredicates {
		switch pred.Kind {
		case workflow.PredicateNonEmpty:
			if len(bytes.TrimSpace(payload)) == 0 {
				return workflow.NewError(workflow.ErrCodeValidationFailed, "completion predicate non_empty failed")
			}
		case workflow.PredicateFieldEquals:
			var obj map[string]any
			if err := json.Unmarshal(payload, &obj); err != nil {
				return workflow.WrapError(workflow.ErrCodeValidationFailed, "field_equals requires JSON object output", err)
			}
			val, ok := lookupFieldPath(obj, pred.FieldPath)
			if !ok {
				return workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("field_equals path %q missing", pred.FieldPath))
			}
			gotRaw, _ := json.Marshal(val)
			var expVal any
			_ = json.Unmarshal(pred.ExpectedValue, &expVal)
			expRaw, _ := json.Marshal(expVal)
			if !bytes.Equal(gotRaw, expRaw) {
				return workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("field_equals %q mismatch: got %s, want %s", pred.FieldPath, gotRaw, expRaw))
			}
		}
	}
	_ = mediaType
	return nil
}

func lookupFieldPath(obj map[string]any, path string) (any, bool) {
	parts := strings.Split(path, ".")
	var cur any = obj
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, exists := m[p]
		if !exists {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

func (e *Executor) finalizeRun(
	ctx context.Context,
	run workflow.Run,
	dag *ValidatedDAG,
	warnings []string,
	unknownEffectSeen bool,
) (workflow.Run, error) {
	stateList, err := e.cfg.Store.ListTaskStates(ctx, run.Scope.ProjectID, run.ID)
	if err != nil {
		return run, err
	}
	states := make(map[string]workflow.TaskState, len(stateList))
	acceptedCount := 0
	requiredFailed := false
	for _, ts := range stateList {
		states[ts.TaskID] = ts
		if ts.Status == workflow.TaskStatusAccepted {
			acceptedCount++
		}
		spec := dag.TasksByID[ts.TaskID]
		if !spec.Optional && ts.Status != workflow.TaskStatusAccepted {
			requiredFailed = true
		}
	}

	deliverables := make(map[string]workflow.OutputRef)
	missingRequiredDeliverable := false
	for _, del := range dag.Plan.Deliverables {
		st := states[del.SourceTaskID]
		if st.Status == workflow.TaskStatusAccepted && st.AcceptedOutput != nil && st.AcceptedOutput.Published {
			deliverables[del.Name] = *st.AcceptedOutput
		} else if del.Required {
			missingRequiredDeliverable = true
		}
	}

	next := run
	now := e.cfg.Clock.Now()
	next.DeliverableOutputs = deliverables
	next.Warnings = append(next.Warnings, warnings...)
	next.UpdatedAt = now
	next.CompletedAt = &now

	switch {
	case missingRequiredDeliverable || requiredFailed || unknownEffectSeen:
		if acceptedCount > 0 || len(deliverables) > 0 {
			next.Status = workflow.RunStatusPartial
		} else {
			next.Status = workflow.RunStatusFailed
		}
		if unknownEffectSeen {
			next.ErrorCode = workflow.ErrCodeUnknownEffect
			next.ErrorMessage = "one or more tasks terminated with unknown_effect"
		} else if missingRequiredDeliverable {
			next.ErrorCode = workflow.ErrCodeDeliverableMissing
			next.ErrorMessage = "one or more required deliverables were not produced"
		} else {
			next.ErrorCode = workflow.ErrCodeValidationFailed
			next.ErrorMessage = "one or more required tasks did not succeed"
		}
		next.ValidationStatus = workflow.ValidationStatusFailed
	case len(next.Warnings) > 0:
		next.Status = workflow.RunStatusCompletedWithWarnings
		next.ValidationStatus = workflow.ValidationStatusPassedWithWarning
	default:
		next.Status = workflow.RunStatusCompleted
		next.ValidationStatus = workflow.ValidationStatusPassed
	}

	if err := workflow.ValidateRunCompletion(next, dag.Plan); err != nil {
		return run, err
	}
	updated, err := e.cfg.Store.TransitionRun(ctx, run.Scope.ProjectID, run.ID, run.Version, next, &workflow.OutboxEvent{
		Type:      "run." + string(next.Status),
		Status:    string(next.Status),
		CreatedAt: now,
	})
	if err != nil {
		return run, err
	}
	return updated, nil
}

func (e *Executor) transitionRunStatus(ctx context.Context, run workflow.Run, target workflow.RunStatus, eventType string) (workflow.Run, error) {
	next := run
	now := e.cfg.Clock.Now()
	next.Status = target
	next.UpdatedAt = now
	return e.cfg.Store.TransitionRun(ctx, run.Scope.ProjectID, run.ID, run.Version, next, &workflow.OutboxEvent{
		Type:      eventType,
		Status:    string(target),
		CreatedAt: now,
	})
}

func (e *Executor) failRun(ctx context.Context, run workflow.Run, code workflow.ErrorCode, msg string) workflow.Run {
	next := run
	now := e.cfg.Clock.Now()
	next.Status = workflow.RunStatusFailed
	next.ValidationStatus = workflow.ValidationStatusFailed
	next.ErrorCode = code
	next.ErrorMessage = msg
	next.UpdatedAt = now
	next.CompletedAt = &now
	updated, err := e.cfg.Store.TransitionRun(ctx, run.Scope.ProjectID, run.ID, run.Version, next, &workflow.OutboxEvent{
		Type:      "run.failed",
		Status:    string(workflow.RunStatusFailed),
		CreatedAt: now,
	})
	if err != nil {
		return next
	}
	return updated
}

func (e *Executor) cancelRun(ctx context.Context, run workflow.Run, reason string) workflow.Run {
	bg := context.Background()
	now := e.cfg.Clock.Now()
	cur := run
	if cur.Status != workflow.RunStatusCanceling && workflow.CanTransitionRun(cur.Status, workflow.RunStatusCanceling) {
		canceling := cur
		canceling.Status = workflow.RunStatusCanceling
		canceling.UpdatedAt = now
		if u, err := e.cfg.Store.TransitionRun(bg, cur.Scope.ProjectID, cur.ID, cur.Version, canceling, &workflow.OutboxEvent{
			Type:      "run.canceling",
			Status:    string(workflow.RunStatusCanceling),
			CreatedAt: now,
		}); err == nil {
			cur = u
		}
	}
	next := cur
	next.Status = workflow.RunStatusCanceled
	next.ErrorCode = workflow.ErrCodeCanceled
	next.ErrorMessage = reason
	next.UpdatedAt = now
	next.CompletedAt = &now
	if u, err := e.cfg.Store.TransitionRun(bg, cur.Scope.ProjectID, cur.ID, cur.Version, next, &workflow.OutboxEvent{
		Type:      "run.canceled",
		Status:    string(workflow.RunStatusCanceled),
		CreatedAt: now,
	}); err == nil {
		return u
	}
	return next
}

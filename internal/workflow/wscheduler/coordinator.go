package wscheduler

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/google/uuid"
)

// ScheduleEvent is a privacy-safe task/queue telemetry event.
// It NEVER carries raw prompts, candidate drafts, or private evidence content.
type ScheduleEvent struct {
	Type        string    `json:"type"`
	RunID       string    `json:"run_id"`
	TaskID      string    `json:"task_id"`
	AttemptID   string    `json:"attempt_id,omitempty"`
	WorkerID    string    `json:"worker_id"`
	LeaseEpoch  int64     `json:"lease_epoch,omitempty"`
	QueueWaitMS int64     `json:"queue_wait_ms,omitempty"`
	ExecutionMS int64     `json:"execution_ms,omitempty"`
	Status      string    `json:"status,omitempty"`
	ErrorCode   string    `json:"error_code,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
}

// EventSink receives privacy-safe scheduling events.
type EventSink func(ev ScheduleEvent)

// PreCommitAuthorizer rechecks authorization right before committing a task
// attempt so revoked grants cannot commit stale work.
type PreCommitAuthorizer func(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, task workflow.TaskSpec) error

// ApprovalGate persists and evaluates a task's exact approval before any lease
// or execution slot is acquired.
type ApprovalGate interface {
	CheckOrRequest(ctx context.Context, run workflow.Run, plan workflow.PlanRevision, task workflow.TaskSpec) (state string, approvalID string, err error)
}

// CoordinatorConfig wires a distributed/parallel workflow coordinator.
type CoordinatorConfig struct {
	Store         workflow.RunStore
	Catalog       workflow.CapabilityCatalog
	Capabilities  workflow.CapabilityExecutor
	Models        workflow.ModelRunner
	Validator     workflow.StageValidator
	Admitter      workflow.ResourceAdmitter
	CapacityPool  *CapacityPool
	Budget        BudgetAccountant
	PreCommitAuth PreCommitAuthorizer
	Approvals     ApprovalGate
	Events        EventSink
	Clock         workflow.Clock
	WorkerID      string
	Limits        ConcurrencyLimits
	DAGLimits     engine.DAGLimits
}

// Coordinator executes ready DAG tasks concurrently up to configured run,
// actor, and server caps using durable leases, fencing epochs, transactional
// budget reservations, and deadlock-free generation/verification admission.
type Coordinator struct {
	cfg        CoordinatorConfig
	mu         sync.Mutex
	serverSem  chan struct{}
	actorCount map[string]int
}

// NewCoordinator constructs a Coordinator.
func NewCoordinator(cfg CoordinatorConfig) (*Coordinator, error) {
	if cfg.Store == nil {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "wscheduler requires a RunStore")
	}
	if cfg.Clock == nil {
		cfg.Clock = workflow.RealClock{}
	}
	if cfg.WorkerID == "" {
		cfg.WorkerID = "pod-" + uuid.NewString()
	}
	cfg.Limits = cfg.Limits.withDefaults()
	return &Coordinator{
		cfg:        cfg,
		serverSem:  make(chan struct{}, cfg.Limits.MaxServer),
		actorCount: make(map[string]int),
	}, nil
}

// ExecuteRun drives a persisted run to a terminal state using bounded parallel
// fan-out of ready tasks and deterministic fan-in. Multiple Coordinator instances
// (simulating multiple API pods) may safely call ExecuteRun / StepRun against
// the same shared RunStore; lease epoch fencing guarantees only one worker can
// commit each attempt.
func (c *Coordinator) ExecuteRun(ctx context.Context, auth reliability.AuthContext, projectID, runID string) (workflow.Run, error) {
	run, err := c.cfg.Store.GetRun(ctx, projectID, runID)
	if err != nil {
		return workflow.Run{}, err
	}
	if run.Status.IsTerminal() {
		return run, nil
	}
	plan, err := c.cfg.Store.GetPlanRevision(ctx, projectID, runID, run.ActivePlanRevision)
	if err != nil {
		return workflow.Run{}, err
	}
	dag, err := engine.ValidatePlan(ctx, auth, run.Scope, plan, c.cfg.Catalog, c.cfg.Limits.toDAG(c.cfg.DAGLimits))
	if err != nil {
		return c.failRun(ctx, run, workflow.CodeOf(err), err.Error()), err
	}

	// Best-effort CAS transition to running (another pod may have already transitioned it).
	if run.Status == workflow.RunStatusCreated {
		if next, terr := c.tryTransitionRun(ctx, run, workflow.RunStatusQueued); terr == nil {
			run = next
		} else {
			run, _ = c.cfg.Store.GetRun(ctx, projectID, runID)
		}
	}
	if run.Status == workflow.RunStatusQueued || run.Status == workflow.RunStatusPaused || run.Status == workflow.RunStatusWaitingApproval {
		if next, terr := c.tryTransitionRun(ctx, run, workflow.RunStatusRunning); terr == nil {
			run = next
		} else {
			run, _ = c.cfg.Store.GetRun(ctx, projectID, runID)
		}
	}

	maxPerRun := c.cfg.Limits.MaxPerRun
	if run.Snapshot.Budget.MaxConcurrency > 0 && run.Snapshot.Budget.MaxConcurrency < maxPerRun {
		maxPerRun = run.Snapshot.Budget.MaxConcurrency
	}
	if maxPerRun < 1 {
		maxPerRun = 1
	}

	var unknownEffectSeen bool

	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return c.cancelRun(ctx, run, ctxErr.Error()), ctxErr
		}

		// Reload latest run in case another pod already terminated it.
		latestRun, err := c.cfg.Store.GetRun(ctx, projectID, runID)
		if err != nil {
			return run, err
		}
		run = latestRun
		if run.Status.IsTerminal() {
			return run, nil
		}

		stateList, err := c.cfg.Store.ListTaskStates(ctx, projectID, runID)
		if err != nil {
			return run, err
		}
		states := make(map[string]workflow.TaskState, len(stateList))
		var leasedInFlight int
		for _, ts := range stateList {
			states[ts.TaskID] = ts
			if ts.Status == workflow.TaskStatusUnknownEffect {
				unknownEffectSeen = true
			}
			if ts.Status == workflow.TaskStatusLeased || ts.Status == workflow.TaskStatusRunning || ts.Status == workflow.TaskStatusValidating {
				leasedInFlight++
			}
		}

		// Skip optional tasks whose upstream dependencies cannot be satisfied.
		for _, taskID := range dag.SkippableOptionalTasks(states) {
			if ts, serr := c.cfg.Store.SkipTask(ctx, projectID, runID, taskID, "upstream dependency not accepted", c.cfg.Clock.Now()); serr == nil {
				states[taskID] = ts
			}
		}

		ready := dag.ReadyTasks(states)
		approvalIDs := make(map[string]string)
		waitingApproval := false
		runnable := make([]string, 0, len(ready))
		for _, taskID := range ready {
			spec := dag.TasksByID[taskID]
			if spec.Kind != workflow.TaskKindApproval && !spec.Approval.Required {
				runnable = append(runnable, taskID)
				continue
			}
			if c.cfg.Approvals == nil {
				return c.failRun(ctx, run, workflow.ErrCodeApprovalRequired, "approval gate is not configured"), nil
			}
			state, id, aerr := c.cfg.Approvals.CheckOrRequest(ctx, run, plan, spec)
			if aerr != nil {
				return c.failRun(ctx, run, workflow.CodeOf(aerr), aerr.Error()), aerr
			}
			switch state {
			case "approved":
				approvalIDs[taskID] = id
				runnable = append(runnable, taskID)
			case "pending":
				waitingApproval = true
			default:
				return c.failRun(ctx, run, workflow.ErrCodeApprovalInvalid, "approval was denied or expired"), nil
			}
		}
		ready = runnable
		if len(ready) == 0 {
			if waitingApproval {
				if next, terr := c.tryTransitionRun(ctx, run, workflow.RunStatusWaitingApproval); terr == nil {
					run = next
				}
				return run, nil
			}
			if leasedInFlight > 0 {
				// Another pod currently owns an active task; wait briefly and re-poll.
				select {
				case <-ctx.Done():
					return c.cancelRun(ctx, run, ctx.Err().Error()), ctx.Err()
				case <-time.After(5 * time.Millisecond):
					continue
				}
			}
			break
		}

		// Dispatch up to maxPerRun ready tasks concurrently (serial when maxPerRun == 1).
		batchSize := len(ready)
		if batchSize > maxPerRun {
			batchSize = maxPerRun
		}
		batch := ready[:batchSize]

		var wg sync.WaitGroup
		var mu sync.Mutex
		var batchFatalErr error

		for _, taskID := range batch {
			spec := dag.TasksByID[taskID]
			wg.Add(1)
			go func(spec workflow.TaskSpec) {
				defer wg.Done()
				unk, execErr := c.executeOneTask(ctx, auth, run, plan, spec, states, approvalIDs[spec.ID])
				mu.Lock()
				if unk {
					unknownEffectSeen = true
				}
				if execErr != nil && batchFatalErr == nil && (workflow.CodeOf(execErr) == workflow.ErrCodeCanceled || workflow.CodeOf(execErr) == workflow.ErrCodeBudgetExhausted) {
					batchFatalErr = execErr
				}
				mu.Unlock()
			}(spec)
		}
		wg.Wait()

		if batchFatalErr != nil {
			if workflow.CodeOf(batchFatalErr) == workflow.ErrCodeCanceled {
				return c.cancelRun(ctx, run, batchFatalErr.Error()), batchFatalErr
			}
			return c.failRun(ctx, run, workflow.CodeOf(batchFatalErr), batchFatalErr.Error()), nil
		}
	}

	return c.finalizeRun(ctx, run, plan, unknownEffectSeen)
}

func (l ConcurrencyLimits) toDAG(dl engine.DAGLimits) engine.DAGLimits {
	return dl
}

func (c *Coordinator) acquireConcurrency(ctx context.Context, actorID string) (func(), error) {
	select {
	case c.serverSem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	for {
		c.mu.Lock()
		if c.actorCount[actorID] < c.cfg.Limits.MaxPerActor {
			c.actorCount[actorID]++
			c.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					c.mu.Lock()
					c.actorCount[actorID]--
					c.mu.Unlock()
					<-c.serverSem
				})
			}, nil
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			<-c.serverSem
			return nil, ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
}

func (c *Coordinator) executeOneTask(
	ctx context.Context,
	auth reliability.AuthContext,
	run workflow.Run,
	plan workflow.PlanRevision,
	spec workflow.TaskSpec,
	states map[string]workflow.TaskState,
	approvalID string,
) (unknownEffect bool, fatalErr error) {
	// 1. Acquire server + actor concurrency slot.
	releaseConc, err := c.acquireConcurrency(ctx, run.Scope.PrincipalID)
	if err != nil {
		return false, err
	}
	defer releaseConc()

	// 2. Lease task atomically in shared RunStore (multi-pod fencing).
	attemptID := "att-" + uuid.NewString()
	attempt, err := c.cfg.Store.LeaseTaskAttempt(ctx, run.Scope.ProjectID, run.ID, spec.ID, plan.Revision, c.cfg.WorkerID, attemptID, c.cfg.Clock.Now())
	if err != nil {
		// Conflict means another pod leased this task first; skip cleanly.
		if workflow.CodeOf(err) == workflow.ErrCodeConflict || workflow.CodeOf(err) == workflow.ErrCodeInvalidTransition {
			return false, nil
		}
		return false, err
	}

	c.emit(ScheduleEvent{
		Type:       "task.leased",
		RunID:      run.ID,
		TaskID:     spec.ID,
		AttemptID:  attempt.ID,
		WorkerID:   c.cfg.WorkerID,
		LeaseEpoch: attempt.LeaseEpoch,
		Status:     string(workflow.TaskStatusLeased),
		Timestamp:  c.cfg.Clock.Now(),
	})

	// 3. Reserve shared budget transactionally before invoking model/tool.
	var budgetRes BudgetReservation
	hasBudget := c.cfg.Budget != nil && spec.Kind != workflow.TaskKindApproval
	if hasBudget {
		isTool := spec.Kind == workflow.TaskKindTool || spec.Kind == workflow.TaskKindArtifact
		estTokens := int64(512)
		modelCalls, toolCalls := 1, 0
		if isTool {
			estTokens = 0
			modelCalls, toolCalls = 0, 1
		}
		budgetRes, err = c.cfg.Budget.Reserve(ctx, run.ID, spec.ID, estTokens, modelCalls, toolCalls)
		if err != nil {
			_, _ = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, workflow.CodeOf(err), err.Error(), c.cfg.Clock.Now())
			return false, err
		}
	}

	// 4. Bind immutable inputs strictly from accepted upstream outputs or literals.
	resolvedInputs, err := c.bindImmutableInputs(ctx, run.Scope.ProjectID, spec, states)
	if err != nil {
		if hasBudget {
			c.cfg.Budget.Release(ctx, budgetRes)
		}
		_, _ = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, workflow.CodeOf(err), err.Error(), c.cfg.Clock.Now())
		return false, nil
	}

	// 5. Acquire connector capacity slot (separating queue wait from execution time).
	// CRITICAL: We release this generation slot BEFORE StageValidator runs so
	// mixed generation + verification on a single constrained device never deadlocks.
	var queueWaitMS int64
	var slotRelease func()
	if c.cfg.CapacityPool != nil {
		connID := run.Scope.StorageConnectorID
		if spec.Model != nil && spec.Model.PreferredModel != nil && spec.Model.PreferredModel.ConnectorID != "" {
			connID = spec.Model.PreferredModel.ConnectorID
		}
		adm, waitDur, aerr := c.cfg.CapacityPool.AcquireSlot(ctx, connID)
		queueWaitMS = waitDur.Milliseconds()
		if aerr != nil {
			if hasBudget {
				c.cfg.Budget.Release(ctx, budgetRes)
			}
			_, _ = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusCanceled, workflow.TaskStatusCanceled, workflow.CodeOf(aerr), aerr.Error(), c.cfg.Clock.Now())
			return false, aerr
		}
		slotRelease = adm.Release
	} else if c.cfg.Admitter != nil {
		waitStart := c.cfg.Clock.Now()
		adm, aerr := c.cfg.Admitter.Acquire(ctx, auth, run.Scope, spec)
		queueWaitMS = c.cfg.Clock.Now().Sub(waitStart).Milliseconds()
		if aerr != nil {
			if hasBudget {
				c.cfg.Budget.Release(ctx, budgetRes)
			}
			_, _ = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusCanceled, workflow.TaskStatusCanceled, workflow.CodeOf(aerr), aerr.Error(), c.cfg.Clock.Now())
			return false, aerr
		}
		slotRelease = adm.Release
	}

	// Transition attempt to running.
	attempt, err = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusRunning, workflow.TaskStatusRunning, "", "", c.cfg.Clock.Now())
	if err != nil {
		if slotRelease != nil {
			slotRelease()
		}
		if hasBudget {
			c.cfg.Budget.Release(ctx, budgetRes)
		}
		return false, nil
	}

	execStart := c.cfg.Clock.Now()
	var (
		mediaType string
		payload   []byte
		receipts  []workflow.ExecutionReceipt
		audit     *workflow.RouteAudit
		actual    ActualUsage
		execErr   error
	)

	if spec.Kind == workflow.TaskKindApproval {
		mediaType = "application/json"
		payload = []byte(`{"approved":true}`)
	} else if spec.Kind == workflow.TaskKindTool || spec.Kind == workflow.TaskKindArtifact {
		if c.cfg.Capabilities == nil || spec.Capability == nil {
			execErr = workflow.NewError(workflow.ErrCodeCapabilityNotFound, "capability executor not configured")
		} else {
			res, cerr := c.cfg.Capabilities.Execute(ctx, auth, workflow.CapabilityCallRequest{
				RunID:        run.ID,
				TaskID:       spec.ID,
				AttemptID:    attempt.ID,
				Scope:        run.Scope,
				CapabilityID: spec.Capability.CapabilityID,
				Version:      spec.Capability.Version,
				Arguments:    spec.Arguments,
				Inputs:       resolvedInputs,
				ApprovalID:   approvalID,
				PlanRevision: plan.Revision,
			})
			if res.Receipt.CallID != "" {
				receipts = append(receipts, res.Receipt)
			}
			mediaType = res.MediaType
			payload = res.Payload
			actual.ToolCall = 1
			execErr = cerr
		}
	} else {
		if c.cfg.Models == nil {
			execErr = workflow.NewError(workflow.ErrCodeInternal, "model runner not configured")
		} else {
			res, merr := c.cfg.Models.RunModel(ctx, auth, workflow.ModelCallRequest{
				RunID:          run.ID,
				TaskID:         spec.ID,
				AttemptID:      attempt.ID,
				Scope:          run.Scope,
				Task:           spec,
				Objective:      run.Snapshot.Objective,
				Constraints:    run.Snapshot.Constraints,
				ResolvedInputs: resolvedInputs,
			})
			mediaType = res.MediaType
			payload = res.Payload
			aCopy := res.Audit
			audit = &aCopy
			actual.ModelCall = 1
			actual.Tokens = res.Audit.InputTokens + res.Audit.OutputTokens
			execErr = merr
		}
	}
	execMS := c.cfg.Clock.Now().Sub(execStart).Milliseconds()

	// Release generation capacity slot immediately BEFORE validation so verifier
	// can reuse the same constrained connector without nested admission deadlock.
	if slotRelease != nil {
		slotRelease()
	}

	if hasBudget {
		_ = c.cfg.Budget.Reconcile(ctx, budgetRes, actual)
	}

	if execErr != nil {
		code := workflow.CodeOf(execErr)
		isExternalMut := spec.Capability != nil && spec.Capability.EffectClass == workflow.EffectExternalMutation
		if code == workflow.ErrCodeUnknownEffect || (isExternalMut && (code == workflow.ErrCodeDeadlineExceeded || code == workflow.ErrCodeCanceled)) {
			_, _ = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusUnknownEffect, workflow.TaskStatusUnknownEffect, workflow.ErrCodeUnknownEffect, execErr.Error(), c.cfg.Clock.Now())
			c.emit(ScheduleEvent{Type: "task.unknown_effect", RunID: run.ID, TaskID: spec.ID, AttemptID: attempt.ID, WorkerID: c.cfg.WorkerID, LeaseEpoch: attempt.LeaseEpoch, QueueWaitMS: queueWaitMS, ExecutionMS: execMS, Status: string(workflow.TaskStatusUnknownEffect), ErrorCode: string(workflow.ErrCodeUnknownEffect), Timestamp: c.cfg.Clock.Now()})
			return true, nil
		}
		_, _ = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, code, execErr.Error(), c.cfg.Clock.Now())
		c.emit(ScheduleEvent{Type: "task.failed", RunID: run.ID, TaskID: spec.ID, AttemptID: attempt.ID, WorkerID: c.cfg.WorkerID, LeaseEpoch: attempt.LeaseEpoch, QueueWaitMS: queueWaitMS, ExecutionMS: execMS, Status: string(workflow.TaskStatusFailed), ErrorCode: string(code), Timestamp: c.cfg.Clock.Now()})
		return false, nil
	}

	// 6. Stage payload outside public visibility.
	hash := workflow.ComputeBytesHash(payload)
	if mediaType == "" {
		mediaType = spec.ExpectedOutput.MediaType
	}
	staged, err := c.cfg.Store.StagePayload(ctx, workflow.PayloadRecord{
		PayloadID:   "pay-" + uuid.NewString(),
		ProjectID:   run.Scope.ProjectID,
		RunID:       run.ID,
		TaskID:      spec.ID,
		AttemptID:   attempt.ID,
		MediaType:   mediaType,
		ContentHash: hash,
		ByteSize:    int64(len(payload)),
		Published:   false,
		CreatedAt:   c.cfg.Clock.Now(),
	}, payload)
	if err != nil {
		_, _ = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, workflow.CodeOf(err), err.Error(), c.cfg.Clock.Now())
		return false, nil
	}

	// 7. Transition to validating and run configured StageValidator (now that generation slot is released!).
	attempt, err = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusValidating, workflow.TaskStatusValidating, "", "", c.cfg.Clock.Now())
	if err != nil {
		return false, nil
	}
	valStatus := workflow.ValidationStatusPassed
	if c.cfg.Validator != nil && spec.Kind != workflow.TaskKindApproval {
		vres, verr := c.cfg.Validator.ValidateStage(ctx, auth, workflow.StageValidationRequest{
			Run:       run,
			Task:      spec,
			Attempt:   attempt,
			MediaType: mediaType,
			Payload:   payload,
			Receipts:  receipts,
		})
		if verr != nil || !vres.Accepted {
			code := workflow.ErrCodeValidationFailed
			msg := "stage validation failed"
			if verr != nil {
				code = workflow.CodeOf(verr)
				msg = verr.Error()
			} else if vres.ErrorMessage != "" {
				msg = vres.ErrorMessage
			}
			_, _ = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, code, msg, c.cfg.Clock.Now())
			return false, nil
		}
		valStatus = vres.Status
	}

	// 8. Recheck authorization right before commit.
	if c.cfg.PreCommitAuth != nil {
		if err := c.cfg.PreCommitAuth(ctx, auth, run.Scope, spec); err != nil {
			_, _ = c.cfg.Store.UpdateAttemptStatus(ctx, run.Scope.ProjectID, run.ID, attempt.ID, attempt.LeaseEpoch, workflow.AttemptStatusFailed, workflow.TaskStatusFailed, workflow.ErrCodeForbidden, err.Error(), c.cfg.Clock.Now())
			return false, nil
		}
	}

	// 9. Commit acceptance guarded by leaseEpoch fencing.
	now := c.cfg.Clock.Now()
	attempt.Status = workflow.AttemptStatusAccepted
	attempt.ValidationStatus = valStatus
	if attempt.SourceCoverage == "" {
		attempt.SourceCoverage = workflow.SourceCoverageUnknown
	}
	attempt.RouteAudit = audit
	attempt.Output = &workflow.OutputRef{
		Name:        spec.ExpectedOutput.OutputName,
		TaskID:      spec.ID,
		AttemptID:   attempt.ID,
		PayloadID:   staged.PayloadID,
		ContentHash: staged.ContentHash,
		MediaType:   staged.MediaType,
		ByteSize:    staged.ByteSize,
		Published:   true,
		CommittedAt: now,
	}
	attempt.CompletedAt = &now

	ev := &workflow.OutboxEvent{
		EventID:   "evt-" + uuid.NewString(),
		RunID:     run.ID,
		ProjectID: run.Scope.ProjectID,
		TaskID:    spec.ID,
		AttemptID: attempt.ID,
		Type:      "task.accepted",
		Status:    string(workflow.TaskStatusAccepted),
		CreatedAt: now,
	}
	if _, err := c.cfg.Store.CommitAttemptAcceptance(ctx, run.Scope.ProjectID, attempt, ev); err != nil {
		// Stale lease / fencing rejection: another worker took over; do not overwrite.
		c.emit(ScheduleEvent{Type: "task.commit_rejected", RunID: run.ID, TaskID: spec.ID, AttemptID: attempt.ID, WorkerID: c.cfg.WorkerID, LeaseEpoch: attempt.LeaseEpoch, ErrorCode: string(workflow.CodeOf(err)), Timestamp: now})
		return false, nil
	}

	c.emit(ScheduleEvent{
		Type:        "task.accepted",
		RunID:       run.ID,
		TaskID:      spec.ID,
		AttemptID:   attempt.ID,
		WorkerID:    c.cfg.WorkerID,
		LeaseEpoch:  attempt.LeaseEpoch,
		QueueWaitMS: queueWaitMS,
		ExecutionMS: execMS,
		Status:      string(workflow.TaskStatusAccepted),
		Timestamp:   now,
	})
	return false, nil
}

func (c *Coordinator) bindImmutableInputs(ctx context.Context, projectID string, spec workflow.TaskSpec, states map[string]workflow.TaskState) (map[string][]byte, error) {
	resolved := make(map[string][]byte, len(spec.Inputs))
	for _, in := range spec.Inputs {
		switch in.Kind {
		case workflow.InputRefLiteral:
			cp := make([]byte, len(in.Literal))
			copy(cp, in.Literal)
			resolved[in.Name] = cp
		case workflow.InputRefUpstreamOutput:
			ts, ok := states[in.TaskID]
			if !ok || ts.Status != workflow.TaskStatusAccepted || ts.AcceptedOutput == nil || !ts.AcceptedOutput.Published {
				return nil, workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("upstream task %q has no accepted published output", in.TaskID))
			}
			_, data, err := c.cfg.Store.ReadPayload(ctx, projectID, ts.AcceptedOutput.PayloadID, false)
			if err != nil {
				return nil, err
			}
			resolved[in.Name] = data
		}
	}
	return resolved, nil
}

func (c *Coordinator) finalizeRun(ctx context.Context, run workflow.Run, plan workflow.PlanRevision, unknownEffectSeen bool) (workflow.Run, error) {
	stateList, err := c.cfg.Store.ListTaskStates(ctx, run.Scope.ProjectID, run.ID)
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

	deliverableOutputs := make(map[string]workflow.OutputRef)
	missingRequired := false
	for _, d := range plan.Deliverables {
		ts, ok := states[d.SourceTaskID]
		if ok && ts.Status == workflow.TaskStatusAccepted && ts.AcceptedOutput != nil && ts.AcceptedOutput.Published {
			deliverableOutputs[d.Name] = *ts.AcceptedOutput
		} else if d.Required {
			missingRequired = true
		}
	}

	requiredFailed := false
	for _, t := range plan.Tasks {
		ts := states[t.ID]
		if !t.Optional && ts.Status != workflow.TaskStatusAccepted {
			requiredFailed = true
		}
	}

	next := run
	next.DeliverableOutputs = deliverableOutputs
	now := c.cfg.Clock.Now()
	next.CompletedAt = &now
	next.UpdatedAt = now
	if unknownEffectSeen {
		next.Status = workflow.RunStatusFailed
		next.ErrorCode = workflow.ErrCodeUnknownEffect
		next.ErrorMessage = "one or more tasks ended with unknown external effect"
	} else if missingRequired || requiredFailed {
		if len(deliverableOutputs) > 0 {
			next.Status = workflow.RunStatusPartial
		} else {
			next.Status = workflow.RunStatusFailed
		}
		next.ErrorCode = workflow.ErrCodeDeliverableMissing
	} else {
		next.Status = workflow.RunStatusCompleted
		next.ValidationStatus = workflow.ValidationStatusPassed
	}

	updated, err := c.cfg.Store.TransitionRun(ctx, run.Scope.ProjectID, run.ID, run.Version, next, &workflow.OutboxEvent{
		EventID:   "evt-" + uuid.NewString(),
		RunID:     run.ID,
		ProjectID: run.Scope.ProjectID,
		Type:      "run." + string(next.Status),
		Status:    string(next.Status),
		CreatedAt: now,
	})
	if err != nil {
		// Another pod may have already finalized the run.
		if latest, gerr := c.cfg.Store.GetRun(ctx, run.Scope.ProjectID, run.ID); gerr == nil {
			return latest, nil
		}
		return run, err
	}
	return updated, nil
}

func (c *Coordinator) tryTransitionRun(ctx context.Context, run workflow.Run, target workflow.RunStatus) (workflow.Run, error) {
	next := run
	next.Status = target
	next.UpdatedAt = c.cfg.Clock.Now()
	return c.cfg.Store.TransitionRun(ctx, run.Scope.ProjectID, run.ID, run.Version, next, nil)
}

func (c *Coordinator) failRun(ctx context.Context, run workflow.Run, code workflow.ErrorCode, msg string) workflow.Run {
	next := run
	next.Status = workflow.RunStatusFailed
	next.ErrorCode = code
	next.ErrorMessage = msg
	now := c.cfg.Clock.Now()
	next.CompletedAt = &now
	next.UpdatedAt = now
	if u, err := c.cfg.Store.TransitionRun(ctx, run.Scope.ProjectID, run.ID, run.Version, next, nil); err == nil {
		return u
	}
	return next
}

func (c *Coordinator) cancelRun(ctx context.Context, run workflow.Run, msg string) workflow.Run {
	next := run
	next.Status = workflow.RunStatusCanceled
	next.ErrorCode = workflow.ErrCodeCanceled
	next.ErrorMessage = msg
	now := c.cfg.Clock.Now()
	next.CompletedAt = &now
	next.UpdatedAt = now
	if u, err := c.cfg.Store.TransitionRun(ctx, run.Scope.ProjectID, run.ID, run.Version, next, nil); err == nil {
		return u
	}
	return next
}

func (c *Coordinator) emit(ev ScheduleEvent) {
	if c.cfg.Events != nil {
		c.cfg.Events(ev)
	}
}

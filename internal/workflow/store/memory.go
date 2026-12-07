package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

// WorkflowStoreSchemaVersion is the current durable schema version for hosted
// and local workflow stores, negotiated over tunnel.DataCapability.
const WorkflowStoreSchemaVersion = 1

type storedPayload struct {
	Record workflow.PayloadRecord `json:"record"`
	Data   []byte                 `json:"data"`
}

type taskRecord struct {
	State      workflow.TaskState `json:"state"`
	LeaseEpoch int64              `json:"lease_epoch"`
}

// MemoryStore is a concurrency-safe, transactional-semantics in-memory
// implementation of workflow.RunStore suitable for unit tests and local
// snapshots. It is instantiated per caller rather than as a global singleton.
type MemoryStore struct {
	mu           sync.RWMutex
	runs         map[string]workflow.Run                      // runID -> Run
	idempotency  map[string]string                            // "principal|project|key" -> runID
	plans        map[string]map[int]workflow.PlanRevision     // runID -> rev -> PlanRevision
	tasks        map[string]map[string]taskRecord             // runID -> taskID -> taskRecord
	attempts     map[string]map[string]workflow.TaskAttempt   // runID -> attemptID -> TaskAttempt
	payloads     map[string]storedPayload                     // payloadID -> storedPayload
	events       map[string][]workflow.OutboxEvent            // runID -> ordered events
	nextSequence int64
}

// NewMemoryStore creates an isolated in-memory workflow store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		runs:         make(map[string]workflow.Run),
		idempotency:  make(map[string]string),
		plans:        make(map[string]map[int]workflow.PlanRevision),
		tasks:        make(map[string]map[string]taskRecord),
		attempts:     make(map[string]map[string]workflow.TaskAttempt),
		payloads:     make(map[string]storedPayload),
		events:       make(map[string][]workflow.OutboxEvent),
		nextSequence: 1,
	}
}

func idemKey(principalID, projectID, key string) string {
	return principalID + "\x00" + projectID + "\x00" + key
}

func (m *MemoryStore) CreateRun(ctx context.Context, run workflow.Run, initialPlan *workflow.PlanRevision) (workflow.Run, bool, error) {
	if err := ctx.Err(); err != nil {
		return workflow.Run{}, false, err
	}
	if err := run.Validate(); err != nil {
		return workflow.Run{}, false, err
	}
	if initialPlan != nil {
		if initialPlan.RunID != run.ID {
			return workflow.Run{}, false, workflow.NewError(workflow.ErrCodeInvalidContract, "initial plan run_id mismatch")
		}
		if err := initialPlan.Validate(run.Scope.ProjectID); err != nil {
			return workflow.Run{}, false, err
		}
	}

	// Never retain runtime AuthContext inside durable storage.
	run.Auth = nil
	if run.Version <= 0 {
		run.Version = 1
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if run.IdempotencyKey != "" {
		k := idemKey(run.Scope.PrincipalID, run.Scope.ProjectID, run.IdempotencyKey)
		if existingID, ok := m.idempotency[k]; ok {
			existing := m.runs[existingID]
			if existing.SubmissionHash != run.SubmissionHash {
				return workflow.Run{}, false, workflow.NewError(workflow.ErrCodeIdempotencyMismatch, "idempotency key already used with a different submission payload")
			}
			return cloneRun(existing), false, nil
		}
	}
	if _, exists := m.runs[run.ID]; exists {
		return workflow.Run{}, false, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("run %q already exists", run.ID))
	}

	if initialPlan != nil {
		run.ActivePlanRevision = initialPlan.Revision
		m.plans[run.ID] = map[int]workflow.PlanRevision{initialPlan.Revision: clonePlan(*initialPlan)}
		m.tasks[run.ID] = make(map[string]taskRecord, len(initialPlan.Tasks))
		for _, t := range initialPlan.Tasks {
			m.tasks[run.ID][t.ID] = taskRecord{
				State: workflow.TaskState{
					TaskID:           t.ID,
					Status:           workflow.TaskStatusPending,
					ValidationStatus: workflow.ValidationStatusNotRun,
					UpdatedAt:        run.CreatedAt,
				},
			}
		}
	} else {
		m.plans[run.ID] = make(map[int]workflow.PlanRevision)
		m.tasks[run.ID] = make(map[string]taskRecord)
	}
	m.attempts[run.ID] = make(map[string]workflow.TaskAttempt)
	m.runs[run.ID] = cloneRun(run)
	if run.IdempotencyKey != "" {
		m.idempotency[idemKey(run.Scope.PrincipalID, run.Scope.ProjectID, run.IdempotencyKey)] = run.ID
	}
	m.appendEventLocked(workflow.OutboxEvent{
		EventID:   "evt-" + uuid.NewString(),
		RunID:     run.ID,
		ProjectID: run.Scope.ProjectID,
		Type:      "run.created",
		Status:    string(run.Status),
		CreatedAt: run.CreatedAt,
	})
	return cloneRun(run), true, nil
}

func (m *MemoryStore) GetRun(ctx context.Context, projectID, runID string) (workflow.Run, error) {
	if err := ctx.Err(); err != nil {
		return workflow.Run{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	run, ok := m.runs[runID]
	if !ok || run.Scope.ProjectID != projectID {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	return cloneRun(run), nil
}

func (m *MemoryStore) ListRuns(ctx context.Context, filter workflow.ListRunsFilter) ([]workflow.Run, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]workflow.Run, 0)
	for _, r := range m.runs {
		if r.Scope.ProjectID != filter.ProjectID {
			continue
		}
		if filter.Status != "" && r.Status != filter.Status {
			continue
		}
		out = append(out, cloneRun(r))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if filter.Offset > 0 {
		if filter.Offset >= len(out) {
			return []workflow.Run{}, nil
		}
		out = out[filter.Offset:]
	}
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (m *MemoryStore) TransitionRun(ctx context.Context, projectID, runID string, expectedVersion int64, next workflow.Run, event *workflow.OutboxEvent) (workflow.Run, error) {
	if err := ctx.Err(); err != nil {
		return workflow.Run{}, err
	}
	next.Auth = nil
	if err := next.Validate(); err != nil {
		return workflow.Run{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.runs[runID]
	if !ok || cur.Scope.ProjectID != projectID {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	if cur.Version != expectedVersion {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("run version conflict: expected %d, actual %d", expectedVersion, cur.Version))
	}
	if cur.Status != next.Status {
		if _, err := workflow.TransitionRun(cur.Status, next.Status); err != nil {
			return workflow.Run{}, err
		}
	}
	next.ID = cur.ID
	next.Scope = cur.Scope
	next.Version = cur.Version + 1
	m.runs[runID] = cloneRun(next)
	if event != nil {
		ev := *event
		ev.RunID = runID
		ev.ProjectID = projectID
		if ev.EventID == "" {
			ev.EventID = "evt-" + uuid.NewString()
		}
		m.appendEventLocked(ev)
	}
	return cloneRun(next), nil
}

func (m *MemoryStore) SavePlanRevision(ctx context.Context, projectID string, plan workflow.PlanRevision, expectedRunVersion int64) (workflow.Run, error) {
	if err := ctx.Err(); err != nil {
		return workflow.Run{}, err
	}
	if err := plan.Validate(projectID); err != nil {
		return workflow.Run{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.runs[plan.RunID]
	if !ok || run.Scope.ProjectID != projectID {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	if run.Version != expectedRunVersion {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeConflict, "run version conflict saving plan revision")
	}
	if m.plans[plan.RunID] == nil {
		m.plans[plan.RunID] = make(map[int]workflow.PlanRevision)
	}
	if _, exists := m.plans[plan.RunID][plan.Revision]; exists {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("plan revision %d already exists", plan.Revision))
	}
	m.plans[plan.RunID][plan.Revision] = clonePlan(plan)
	if m.tasks[plan.RunID] == nil {
		m.tasks[plan.RunID] = make(map[string]taskRecord)
	}
	for _, t := range plan.Tasks {
		if _, exists := m.tasks[plan.RunID][t.ID]; !exists {
			m.tasks[plan.RunID][t.ID] = taskRecord{
				State: workflow.TaskState{
					TaskID:           t.ID,
					Status:           workflow.TaskStatusPending,
					ValidationStatus: workflow.ValidationStatusNotRun,
					UpdatedAt:        plan.CreatedAt,
				},
			}
		}
	}
	run.ActivePlanRevision = plan.Revision
	run.Version++
	run.UpdatedAt = plan.CreatedAt
	m.runs[plan.RunID] = cloneRun(run)
	return cloneRun(run), nil
}

func (m *MemoryStore) GetPlanRevision(ctx context.Context, projectID, runID string, revision int) (workflow.PlanRevision, error) {
	if err := ctx.Err(); err != nil {
		return workflow.PlanRevision{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	run, ok := m.runs[runID]
	if !ok || run.Scope.ProjectID != projectID {
		return workflow.PlanRevision{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	plan, ok := m.plans[runID][revision]
	if !ok {
		return workflow.PlanRevision{}, workflow.NewError(workflow.ErrCodeNotFound, "plan revision not found")
	}
	return clonePlan(plan), nil
}

func (m *MemoryStore) ListTaskStates(ctx context.Context, projectID, runID string) ([]workflow.TaskState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	run, ok := m.runs[runID]
	if !ok || run.Scope.ProjectID != projectID {
		return nil, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	out := make([]workflow.TaskState, 0, len(m.tasks[runID]))
	for _, tr := range m.tasks[runID] {
		out = append(out, cloneTaskState(tr.State))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out, nil
}

func (m *MemoryStore) LeaseTaskAttempt(ctx context.Context, projectID, runID, taskID string, planRevision int, workerID string, attemptID string, now time.Time) (workflow.TaskAttempt, error) {
	if err := ctx.Err(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.runs[runID]
	if !ok || run.Scope.ProjectID != projectID {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	tr, ok := m.tasks[runID][taskID]
	if !ok {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("task %q not found", taskID))
	}
	if tr.State.Status != workflow.TaskStatusPending && tr.State.Status != workflow.TaskStatusReady {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("task %q cannot be leased from status %q", taskID, tr.State.Status))
	}

	tr.LeaseEpoch++
	tr.State.AttemptCount++
	tr.State.Status = workflow.TaskStatusLeased
	tr.State.LatestAttemptID = attemptID
	tr.State.UpdatedAt = now
	m.tasks[runID][taskID] = tr

	att := workflow.TaskAttempt{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               attemptID,
		RunID:            runID,
		TaskID:           taskID,
		PlanRevision:     planRevision,
		AttemptNumber:    tr.State.AttemptCount,
		LeaseEpoch:       tr.LeaseEpoch,
		WorkerID:         workerID,
		Status:           workflow.AttemptStatusLeased,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		StartedAt:        now,
		UpdatedAt:        now,
	}
	if m.attempts[runID] == nil {
		m.attempts[runID] = make(map[string]workflow.TaskAttempt)
	}
	m.attempts[runID][attemptID] = cloneAttempt(att)
	return cloneAttempt(att), nil
}

func (m *MemoryStore) UpdateAttemptStatus(ctx context.Context, projectID, runID, attemptID string, leaseEpoch int64, nextStatus workflow.AttemptStatus, taskStatus workflow.TaskStatus, errCode workflow.ErrorCode, errMsg string, now time.Time) (workflow.TaskAttempt, error) {
	if err := ctx.Err(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.runs[runID]
	if !ok || run.Scope.ProjectID != projectID {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	att, ok := m.attempts[runID][attemptID]
	if !ok {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "task attempt not found")
	}
	tr, ok := m.tasks[runID][att.TaskID]
	if !ok {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "task not found")
	}
	if tr.LeaseEpoch != leaseEpoch || att.LeaseEpoch != leaseEpoch {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeStaleLease, fmt.Sprintf("stale lease epoch %d (current %d)", leaseEpoch, tr.LeaseEpoch))
	}
	if att.Status != nextStatus {
		if _, err := workflow.TransitionAttempt(att.Status, nextStatus); err != nil {
			return workflow.TaskAttempt{}, err
		}
	}
	if tr.State.Status != taskStatus {
		if _, err := workflow.TransitionTask(tr.State.Status, taskStatus); err != nil {
			return workflow.TaskAttempt{}, err
		}
	}
	att.Status = nextStatus
	att.ErrorCode = errCode
	att.ErrorMessage = errMsg
	att.UpdatedAt = now
	if nextStatus.IsTerminal() {
		t := now
		att.CompletedAt = &t
	}
	m.attempts[runID][attemptID] = cloneAttempt(att)

	tr.State.Status = taskStatus
	tr.State.ErrorCode = errCode
	tr.State.ErrorMessage = errMsg
	tr.State.UpdatedAt = now
	m.tasks[runID][att.TaskID] = tr
	return cloneAttempt(att), nil
}

func (m *MemoryStore) StagePayload(ctx context.Context, rec workflow.PayloadRecord, data []byte) (workflow.PayloadRecord, error) {
	if err := ctx.Err(); err != nil {
		return workflow.PayloadRecord{}, err
	}
	if rec.PayloadID == "" || rec.RunID == "" || rec.ProjectID == "" {
		return workflow.PayloadRecord{}, workflow.NewError(workflow.ErrCodeInvalidContract, "payload_id, run_id, and project_id are required")
	}
	if int64(len(data)) > workflow.DefaultMaxPayloadBytes {
		return workflow.PayloadRecord{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, "staged payload exceeds maximum size")
	}
	hash := workflow.ComputeBytesHash(data)
	if rec.ContentHash != "" && rec.ContentHash != hash {
		return workflow.PayloadRecord{}, workflow.NewError(workflow.ErrCodeInvalidContract, "staged payload content_hash mismatch")
	}
	rec.ContentHash = hash
	rec.ByteSize = int64(len(data))
	rec.Published = false // staged payloads are ALWAYS private until atomic commit
	rec.CommittedAt = nil

	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.runs[rec.RunID]
	if !ok || run.Scope.ProjectID != rec.ProjectID {
		return workflow.PayloadRecord{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	if existing, exists := m.payloads[rec.PayloadID]; exists {
		if existing.Record.ContentHash != rec.ContentHash || existing.Record.ProjectID != rec.ProjectID {
			return workflow.PayloadRecord{}, workflow.NewError(workflow.ErrCodeConflict, "payload_id already exists with different content")
		}
		return existing.Record, nil
	}
	m.payloads[rec.PayloadID] = storedPayload{
		Record: rec,
		Data:   append([]byte(nil), data...),
	}
	return rec, nil
}

func (m *MemoryStore) ReadPayload(ctx context.Context, projectID, payloadID string, allowStaged bool) (workflow.PayloadRecord, []byte, error) {
	if err := ctx.Err(); err != nil {
		return workflow.PayloadRecord{}, nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	sp, ok := m.payloads[payloadID]
	if !ok || sp.Record.ProjectID != projectID {
		return workflow.PayloadRecord{}, nil, workflow.NewError(workflow.ErrCodeNotFound, "payload not found")
	}
	if !sp.Record.Published && !allowStaged {
		return workflow.PayloadRecord{}, nil, workflow.NewError(workflow.ErrCodeForbidden, "unpublished staged payload is not publicly readable")
	}
	return sp.Record, append([]byte(nil), sp.Data...), nil
}

func (m *MemoryStore) CommitAttemptAcceptance(ctx context.Context, projectID string, attempt workflow.TaskAttempt, event *workflow.OutboxEvent) (workflow.TaskAttempt, error) {
	if err := ctx.Err(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if err := attempt.Validate(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	if err := workflow.ValidateTaskAcceptance(attempt); err != nil {
		return workflow.TaskAttempt{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.runs[attempt.RunID]
	if !ok || run.Scope.ProjectID != projectID {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	curAtt, ok := m.attempts[attempt.RunID][attempt.ID]
	if !ok {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "task attempt not found")
	}
	tr, ok := m.tasks[attempt.RunID][attempt.TaskID]
	if !ok {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "task not found")
	}
	if tr.LeaseEpoch != attempt.LeaseEpoch || curAtt.LeaseEpoch != attempt.LeaseEpoch {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeStaleLease, fmt.Sprintf("stale lease epoch %d (current %d)", attempt.LeaseEpoch, tr.LeaseEpoch))
	}
	if curAtt.Status != workflow.AttemptStatusValidating {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("attempt must be validating before acceptance, got %q", curAtt.Status))
	}
	sp, ok := m.payloads[attempt.Output.PayloadID]
	if !ok || sp.Record.ProjectID != projectID || sp.Record.RunID != attempt.RunID {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeNotFound, "staged payload not found for attempt")
	}
	if sp.Record.ContentHash != attempt.Output.ContentHash {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeValidationFailed, "staged payload hash does not match attempt output reference")
	}

	now := attempt.UpdatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	sp.Record.Published = true
	sp.Record.CommittedAt = &now
	m.payloads[attempt.Output.PayloadID] = sp

	attempt.Output.Published = true
	attempt.Output.CommittedAt = now
	attempt.CompletedAt = &now
	m.attempts[attempt.RunID][attempt.ID] = cloneAttempt(attempt)

	outCopy := *attempt.Output
	tr.State.Status = workflow.TaskStatusAccepted
	tr.State.AcceptedAttemptID = attempt.ID
	tr.State.AcceptedOutput = &outCopy
	tr.State.ValidationStatus = attempt.ValidationStatus
	tr.State.UpdatedAt = now
	m.tasks[attempt.RunID][attempt.TaskID] = tr

	if event != nil {
		ev := *event
		ev.RunID = attempt.RunID
		ev.ProjectID = projectID
		ev.TaskID = attempt.TaskID
		ev.AttemptID = attempt.ID
		if ev.EventID == "" {
			ev.EventID = "evt-" + uuid.NewString()
		}
		m.appendEventLocked(ev)
	}
	return cloneAttempt(attempt), nil
}

func (m *MemoryStore) SkipTask(ctx context.Context, projectID, runID, taskID string, reason string, now time.Time) (workflow.TaskState, error) {
	if err := ctx.Err(); err != nil {
		return workflow.TaskState{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.runs[runID]
	if !ok || run.Scope.ProjectID != projectID {
		return workflow.TaskState{}, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	tr, ok := m.tasks[runID][taskID]
	if !ok {
		return workflow.TaskState{}, workflow.NewError(workflow.ErrCodeNotFound, "task not found")
	}
	if _, err := workflow.TransitionTask(tr.State.Status, workflow.TaskStatusSkipped); err != nil {
		return workflow.TaskState{}, err
	}
	tr.State.Status = workflow.TaskStatusSkipped
	tr.State.ErrorMessage = reason
	tr.State.UpdatedAt = now
	m.tasks[runID][taskID] = tr
	m.appendEventLocked(workflow.OutboxEvent{
		EventID:   "evt-" + uuid.NewString(),
		RunID:     runID,
		ProjectID: projectID,
		TaskID:    taskID,
		Type:      "task.skipped",
		Status:    string(workflow.TaskStatusSkipped),
		CreatedAt: now,
	})
	return cloneTaskState(tr.State), nil
}

func (m *MemoryStore) ListAttempts(ctx context.Context, projectID, runID, taskID string) ([]workflow.TaskAttempt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	run, ok := m.runs[runID]
	if !ok || run.Scope.ProjectID != projectID {
		return nil, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	out := make([]workflow.TaskAttempt, 0)
	for _, a := range m.attempts[runID] {
		if taskID != "" && a.TaskID != taskID {
			continue
		}
		out = append(out, cloneAttempt(a))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TaskID != out[j].TaskID {
			return out[i].TaskID < out[j].TaskID
		}
		return out[i].AttemptNumber < out[j].AttemptNumber
	})
	return out, nil
}

func (m *MemoryStore) ListEvents(ctx context.Context, projectID, runID string, afterSequence int64, limit int) ([]workflow.OutboxEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	run, ok := m.runs[runID]
	if !ok || run.Scope.ProjectID != projectID {
		return nil, workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	evs := m.events[runID]
	out := make([]workflow.OutboxEvent, 0, len(evs))
	for _, e := range evs {
		if e.Sequence <= afterSequence {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *MemoryStore) DeleteRun(ctx context.Context, projectID, runID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.runs[runID]
	if !ok || run.Scope.ProjectID != projectID {
		return workflow.NewError(workflow.ErrCodeNotFound, "workflow run not found")
	}
	if run.IdempotencyKey != "" {
		delete(m.idempotency, idemKey(run.Scope.PrincipalID, run.Scope.ProjectID, run.IdempotencyKey))
	}
	delete(m.runs, runID)
	delete(m.plans, runID)
	delete(m.tasks, runID)
	delete(m.attempts, runID)
	delete(m.events, runID)
	for pid, sp := range m.payloads {
		if sp.Record.RunID == runID && sp.Record.ProjectID == projectID {
			delete(m.payloads, pid)
		}
	}
	return nil
}

func (m *MemoryStore) CleanupStagedOrphans(ctx context.Context, projectID string, olderThan time.Time) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := 0
	for pid, sp := range m.payloads {
		if sp.Record.ProjectID != projectID || sp.Record.Published {
			continue
		}
		if sp.Record.CreatedAt.Before(olderThan) {
			delete(m.payloads, pid)
			removed++
		}
	}
	return removed, nil
}

func (m *MemoryStore) appendEventLocked(ev workflow.OutboxEvent) {
	ev.Sequence = m.nextSequence
	m.nextSequence++
	m.events[ev.RunID] = append(m.events[ev.RunID], ev)
}

func cloneRun(r workflow.Run) workflow.Run {
	b, _ := json.Marshal(r)
	var out workflow.Run
	_ = json.Unmarshal(b, &out)
	return out
}

func clonePlan(p workflow.PlanRevision) workflow.PlanRevision {
	b, _ := json.Marshal(p)
	var out workflow.PlanRevision
	_ = json.Unmarshal(b, &out)
	return out
}

func cloneAttempt(a workflow.TaskAttempt) workflow.TaskAttempt {
	b, _ := json.Marshal(a)
	var out workflow.TaskAttempt
	_ = json.Unmarshal(b, &out)
	return out
}

func cloneTaskState(s workflow.TaskState) workflow.TaskState {
	b, _ := json.Marshal(s)
	var out workflow.TaskState
	_ = json.Unmarshal(b, &out)
	return out
}

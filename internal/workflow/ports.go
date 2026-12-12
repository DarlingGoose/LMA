package workflow

import (
	"context"
	"encoding/json"
	"time"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/reliability"
)

// Clock provides testable UTC timestamps.
type Clock interface {
	Now() time.Time
}

// RealClock uses the system UTC clock.
type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now().UTC() }

// IDGenerator produces opaque server-issued identifiers.
type IDGenerator interface {
	NewID(prefix string) string
}

// CapabilitySummary is the minimal descriptor view needed by core planning and
// DAG validation without importing capability adapter implementations.
type CapabilitySummary struct {
	ID           string          `json:"id"`
	Version      string          `json:"version"`
	EffectClass  EffectClass     `json:"effect_class"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
}

// CapabilityCatalog resolves authorized capabilities for a scope.
type CapabilityCatalog interface {
	Resolve(ctx context.Context, auth reliability.AuthContext, scope Scope, capabilityID string) (CapabilitySummary, bool, error)
}

// ReceiptStatus captures the actual execution outcome of a capability call.
// A successful receipt proves execution occurred, not factual truth.
type ReceiptStatus string

const (
	ReceiptSucceeded     ReceiptStatus = "succeeded"
	ReceiptFailed        ReceiptStatus = "failed"
	ReceiptDenied        ReceiptStatus = "denied"
	ReceiptTimeout       ReceiptStatus = "timeout"
	ReceiptUnknownEffect ReceiptStatus = "unknown_effect"
)

// ExecutionReceipt is an immutable record of an actual capability invocation.
type ExecutionReceipt struct {
	CallID            string        `json:"call_id"`
	CapabilityID      string        `json:"capability_id"`
	CapabilityVersion string        `json:"capability_version"`
	EffectClass       EffectClass   `json:"effect_class"`
	ConnectorID       string        `json:"connector_id,omitempty"`
	ServerID          string        `json:"server_id,omitempty"`
	ToolName          string        `json:"tool_name,omitempty"`
	Status            ReceiptStatus `json:"status"`
	DurationMS        int64         `json:"duration_ms"`
	OutputHash        string        `json:"output_hash,omitempty"`
	OutputBytes       int64         `json:"output_bytes,omitempty"`
	Truncated         bool          `json:"truncated,omitempty"`
	ErrorCode         ErrorCode     `json:"error_code,omitempty"`
	ErrorMessage      string        `json:"error_message,omitempty"`
	ExecutedAt        time.Time     `json:"executed_at"`
}

// CapabilityCallRequest invokes a registered capability with normalized arguments
// and resolved immutable inputs.
type CapabilityCallRequest struct {
	RunID        string            `json:"run_id"`
	TaskID       string            `json:"task_id"`
	AttemptID    string            `json:"attempt_id"`
	Scope        Scope             `json:"scope"`
	CapabilityID string            `json:"capability_id"`
	Version      string            `json:"version,omitempty"`
	ApprovalID   string            `json:"-"`
	PlanRevision int               `json:"-"`
	Arguments    json.RawMessage   `json:"arguments,omitempty"`
	Inputs       map[string][]byte `json:"-"`
	Timeout      time.Duration     `json:"-"`
}

// CapabilityCallResult returns bounded output bytes and the execution receipt.
type CapabilityCallResult struct {
	MediaType string           `json:"media_type"`
	Payload   []byte           `json:"-"`
	Receipt   ExecutionReceipt `json:"receipt"`
}

// CapabilityExecutor executes an authorized capability call.
type CapabilityExecutor interface {
	Execute(ctx context.Context, auth reliability.AuthContext, req CapabilityCallRequest) (CapabilityCallResult, error)
}

// ModelCallRequest invokes a model-backed workflow task through existing routing.
type ModelCallRequest struct {
	RunID            string             `json:"run_id"`
	TaskID           string             `json:"task_id"`
	AttemptID        string             `json:"attempt_id"`
	Scope            Scope              `json:"scope"`
	Task             TaskSpec           `json:"task"`
	Objective        string             `json:"objective"`
	Constraints      []string           `json:"constraints,omitempty"`
	ResolvedInputs   map[string][]byte  `json:"-"`
	CompactionPolicy *compaction.Policy `json:"-"` // per-task or per-workflow override
	ContextMode      string             `json:"-"` // run-level Ollama allocation mode
	ContextMaxTokens int                `json:"-"` // run-level size or automatic cap
}

// ModelCallResult returns bounded model output and observed route/usage audit data.
type ModelCallResult struct {
	MediaType string     `json:"media_type"`
	Payload   []byte     `json:"-"`
	Audit     RouteAudit `json:"audit"`
}

// ModelRunner executes model-backed tasks (reason/generate/validate/decision).
type ModelRunner interface {
	RunModel(ctx context.Context, auth reliability.AuthContext, req ModelCallRequest) (ModelCallResult, error)
}

// StageValidationRequest supplies a staged candidate output and context to a
// stage validator (e.g. AGT-10 reliability adapter).
type StageValidationRequest struct {
	Run       Run
	Task      TaskSpec
	Attempt   TaskAttempt
	MediaType string
	Payload   []byte
	Receipts  []ExecutionReceipt
}

// StageValidationResult reports configured validation status, optional
// reliability.Report, warnings, and whether the candidate may be accepted.
type StageValidationResult struct {
	Status         ValidationStatus
	SourceCoverage SourceCoverageStatus
	Accepted       bool
	Report         *reliability.Report
	Warnings       []string
	ErrorCode      ErrorCode
	ErrorMessage   string
}

// StageValidator evaluates a staged task output before atomic acceptance.
type StageValidator interface {
	ValidateStage(ctx context.Context, auth reliability.AuthContext, req StageValidationRequest) (StageValidationResult, error)
}

// ResourceAdmission represents a bounded resource lease acquired before task dispatch.
type ResourceAdmission interface {
	Release()
}

// ResourceAdmitter enforces concurrency and capacity limits before dispatch.
type ResourceAdmitter interface {
	Acquire(ctx context.Context, auth reliability.AuthContext, scope Scope, task TaskSpec) (ResourceAdmission, error)
}

// PlannerRequest asks a planner to produce an initial or revised PlanRevision.
type PlannerRequest struct {
	Run                 Run
	AllowedCapabilities []CapabilitySummary
	BaseRevision        *PlanRevision
	Reason              string
}

// PlannerResult returns a proposed plan and optional route audit metadata.
type PlannerResult struct {
	Plan  PlanRevision
	Audit *RouteAudit
}

// Planner generates bounded, executable plans from objectives and capabilities.
type Planner interface {
	Plan(ctx context.Context, auth reliability.AuthContext, req PlannerRequest) (PlannerResult, error)
}

// ListRunsFilter specifies pagination and filtering for RunStore.ListRuns.
type ListRunsFilter struct {
	ProjectID string
	Status    RunStatus
	Limit     int
	Offset    int
}

// RunStore is the durable persistence port implemented by hosted and local stores (AGT-03).
type RunStore interface {
	// CreateRun persists a new run atomically. If IdempotencyKey is set and a run
	// exists for the same (PrincipalID, ProjectID, IdempotencyKey), it returns
	// the existing run when SubmissionHash matches or ErrCodeIdempotencyMismatch otherwise.
	CreateRun(ctx context.Context, run Run, initialPlan *PlanRevision) (Run, bool, error)

	// GetRun retrieves a run strictly scoped to projectID.
	GetRun(ctx context.Context, projectID, runID string) (Run, error)

	// ListRuns returns paginated runs scoped to filter.ProjectID.
	ListRuns(ctx context.Context, filter ListRunsFilter) ([]Run, error)

	// TransitionRun atomically updates a run's status and metadata using optimistic CAS on expectedVersion.
	TransitionRun(ctx context.Context, projectID, runID string, expectedVersion int64, next Run, event *OutboxEvent) (Run, error)

	// SavePlanRevision persists an immutable plan revision and updates ActivePlanRevision via CAS.
	SavePlanRevision(ctx context.Context, projectID string, plan PlanRevision, expectedRunVersion int64) (Run, error)

	// GetPlanRevision loads a specific plan revision for a run.
	GetPlanRevision(ctx context.Context, projectID, runID string, revision int) (PlanRevision, error)

	// ListTaskStates returns the durable state of all tasks in a run.
	ListTaskStates(ctx context.Context, projectID, runID string) ([]TaskState, error)

	// LeaseTaskAttempt atomically transitions a ready task to leased, increments its
	// lease epoch, and creates a new TaskAttempt record.
	LeaseTaskAttempt(ctx context.Context, projectID, runID, taskID string, planRevision int, workerID string, attemptID string, now time.Time) (TaskAttempt, error)

	// UpdateAttemptStatus updates an active attempt's status guarded by leaseEpoch fencing.
	UpdateAttemptStatus(ctx context.Context, projectID, runID, attemptID string, leaseEpoch int64, nextStatus AttemptStatus, taskStatus TaskStatus, errCode ErrorCode, errMsg string, now time.Time) (TaskAttempt, error)

	// StagePayload writes immutable payload bytes outside public visibility.
	StagePayload(ctx context.Context, rec PayloadRecord, data []byte) (PayloadRecord, error)

	// ReadPayload reads payload bytes. Unpublished payloads are only returned when allowStaged is true.
	ReadPayload(ctx context.Context, projectID, payloadID string, allowStaged bool) (PayloadRecord, []byte, error)

	// CommitAttemptAcceptance atomically marks a staged payload published, transitions
	// the attempt and task to accepted, and appends an outbox event, guarded by leaseEpoch fencing.
	CommitAttemptAcceptance(ctx context.Context, projectID string, attempt TaskAttempt, event *OutboxEvent) (TaskAttempt, error)

	// SkipTask transitions a pending/ready/waiting optional task to skipped.
	SkipTask(ctx context.Context, projectID, runID, taskID string, reason string, now time.Time) (TaskState, error)

	// ListAttempts returns attempts for a run (optionally filtered by taskID).
	ListAttempts(ctx context.Context, projectID, runID, taskID string) ([]TaskAttempt, error)

	// ListEvents returns ordered outbox events after afterSequence.
	ListEvents(ctx context.Context, projectID, runID string, afterSequence int64, limit int) ([]OutboxEvent, error)

	// DeleteRun deletes a run and all its scoped plans, attempts, payloads, and events.
	DeleteRun(ctx context.Context, projectID, runID string) error

	// CleanupStagedOrphans removes unpublished staged payloads older than olderThan.
	CleanupStagedOrphans(ctx context.Context, projectID string, olderThan time.Time) (int, error)
}

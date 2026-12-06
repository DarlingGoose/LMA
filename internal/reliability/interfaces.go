package reliability

import (
	"context"
	"encoding/json"
	"time"
)

// AuthContext carries opaque actor and scope authorization metadata into
// reliability execution without coupling internal/reliability to authz, HTTP,
// chat, datastore, or connector packages.
//
// Implementations wrap verified server-side actor/workspace/project/grant state.
// Callers must never construct an AuthContext that treats untrusted caller
// connector IDs as authorization grants.
type AuthContext interface {
	// ActorID returns the authenticated principal identifier (user or app).
	ActorID() string
	// ScopeID returns the authorized workspace/project scope identifier.
	ScopeID() string
	// AllowCrossDevice reports whether policy and grants permit sending turn
	// context to a different connector/device than the originating generator.
	AllowCrossDevice() bool
	// Opaque returns the adapter-specific verified authorization payload.
	Opaque() any
}

// ModelRequest describes a bounded model invocation requested by a validator
// or reliability workflow. Tools are disabled by default (AllowTools == false).
type ModelRequest struct {
	Role               WorkloadRole    `json:"role"`
	Target             ModelRef        `json:"target"`
	SystemPrompt       string          `json:"system_prompt,omitempty"`
	Prompt             string          `json:"prompt"`
	MaxTokens          int             `json:"max_tokens,omitempty"`
	Temperature        *float64        `json:"temperature,omitempty"`
	JSONSchema         json.RawMessage `json:"json_schema,omitempty"`
	AllowTools         bool            `json:"allow_tools,omitempty"`
	RequireIndependent bool            `json:"require_independent,omitempty"`
	Grant              any             `json:"-"`
}

// ModelResponse captures the result and resource usage of a ModelExecutor call.
type ModelResponse struct {
	Content      string        `json:"content"`
	Model        ModelRef      `json:"model"`
	Independent  bool          `json:"independent,omitempty"`
	InputTokens  int           `json:"input_tokens,omitempty"`
	OutputTokens int           `json:"output_tokens,omitempty"`
	Duration     time.Duration `json:"duration,omitempty"`
}

// TotalTokens returns InputTokens + OutputTokens.
func (r ModelResponse) TotalTokens() int {
	return r.InputTokens + r.OutputTokens
}

// ModelExecutor runs an authorized model call through the host's existing
// routing, connector grant, and capacity admission pipeline.
type ModelExecutor interface {
	Execute(ctx context.Context, auth AuthContext, req ModelRequest) (ModelResponse, error)
}

// ModelResolveRequest asks the host's router for an authorized model target
// for a specific reliability workload role.
type ModelResolveRequest struct {
	Role                   WorkloadRole `json:"role"`
	Preferred              *ModelRef    `json:"preferred,omitempty"`
	AvoidModel             *ModelRef    `json:"avoid_model,omitempty"`
	RequireIndependent     bool         `json:"require_independent,omitempty"`
	AllowCrossDevice       bool         `json:"allow_cross_device,omitempty"`
	AllowSameModelFallback bool         `json:"allow_same_model_fallback,omitempty"`
}

// ResolvedModel is an authorized model route selected by a ModelResolver.
type ResolvedModel struct {
	Model       ModelRef `json:"model"`
	Independent bool     `json:"independent"`
	CrossDevice bool     `json:"cross_device"`
	Grant       any      `json:"-"`
}

// ModelResolver selects an authorized model/connector using the host's
// existing inventory, grants, and privacy rules.
type ModelResolver interface {
	Resolve(ctx context.Context, auth AuthContext, req ModelResolveRequest) (ResolvedModel, error)
}

// EventMeta contains non-sensitive operational metadata for Observer callbacks.
// Private user prompts, model outputs, and evidence text must never be placed here.
type EventMeta struct {
	TurnID        string
	PolicyVersion string
	Mode          Mode
	Profile       Profile
}

// CheckSummary contains privacy-safe operational metrics for a single validator run.
type CheckSummary struct {
	Validator  string
	Required   bool
	Status     CheckStatus
	IssueCount int
	DurationMS int64
	ErrorCode  ErrorCode
	Usage      Usage
}

// ReportSummary contains privacy-safe operational metrics for a completed evaluation.
type ReportSummary struct {
	Outcome        Outcome
	FailureAction  FailureAction
	CheckCount     int
	IssueCount     int
	DurationMS     int64
	BudgetExceeded bool
	ErrorCode      ErrorCode
	Usage          Usage
}

// Observer receives privacy-safe operational lifecycle hooks for telemetry and tracing.
type Observer interface {
	OnEvaluationStart(ctx context.Context, meta EventMeta)
	OnCheckComplete(ctx context.Context, meta EventMeta, summary CheckSummary)
	OnEvaluationComplete(ctx context.Context, meta EventMeta, summary ReportSummary)
}

// NopObserver is an Observer that performs no work.
type NopObserver struct{}

func (NopObserver) OnEvaluationStart(context.Context, EventMeta)                       {}
func (NopObserver) OnCheckComplete(context.Context, EventMeta, CheckSummary)           {}
func (NopObserver) OnEvaluationComplete(context.Context, EventMeta, ReportSummary)     {}

// ValidatorContext supplies read-only policy and injected dependencies to a Validator.
type ValidatorContext struct {
	Policy   Policy
	Budget   *BudgetTracker
	Executor ModelExecutor
	Resolver ModelResolver
	Auth     AuthContext
}

// Validator evaluates an Input and produces a CheckResult.
type Validator interface {
	// Name returns the unique, stable identifier for this validator.
	Name() string
	// Deterministic reports whether this validator runs with zero LLM calls.
	Deterministic() bool
	// Validate inspects in within the provided ValidatorContext and budget.
	Validate(ctx context.Context, vctx ValidatorContext, in Input) (CheckResult, error)
}

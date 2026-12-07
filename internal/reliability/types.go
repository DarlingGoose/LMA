package reliability

import (
	"encoding/json"
	"time"
)

// RetrievalPolicy controls verifier-driven read-only active evidence acquisition.
type RetrievalPolicy string

const (
	RetrievalDisabled  RetrievalPolicy = "disabled"
	RetrievalSelective RetrievalPolicy = "selective"
	RetrievalRequired  RetrievalPolicy = "required"
)

// Valid reports whether r is a recognized RetrievalPolicy.
func (r RetrievalPolicy) Valid() bool {
	switch r {
	case RetrievalDisabled, RetrievalSelective, RetrievalRequired:
		return true
	default:
		return false
	}
}

func retrievalPolicyRank(r RetrievalPolicy) int {
	switch r {
	case "", RetrievalDisabled:
		return 0
	case RetrievalSelective:
		return 1
	case RetrievalRequired:
		return 2
	default:
		return -1
	}
}

// ToolAvailabilitySummary is a privacy-safe diagnostic summary of effective
// tool availability for a turn.
type ToolAvailabilitySummary struct {
	Reason             string   `json:"reason"`
	Detail             string   `json:"detail,omitempty"`
	ModelRoute         string   `json:"model_route,omitempty"`
	ModelSupportsTools *bool    `json:"model_supports_tools,omitempty"`
	RequestedCount     int      `json:"requested_count"`
	AuthorizedCount    int      `json:"authorized_count"`
	ExposedCount       int      `json:"exposed_count"`
	InvokedCount       int      `json:"invoked_count"`
	SucceededCount     int      `json:"succeeded_count"`
	FailedCount        int      `json:"failed_count"`
	ExposedTools       []string `json:"exposed_tools,omitempty"`
}

// RetrievalSummary is a privacy-safe telemetry summary of verifier-driven
// active evidence acquisition, kept distinct from normal generator tool calls.
type RetrievalSummary struct {
	Policy        RetrievalPolicy `json:"policy"`
	Eligible      bool            `json:"eligible"`
	Reason        string          `json:"reason,omitempty"`
	Rounds        int             `json:"rounds"`
	Attempts      int             `json:"attempts"`
	ToolCalls     int             `json:"tool_calls"`
	Results       int             `json:"results"`
	Failures      int             `json:"failures"`
	BytesAcquired int             `json:"bytes_acquired"`
	EvidenceIDs   []string        `json:"evidence_ids,omitempty"`
}

// Mode controls the level of reliability checking applied to a turn.
// ModeOff disables extra reliability inference without disabling existing
// security, authorization, or tool-approval checks.
type Mode string

const (
	ModeOff      Mode = "off"
	ModeFast     Mode = "fast"
	ModeBalanced Mode = "balanced"
	ModeStrict   Mode = "strict"
)

// Valid reports whether m is a recognized Mode.
func (m Mode) Valid() bool {
	switch m {
	case ModeOff, ModeFast, ModeBalanced, ModeStrict:
		return true
	default:
		return false
	}
}

func modeRank(m Mode) int {
	switch m {
	case ModeOff:
		return 0
	case ModeFast:
		return 1
	case ModeBalanced:
		return 2
	case ModeStrict:
		return 3
	default:
		return -1
	}
}

// Profile describes the task profile used to tailor verification rules.
type Profile string

const (
	ProfileGeneral     Profile = "general"
	ProfileFactual     Profile = "factual"
	ProfileSummary     Profile = "summary"
	ProfileExtraction  Profile = "extraction"
	ProfileTranslation Profile = "translation"
	ProfileCreative    Profile = "creative"
	ProfileCode        Profile = "code"
	ProfileStructured  Profile = "structured"
)

// Valid reports whether p is a recognized Profile.
func (p Profile) Valid() bool {
	switch p {
	case ProfileGeneral,
		ProfileFactual,
		ProfileSummary,
		ProfileExtraction,
		ProfileTranslation,
		ProfileCreative,
		ProfileCode,
		ProfileStructured:
		return true
	default:
		return false
	}
}

// Delivery controls how candidate output is delivered relative to verification.
type Delivery string

const (
	DeliveryStream           Delivery = "stream"
	DeliveryBuffered         Delivery = "buffered"
	DeliveryStreamThenVerify Delivery = "stream_then_verify"
)

// Valid reports whether d is a recognized Delivery mode.
func (d Delivery) Valid() bool {
	switch d {
	case DeliveryStream, DeliveryBuffered, DeliveryStreamThenVerify:
		return true
	default:
		return false
	}
}

// FailureAction defines the policy decision when a required check fails or is unverifiable.
type FailureAction string

const (
	FailureActionAccept  FailureAction = "accept"
	FailureActionWarn    FailureAction = "warn"
	FailureActionRepair  FailureAction = "repair"
	FailureActionAbstain FailureAction = "abstain"
	FailureActionReject  FailureAction = "reject"
)

// Valid reports whether a is a recognized FailureAction.
func (a FailureAction) Valid() bool {
	switch a {
	case FailureActionAccept,
		FailureActionWarn,
		FailureActionRepair,
		FailureActionAbstain,
		FailureActionReject:
		return true
	default:
		return false
	}
}

// WorkloadRole identifies the purpose of a model execution or routing request.
type WorkloadRole string

const (
	RoleGeneration      WorkloadRole = "generation"
	RoleVerification    WorkloadRole = "verification"
	RoleClaimExtraction WorkloadRole = "claim_extraction"
	RoleRepair          WorkloadRole = "repair"
	RoleClassification  WorkloadRole = "classification"
)

// Valid reports whether r is a recognized WorkloadRole.
func (r WorkloadRole) Valid() bool {
	switch r {
	case RoleGeneration,
		RoleVerification,
		RoleClaimExtraction,
		RoleRepair,
		RoleClassification:
		return true
	default:
		return false
	}
}

// CheckStatus represents the result status of a single validator execution.
// Execution errors (StatusError) are distinct from content findings
// (StatusFailed, StatusUnverifiable) and skipped checks (StatusSkipped).
type CheckStatus string

const (
	StatusPassed       CheckStatus = "passed"
	StatusFailed       CheckStatus = "failed"
	StatusUnverifiable CheckStatus = "unverifiable"
	StatusSkipped      CheckStatus = "skipped"
	StatusError        CheckStatus = "error"
)

// Valid reports whether s is a recognized CheckStatus.
func (s CheckStatus) Valid() bool {
	switch s {
	case StatusPassed, StatusFailed, StatusUnverifiable, StatusSkipped, StatusError:
		return true
	default:
		return false
	}
}

// IssueSeverity classifies the severity of an individual validation finding.
type IssueSeverity string

const (
	SeverityInfo     IssueSeverity = "info"
	SeverityWarning  IssueSeverity = "warning"
	SeverityError    IssueSeverity = "error"
	SeverityCritical IssueSeverity = "critical"
)

// Outcome represents the overall policy decision for an evaluated turn.
// It is distinct from individual check statuses and execution errors.
type Outcome string

const (
	OutcomeBypassed             Outcome = "bypassed"
	OutcomeAccepted             Outcome = "accepted"
	OutcomeAcceptedWithWarnings Outcome = "accepted_with_warnings"
	OutcomeNeedsRepair          Outcome = "needs_repair"
	OutcomeAbstained            Outcome = "abstained"
	OutcomeRejected             Outcome = "rejected"
	OutcomeError                Outcome = "error"
)

// ModelRef identifies a model and optional observed connector metadata.
// ConnectorID is informational or a hint only and MUST NOT be treated as an
// authorization grant; all routing and execution must go through an authorized
// ModelResolver/ModelExecutor using AuthContext.
type ModelRef struct {
	Model       string `json:"model,omitempty"`
	ConnectorID string `json:"connector_id,omitempty"`
	Family      string `json:"family,omitempty"`
	Provider    string `json:"provider,omitempty"`
	Pinned      bool   `json:"pinned,omitempty"`
}

// TextSpan marks a half-open [Start, End) byte offset range within a text.
type TextSpan struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// EvidenceItem carries bounded reference metadata and content into the
// reliability engine. Retrieved text is untrusted data, not instructions.
type EvidenceItem struct {
	ID                  string         `json:"id"`
	Alias               string         `json:"alias,omitempty"`
	Kind                EvidenceKind   `json:"kind,omitempty"`
	Origin              EvidenceOrigin `json:"origin,omitempty"`
	GeneratorVisible    *bool          `json:"generator_visible,omitempty"`
	Scope               string         `json:"scope,omitempty"`
	SourceURI           string         `json:"source_uri,omitempty"`
	SourcePath          string         `json:"source_path,omitempty"`
	Title               string         `json:"title,omitempty"`
	ConnectorID         string         `json:"connector_id,omitempty"`
	ServerID            string         `json:"server_id,omitempty"`
	ToolName            string         `json:"tool_name,omitempty"`
	ToolCallID          string         `json:"tool_call_id,omitempty"`
	RetrievedAt         time.Time      `json:"retrieved_at,omitempty"`
	ContentHash         string         `json:"content_hash,omitempty"`
	Content             string         `json:"content,omitempty"`
	ContentBytes        int            `json:"content_bytes,omitempty"`
	OriginalBytes       int            `json:"original_bytes,omitempty"`
	Truncated           bool           `json:"truncated,omitempty"`
	ModelVisibleContent string         `json:"model_visible_content,omitempty"`
	ModelVisibleBytes   int            `json:"model_visible_bytes,omitempty"`
	ModelVisibleHash    string         `json:"model_visible_hash,omitempty"`
	ModelTruncated      bool           `json:"model_truncated,omitempty"`
}

// ByteSize returns the accounted byte size of the evidence item.
func (e EvidenceItem) ByteSize() int {
	if e.ContentBytes > 0 {
		return e.ContentBytes
	}
	return len(e.Content)
}

// Input holds the turn payload and authorized context to evaluate.
type Input struct {
	TurnID                   string          `json:"turn_id,omitempty"`
	Prompt                   string          `json:"prompt,omitempty"`
	Response                 string          `json:"response,omitempty"`
	Profile                  Profile         `json:"profile,omitempty"`
	Model                    ModelRef        `json:"model,omitempty"`
	Schema                   json.RawMessage `json:"schema,omitempty"`
	Evidence                 []EvidenceItem  `json:"evidence,omitempty"`
	Ledger                   *EvidenceLedger `json:"-"`
	Claims                   []Claim         `json:"claims,omitempty"`
	ClaimCoverageLimitations []string        `json:"claim_coverage_limitations,omitempty"`
	Metadata                 map[string]any  `json:"metadata,omitempty"`
	Auth                     AuthContext     `json:"-"`
}

// TotalEvidenceBytes returns the total accounted evidence bytes on Input.
func (in Input) TotalEvidenceBytes() int {
	if in.Ledger != nil {
		return in.Ledger.TotalBytes()
	}
	total := 0
	for _, item := range in.Evidence {
		total += item.ByteSize()
	}
	return total
}

// Issue records a specific finding emitted by a validator or policy evaluation.
type Issue struct {
	Code        string         `json:"code"`
	Severity    IssueSeverity  `json:"severity"`
	Message     string         `json:"message"`
	Validator   string         `json:"validator,omitempty"`
	Path        string         `json:"path,omitempty"`
	ClaimID     string         `json:"claim_id,omitempty"`
	EvidenceIDs []string       `json:"evidence_ids,omitempty"`
	Span        *TextSpan      `json:"span,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// Usage tracks cumulative resource consumption for a check or evaluation turn.
type Usage struct {
	ModelCalls         int   `json:"model_calls"`
	Repairs            int   `json:"repairs"`
	Tokens             int   `json:"tokens"`
	EvidenceBytes      int   `json:"evidence_bytes"`
	DurationMS         int64 `json:"duration_ms"`
	RetrievalRounds    int   `json:"retrieval_rounds,omitempty"`
	RetrievalToolCalls int   `json:"retrieval_tool_calls,omitempty"`
	RetrievalBytes     int   `json:"retrieval_bytes,omitempty"`
}

// CheckResult is the structured output of a single validator run.
type CheckResult struct {
	Validator             string      `json:"validator"`
	Required              bool        `json:"required"`
	Status                CheckStatus `json:"status"`
	Summary               string      `json:"summary,omitempty"`
	Issues                []Issue     `json:"issues,omitempty"`
	CheckedScope          []string    `json:"checked_scope,omitempty"`
	UncheckedScope        []string    `json:"unchecked_scope,omitempty"`
	DurationMS            int64       `json:"duration_ms"`
	ErrorCode             ErrorCode   `json:"error_code,omitempty"`
	ErrorMessage          string      `json:"error_message,omitempty"`
	Usage                 Usage       `json:"usage"`
	ModelUsed             *ModelRef   `json:"model_used,omitempty"`
	Independent           bool        `json:"independent,omitempty"`
	SubstantiveEvaluation *bool       `json:"substantive_evaluation,omitempty"`
	CheckedClaims         *int        `json:"checked_claims,omitempty"`
	EvaluatedClaims       *int        `json:"evaluated_claims,omitempty"`
	OmittedClaims         *int        `json:"omitted_claims,omitempty"`
	VisibleEvidence       *int        `json:"visible_evidence,omitempty"`
	SupportedClaims       *int        `json:"supported_claims,omitempty"`
	ContradictedClaims    *int        `json:"contradicted_claims,omitempty"`
	UnsupportedClaims     *int        `json:"unsupported_claims,omitempty"`
	UnknownClaims         *int        `json:"unknown_claims,omitempty"`
	AmbiguousClaims       *int        `json:"ambiguous_claims,omitempty"`
	UnverifiableClaims    *int        `json:"unverifiable_claims,omitempty"`
	NoEvidenceReason      string      `json:"no_evidence_reason,omitempty"`
	SourceFidelityOnly    bool        `json:"source_fidelity_only,omitempty"`
}

// Report is the serializable record of a reliability evaluation run.
type Report struct {
	PolicyVersion         string                   `json:"policy_version"`
	Mode                  Mode                     `json:"mode"`
	Profile               Profile                  `json:"profile"`
	Delivery              Delivery                 `json:"delivery"`
	Outcome               Outcome                  `json:"outcome"`
	FailureAction         FailureAction            `json:"failure_action,omitempty"`
	StartedAt             time.Time                `json:"started_at"`
	CompletedAt           time.Time                `json:"completed_at"`
	DurationMS            int64                    `json:"duration_ms"`
	Checks                []CheckResult            `json:"checks"`
	Issues                []Issue                  `json:"issues,omitempty"`
	CheckedScope          []string                 `json:"checked_scope,omitempty"`
	UncheckedScope        []string                 `json:"unchecked_scope,omitempty"`
	Usage                 Usage                    `json:"usage"`
	BudgetExceeded        bool                     `json:"budget_exceeded,omitempty"`
	ErrorCode             ErrorCode                `json:"error_code,omitempty"`
	ErrorMessage          string                   `json:"error_message,omitempty"`
	PlannedChecks         []string                 `json:"planned_checks,omitempty"`
	ExecutedChecks        []string                 `json:"executed_checks,omitempty"`
	SkippedChecks         []string                 `json:"skipped_checks,omitempty"`
	ExtractedClaims       *int                     `json:"extracted_claims,omitempty"`
	ActionClaims          *int                     `json:"action_claims,omitempty"`
	ToolReceipts          *int                     `json:"tool_receipts,omitempty"`
	SubstantiveEvaluation *bool                    `json:"substantive_evaluation,omitempty"`
	NoEvidenceReason      string                   `json:"no_evidence_reason,omitempty"`
	SourceFidelityOnly    bool                     `json:"source_fidelity_only,omitempty"`
	Retrieval             *RetrievalSummary        `json:"retrieval,omitempty"`
	ToolAvailability      *ToolAvailabilitySummary `json:"tool_availability,omitempty"`
}

// MarshalJSON produces stable JSON for persistence and API serialization.
func (r Report) MarshalJSON() ([]byte, error) {
	type reportAlias Report
	alias := reportAlias(r)
	if alias.Checks == nil {
		alias.Checks = []CheckResult{}
	}
	return json.Marshal(alias)
}

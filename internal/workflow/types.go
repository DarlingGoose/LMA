package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
)

// SchemaVersion identifies the contract version of workflow domain objects.
const SchemaVersion = "1"

// Bounded defaults for contract validation to prevent unbounded payloads and graphs.
const (
	DefaultMaxObjectiveBytes  = 16 * 1024
	DefaultMaxConstraintBytes = 4 * 1024
	DefaultMaxConstraints     = 32
	DefaultMaxLiteralBytes    = 64 * 1024
	DefaultMaxSchemaBytes     = 64 * 1024
	DefaultMaxArgumentsBytes  = 64 * 1024
	DefaultMaxPayloadBytes    = 4 * 1024 * 1024
	DefaultMaxTasksPerPlan    = 64
	DefaultMaxPlanDepth       = 16
	DefaultMaxFanOut          = 16
	DefaultMaxDeliverables    = 32
	DefaultMaxIDLength        = 128
)

// PrincipalKind identifies the type of authenticated caller owning a run.
type PrincipalKind string

const (
	PrincipalBrowser PrincipalKind = "browser"
	PrincipalApp     PrincipalKind = "app"
	PrincipalService PrincipalKind = "service"
)

func (k PrincipalKind) Valid() bool {
	switch k {
	case PrincipalBrowser, PrincipalApp, PrincipalService:
		return true
	default:
		return false
	}
}

// StorageMode mirrors LMA's hosted vs local project storage policy.
type StorageMode string

const (
	StorageModeHosted StorageMode = "hosted"
	StorageModeLocal  StorageMode = "local"
)

func (m StorageMode) Valid() bool {
	return m == StorageModeHosted || m == StorageModeLocal
}

// Scope binds a workflow run and its references to an explicit workspace,
// project, principal, and storage policy. It never carries raw credentials
// or authorization tokens.
type Scope struct {
	WorkspaceID        string        `json:"workspace_id,omitempty"`
	ProjectID          string        `json:"project_id"`
	PrincipalID        string        `json:"principal_id"`
	PrincipalKind      PrincipalKind `json:"principal_kind"`
	AppID              string        `json:"app_id,omitempty"`
	StorageMode        StorageMode   `json:"storage_mode"`
	StorageConnectorID string        `json:"storage_connector_id,omitempty"`
}

func (s Scope) Validate() error {
	if err := validateOpaqueID(s.ProjectID, "scope.project_id"); err != nil {
		return err
	}
	if err := validateOpaqueID(s.PrincipalID, "scope.principal_id"); err != nil {
		return err
	}
	if !s.PrincipalKind.Valid() {
		return FieldError(ErrCodeInvalidContract, "scope.principal_kind", fmt.Sprintf("unknown principal kind %q", s.PrincipalKind))
	}
	if s.PrincipalKind == PrincipalApp && strings.TrimSpace(s.AppID) == "" {
		return FieldError(ErrCodeInvalidContract, "scope.app_id", "app_id is required for app principals")
	}
	if !s.StorageMode.Valid() {
		return FieldError(ErrCodeInvalidContract, "scope.storage_mode", fmt.Sprintf("unknown storage mode %q", s.StorageMode))
	}
	if s.StorageMode == StorageModeLocal && strings.TrimSpace(s.StorageConnectorID) == "" {
		return FieldError(ErrCodeInvalidContract, "scope.storage_connector_id", "storage_connector_id is required for local storage mode")
	}
	return nil
}

// TaskKind classifies the generic execution mechanism of a task node.
// Domain semantics (repository, research, curriculum, etc.) live in capabilities
// and templates, never in TaskKind.
type TaskKind string

const (
	TaskKindReason   TaskKind = "reason"
	TaskKindGenerate TaskKind = "generate"
	TaskKindTool     TaskKind = "tool"
	TaskKindValidate TaskKind = "validate"
	TaskKindDecision TaskKind = "decision"
	TaskKindApproval TaskKind = "approval"
	TaskKindArtifact TaskKind = "artifact"
)

func (k TaskKind) Valid() bool {
	switch k {
	case TaskKindReason,
		TaskKindGenerate,
		TaskKindTool,
		TaskKindValidate,
		TaskKindDecision,
		TaskKindApproval,
		TaskKindArtifact:
		return true
	default:
		return false
	}
}

// ModelRole is a routing hint separated from TaskKind and independent-verifier capability.
type ModelRole string

const (
	ModelRolePlanner     ModelRole = "planner"
	ModelRoleResearcher  ModelRole = "researcher"
	ModelRoleExtractor   ModelRole = "extractor"
	ModelRoleGenerator   ModelRole = "generator"
	ModelRoleSynthesizer ModelRole = "synthesizer"
	ModelRoleReviewer    ModelRole = "reviewer"
	ModelRoleRepairer    ModelRole = "repairer"
)

func (r ModelRole) Valid() bool {
	switch r {
	case ModelRolePlanner,
		ModelRoleResearcher,
		ModelRoleExtractor,
		ModelRoleGenerator,
		ModelRoleSynthesizer,
		ModelRoleReviewer,
		ModelRoleRepairer:
		return true
	default:
		return false
	}
}

// ToReliabilityRole maps a workflow ModelRole to an existing reliability.WorkloadRole
// so unknown roles are never passed into reliability validators.
func (r ModelRole) ToReliabilityRole() (reliability.WorkloadRole, bool) {
	switch r {
	case ModelRolePlanner, ModelRoleResearcher, ModelRoleGenerator, ModelRoleSynthesizer:
		return reliability.RoleGeneration, true
	case ModelRoleExtractor:
		return reliability.RoleClaimExtraction, true
	case ModelRoleReviewer:
		return reliability.RoleVerification, true
	case ModelRoleRepairer:
		return reliability.RoleRepair, true
	default:
		return "", false
	}
}

// EffectClass classifies the side-effect boundary of a capability or task.
type EffectClass string

const (
	EffectPure             EffectClass = "pure"
	EffectReadOnly         EffectClass = "read_only"
	EffectStagedWrite      EffectClass = "staged_write"
	EffectExternalMutation EffectClass = "external_mutation"
)

func (e EffectClass) Valid() bool {
	switch e {
	case EffectPure, EffectReadOnly, EffectStagedWrite, EffectExternalMutation:
		return true
	default:
		return false
	}
}

// RetryClass declares whether failed attempts may be retried automatically.
type RetryClass string

const (
	RetryNone          RetryClass = "none"
	RetryTransient     RetryClass = "transient"
	RetryIdempotent    RetryClass = "idempotent"
	RetryReconcileOnly RetryClass = "reconcile_only"
)

func (r RetryClass) Valid() bool {
	switch r {
	case RetryNone, RetryTransient, RetryIdempotent, RetryReconcileOnly:
		return true
	default:
		return false
	}
}

// InputRefKind distinguishes the provenance of a task or run input.
type InputRefKind string

const (
	InputRefExistingResource InputRefKind = "existing_resource"
	InputRefLiteral          InputRefKind = "literal_input"
	InputRefUpstreamOutput   InputRefKind = "upstream_output"
	InputRefProposedArtifact InputRefKind = "proposed_artifact"
)

func (k InputRefKind) Valid() bool {
	switch k {
	case InputRefExistingResource,
		InputRefLiteral,
		InputRefUpstreamOutput,
		InputRefProposedArtifact:
		return true
	default:
		return false
	}
}

// InputRef is a typed, project-scoped reference to an input.
// Existing resources, literal inputs, accepted upstream outputs, and proposed
// new artifacts are explicitly distinguished.
type InputRef struct {
	Name         string          `json:"name"`
	Kind         InputRefKind    `json:"kind"`
	ProjectID    string          `json:"project_id,omitempty"`
	ResourceID   string          `json:"resource_id,omitempty"`
	TaskID       string          `json:"task_id,omitempty"`
	OutputName   string          `json:"output_name,omitempty"`
	ArtifactPath string          `json:"artifact_path,omitempty"`
	Literal      json.RawMessage `json:"literal,omitempty"`
	ContentHash  string          `json:"content_hash,omitempty"`
	MediaType    string          `json:"media_type,omitempty"`
	ByteSize     int64           `json:"byte_size,omitempty"`
}

// Validate checks structural validity and enforces that the reference does not
// cross project boundaries when expectedProjectID is provided.
func (r InputRef) Validate(expectedProjectID string) error {
	if err := validateOpaqueID(r.Name, "input_ref.name"); err != nil {
		return err
	}
	if !r.Kind.Valid() {
		return FieldError(ErrCodeMalformedRef, "input_ref.kind", fmt.Sprintf("unknown input_ref kind %q", r.Kind))
	}
	if r.ProjectID != "" && expectedProjectID != "" && r.ProjectID != expectedProjectID {
		return FieldError(ErrCodeCrossProjectRef, "input_ref.project_id", fmt.Sprintf("input %q references project %q outside run project %q", r.Name, r.ProjectID, expectedProjectID))
	}
	if r.ByteSize < 0 || r.ByteSize > DefaultMaxPayloadBytes {
		return FieldError(ErrCodePayloadTooLarge, "input_ref.byte_size", fmt.Sprintf("input %q byte_size %d out of bounds", r.Name, r.ByteSize))
	}
	switch r.Kind {
	case InputRefExistingResource:
		if strings.TrimSpace(r.ResourceID) == "" {
			return FieldError(ErrCodeMalformedRef, "input_ref.resource_id", "existing_resource requires resource_id")
		}
		if r.ProjectID == "" {
			return FieldError(ErrCodeMalformedRef, "input_ref.project_id", "existing_resource requires explicit project_id")
		}
	case InputRefLiteral:
		if len(r.Literal) == 0 {
			return FieldError(ErrCodeMalformedRef, "input_ref.literal", "literal_input requires literal payload")
		}
		if len(r.Literal) > DefaultMaxLiteralBytes {
			return FieldError(ErrCodePayloadTooLarge, "input_ref.literal", fmt.Sprintf("literal payload exceeds %d bytes", DefaultMaxLiteralBytes))
		}
		if !json.Valid(r.Literal) {
			return FieldError(ErrCodeMalformedRef, "input_ref.literal", "literal_input must be valid JSON")
		}
	case InputRefUpstreamOutput:
		if err := validateOpaqueID(r.TaskID, "input_ref.task_id"); err != nil {
			return FieldError(ErrCodeMalformedRef, "input_ref.task_id", "upstream_output requires task_id")
		}
		if err := validateOpaqueID(r.OutputName, "input_ref.output_name"); err != nil {
			return FieldError(ErrCodeMalformedRef, "input_ref.output_name", "upstream_output requires output_name")
		}
	case InputRefProposedArtifact:
		if err := validateSafeRelativePath(r.ArtifactPath); err != nil {
			return FieldError(ErrCodeMalformedRef, "input_ref.artifact_path", err.Error())
		}
	}
	return nil
}

// OutputRef points to an immutable, content-addressed output committed by a task attempt.
type OutputRef struct {
	Name        string    `json:"name"`
	TaskID      string    `json:"task_id"`
	AttemptID   string    `json:"attempt_id"`
	PayloadID   string    `json:"payload_id"`
	ContentHash string    `json:"content_hash"`
	MediaType   string    `json:"media_type"`
	ByteSize    int64     `json:"byte_size"`
	Published   bool      `json:"published"`
	CommittedAt time.Time `json:"committed_at,omitempty"`
}

func (o OutputRef) Validate() error {
	if err := validateOpaqueID(o.Name, "output_ref.name"); err != nil {
		return err
	}
	if err := validateOpaqueID(o.TaskID, "output_ref.task_id"); err != nil {
		return err
	}
	if err := validateOpaqueID(o.AttemptID, "output_ref.attempt_id"); err != nil {
		return err
	}
	if err := validateOpaqueID(o.PayloadID, "output_ref.payload_id"); err != nil {
		return err
	}
	if strings.TrimSpace(o.ContentHash) == "" {
		return FieldError(ErrCodeMalformedRef, "output_ref.content_hash", "content_hash is required")
	}
	if strings.TrimSpace(o.MediaType) == "" {
		return FieldError(ErrCodeMalformedRef, "output_ref.media_type", "media_type is required")
	}
	if o.ByteSize < 0 || o.ByteSize > DefaultMaxPayloadBytes {
		return FieldError(ErrCodePayloadTooLarge, "output_ref.byte_size", "byte_size out of bounds")
	}
	return nil
}

// DeliverableSpec declares an expected run deliverable and its producing task/output.
type DeliverableSpec struct {
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Required     bool            `json:"required"`
	MediaType    string          `json:"media_type"`
	Schema       json.RawMessage `json:"schema,omitempty"`
	SourceTaskID string          `json:"source_task_id"`
	OutputName   string          `json:"output_name"`
	MaxBytes     int64           `json:"max_bytes,omitempty"`
}

func (d DeliverableSpec) Validate() error {
	if err := validateOpaqueID(d.Name, "deliverable.name"); err != nil {
		return err
	}
	if strings.TrimSpace(d.MediaType) == "" {
		return FieldError(ErrCodeInvalidContract, "deliverable.media_type", "media_type is required")
	}
	if err := validateOpaqueID(d.SourceTaskID, "deliverable.source_task_id"); err != nil {
		return err
	}
	if err := validateOpaqueID(d.OutputName, "deliverable.output_name"); err != nil {
		return err
	}
	if len(d.Schema) > DefaultMaxSchemaBytes {
		return FieldError(ErrCodePayloadTooLarge, "deliverable.schema", "deliverable schema exceeds maximum size")
	}
	if len(d.Schema) > 0 && !json.Valid(d.Schema) {
		return FieldError(ErrCodeInvalidContract, "deliverable.schema", "deliverable schema must be valid JSON")
	}
	if d.MaxBytes < 0 {
		return FieldError(ErrCodeInvalidContract, "deliverable.max_bytes", "max_bytes cannot be negative")
	}
	return nil
}

// Budget defines shared workflow execution ceilings across planning, tasks,
// verification, repair, and artifact generation.
type Budget struct {
	MaxTasks         int   `json:"max_tasks"`
	MaxRevisions     int   `json:"max_revisions"`
	MaxModelCalls    int   `json:"max_model_calls"`
	MaxTokens        int64 `json:"max_tokens"`
	MaxToolCalls     int   `json:"max_tool_calls"`
	MaxRepairs       int   `json:"max_repairs"`
	MaxEvidenceBytes int64 `json:"max_evidence_bytes"`
	MaxArtifactCount int   `json:"max_artifact_count"`
	MaxArtifactBytes int64 `json:"max_artifact_bytes"`
	MaxConcurrency   int   `json:"max_concurrency"`
	MaxWallTimeMS    int64 `json:"max_wall_time_ms"`
}

// DefaultBudget returns conservative default execution bounds.
func DefaultBudget() Budget {
	return Budget{
		MaxTasks:         32,
		MaxRevisions:     3,
		MaxModelCalls:    40,
		MaxTokens:        128000,
		MaxToolCalls:     60,
		MaxRepairs:       8,
		MaxEvidenceBytes: 2 * 1024 * 1024,
		MaxArtifactCount: 32,
		MaxArtifactBytes: 16 * 1024 * 1024,
		MaxConcurrency:   1, // sequential default for single small local model
		MaxWallTimeMS:    int64((15 * time.Minute) / time.Millisecond),
	}
}

func (b Budget) Validate() error {
	if b.MaxTasks < 0 || b.MaxTasks > DefaultMaxTasksPerPlan {
		return FieldError(ErrCodeInvalidContract, "budget.max_tasks", fmt.Sprintf("max_tasks must be between 0 and %d", DefaultMaxTasksPerPlan))
	}
	if b.MaxRevisions < 0 || b.MaxModelCalls < 0 || b.MaxTokens < 0 || b.MaxToolCalls < 0 ||
		b.MaxRepairs < 0 || b.MaxEvidenceBytes < 0 || b.MaxArtifactCount < 0 ||
		b.MaxArtifactBytes < 0 || b.MaxConcurrency < 0 || b.MaxWallTimeMS < 0 {
		return FieldError(ErrCodeInvalidContract, "budget", "budget limits cannot be negative")
	}
	return nil
}

// BudgetUsage tracks observed resource consumption against Budget.
type BudgetUsage struct {
	TasksExecuted int   `json:"tasks_executed"`
	Revisions     int   `json:"revisions"`
	ModelCalls    int   `json:"model_calls"`
	Tokens        int64 `json:"tokens"`
	ToolCalls     int   `json:"tool_calls"`
	Repairs       int   `json:"repairs"`
	EvidenceBytes int64 `json:"evidence_bytes"`
	ArtifactCount int   `json:"artifact_count"`
	ArtifactBytes int64 `json:"artifact_bytes"`
	ElapsedMS     int64 `json:"elapsed_ms"`
}

// CapabilityRequirement declares a capability needed by a task.
type CapabilityRequirement struct {
	CapabilityID string      `json:"capability_id"`
	Version      string      `json:"version,omitempty"`
	EffectClass  EffectClass `json:"effect_class"`
	Required     bool        `json:"required"`
}

func (c CapabilityRequirement) Validate() error {
	if err := validateOpaqueID(c.CapabilityID, "capability.capability_id"); err != nil {
		return err
	}
	if !c.EffectClass.Valid() {
		return FieldError(ErrCodeInvalidContract, "capability.effect_class", fmt.Sprintf("unknown effect_class %q", c.EffectClass))
	}
	return nil
}

// ModelRequirement declares model routing hints for model-backed tasks.
type ModelRequirement struct {
	Role                       ModelRole             `json:"role"`
	PreferredModel             *reliability.ModelRef `json:"preferred_model,omitempty"`
	RequireStructuredOutput    bool                  `json:"require_structured_output,omitempty"`
	RequireToolCalling         bool                  `json:"require_tool_calling,omitempty"`
	MinContextTokens           int                   `json:"min_context_tokens,omitempty"`
	RequireIndependentVerifier bool                  `json:"require_independent_verifier,omitempty"`
	AllowCrossDevice           bool                  `json:"allow_cross_device,omitempty"`
}

func (m ModelRequirement) Validate() error {
	if !m.Role.Valid() {
		return FieldError(ErrCodeInvalidContract, "model.role", fmt.Sprintf("unknown model role %q", m.Role))
	}
	if m.MinContextTokens < 0 {
		return FieldError(ErrCodeInvalidContract, "model.min_context_tokens", "min_context_tokens cannot be negative")
	}
	return nil
}

// RouteAudit records observed model/connector routing details for an attempt.
// It contains no credentials or authorization grants.
type RouteAudit struct {
	ConnectorID  string `json:"connector_id,omitempty"`
	Model        string `json:"model,omitempty"`
	ModelDigest  string `json:"model_digest,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Family       string `json:"family,omitempty"`
	Independent  bool   `json:"independent,omitempty"`
	CrossDevice  bool   `json:"cross_device,omitempty"`
	Reason       string `json:"reason,omitempty"`
	InputTokens  int64  `json:"input_tokens,omitempty"`
	OutputTokens int64  `json:"output_tokens,omitempty"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
}

// ValidationRequirement configures task-level validation expectations while
// reusing reliability.Profile and reliability.PolicyOverride semantics.
type ValidationRequirement struct {
	Profile              reliability.Profile         `json:"profile,omitempty"`
	RequireSchemaCheck   bool                        `json:"require_schema_check,omitempty"`
	RequireCitationCheck bool                        `json:"require_citation_check,omitempty"`
	RequireReceiptCheck  bool                        `json:"require_receipt_check,omitempty"`
	RequireSemanticCheck bool                        `json:"require_semantic_check,omitempty"`
	AllowWarnings        bool                        `json:"allow_warnings,omitempty"`
	PolicyOverride       *reliability.PolicyOverride `json:"policy_override,omitempty"`
}

func (v ValidationRequirement) Validate() error {
	if v.Profile != "" && !v.Profile.Valid() {
		return FieldError(ErrCodeInvalidContract, "validation.profile", fmt.Sprintf("unknown reliability profile %q", v.Profile))
	}
	if v.PolicyOverride != nil {
		if err := v.PolicyOverride.Validate(); err != nil {
			return WrapError(ErrCodeInvalidContract, "invalid reliability policy override", err)
		}
	}
	return nil
}

// ApprovalRequirement declares whether a task requires explicit human approval.
// An approval decision authorizes an effect; it is never a factual guarantee.
type ApprovalRequirement struct {
	Required        bool        `json:"required"`
	Reason          string      `json:"reason,omitempty"`
	EffectClass     EffectClass `json:"effect_class,omitempty"`
	TargetSummary   string      `json:"target_summary,omitempty"`
	ExpiresAfterSec int         `json:"expires_after_sec,omitempty"`
}

func (a ApprovalRequirement) Validate() error {
	if a.EffectClass != "" && !a.EffectClass.Valid() {
		return FieldError(ErrCodeInvalidContract, "approval.effect_class", fmt.Sprintf("unknown approval effect_class %q", a.EffectClass))
	}
	if a.ExpiresAfterSec < 0 {
		return FieldError(ErrCodeInvalidContract, "approval.expires_after_sec", "expires_after_sec cannot be negative")
	}
	return nil
}

// PredicateKind is a bounded, non-executable completion predicate vocabulary.
type PredicateKind string

const (
	PredicateOutputCommitted PredicateKind = "output_committed"
	PredicateSchemaValid     PredicateKind = "schema_valid"
	PredicateNonEmpty        PredicateKind = "non_empty"
	PredicateFieldEquals     PredicateKind = "field_equals"
)

func (p PredicateKind) Valid() bool {
	switch p {
	case PredicateOutputCommitted, PredicateSchemaValid, PredicateNonEmpty, PredicateFieldEquals:
		return true
	default:
		return false
	}
}

// CompletionPredicate defines a declarative completion check without arbitrary expressions.
type CompletionPredicate struct {
	Kind          PredicateKind   `json:"kind"`
	FieldPath     string          `json:"field_path,omitempty"`
	ExpectedValue json.RawMessage `json:"expected_value,omitempty"`
}

func (p CompletionPredicate) Validate() error {
	if !p.Kind.Valid() {
		return FieldError(ErrCodeInvalidContract, "completion_predicate.kind", fmt.Sprintf("unknown predicate kind %q", p.Kind))
	}
	if p.Kind == PredicateFieldEquals {
		if strings.TrimSpace(p.FieldPath) == "" {
			return FieldError(ErrCodeInvalidContract, "completion_predicate.field_path", "field_path is required for field_equals")
		}
		if len(p.ExpectedValue) == 0 || !json.Valid(p.ExpectedValue) {
			return FieldError(ErrCodeInvalidContract, "completion_predicate.expected_value", "expected_value must be valid JSON")
		}
	}
	return nil
}

// OutputBounds defines expected output format, optional JSON schema, and byte limits.
type OutputBounds struct {
	OutputName string          `json:"output_name"`
	MediaType  string          `json:"media_type"`
	Schema     json.RawMessage `json:"schema,omitempty"`
	MinBytes   int64           `json:"min_bytes,omitempty"`
	MaxBytes   int64           `json:"max_bytes,omitempty"`
}

func (o OutputBounds) Validate() error {
	if err := validateOpaqueID(o.OutputName, "expected_output.output_name"); err != nil {
		return err
	}
	if strings.TrimSpace(o.MediaType) == "" {
		return FieldError(ErrCodeInvalidContract, "expected_output.media_type", "media_type is required")
	}
	if len(o.Schema) > DefaultMaxSchemaBytes {
		return FieldError(ErrCodePayloadTooLarge, "expected_output.schema", "output schema exceeds maximum size")
	}
	if len(o.Schema) > 0 && !json.Valid(o.Schema) {
		return FieldError(ErrCodeInvalidContract, "expected_output.schema", "output schema must be valid JSON")
	}
	if o.MinBytes < 0 || o.MaxBytes < 0 {
		return FieldError(ErrCodeInvalidContract, "expected_output", "byte bounds cannot be negative")
	}
	if o.MaxBytes > 0 && o.MinBytes > o.MaxBytes {
		return FieldError(ErrCodeInvalidContract, "expected_output", "min_bytes cannot exceed max_bytes")
	}
	if o.MaxBytes > DefaultMaxPayloadBytes {
		return FieldError(ErrCodePayloadTooLarge, "expected_output.max_bytes", "max_bytes exceeds global payload limit")
	}
	return nil
}

// TemplateProvenance records optional immutable template version metadata.
type TemplateProvenance struct {
	TemplateID      string `json:"template_id"`
	TemplateVersion string `json:"template_version"`
	TemplateHash    string `json:"template_hash,omitempty"`
}

func (t TemplateProvenance) Validate() error {
	if err := validateOpaqueID(t.TemplateID, "template.template_id"); err != nil {
		return err
	}
	if strings.TrimSpace(t.TemplateVersion) == "" {
		return FieldError(ErrCodeInvalidContract, "template.template_version", "template_version is required")
	}
	return nil
}

// TaskSpec defines a single bounded task node in a PlanRevision.
type TaskSpec struct {
	ID                   string                 `json:"id"`
	Name                 string                 `json:"name"`
	Description          string                 `json:"description,omitempty"`
	Kind                 TaskKind               `json:"kind"`
	Dependencies         []string               `json:"dependencies,omitempty"`
	Optional             bool                   `json:"optional,omitempty"`
	Capability           *CapabilityRequirement `json:"capability,omitempty"`
	Model                *ModelRequirement      `json:"model,omitempty"`
	Inputs               []InputRef             `json:"inputs,omitempty"`
	ExpectedOutput       OutputBounds           `json:"expected_output"`
	CompletionPredicates []CompletionPredicate  `json:"completion_predicates,omitempty"`
	RetryClass           RetryClass             `json:"retry_class"`
	MaxAttempts          int                    `json:"max_attempts,omitempty"`
	Validation           ValidationRequirement  `json:"validation,omitempty"`
	Approval             ApprovalRequirement    `json:"approval,omitempty"`
	Arguments            json.RawMessage        `json:"arguments,omitempty"`
	Metadata             map[string]string      `json:"metadata,omitempty"`
}

func (t TaskSpec) Validate(expectedProjectID string) error {
	if err := validateOpaqueID(t.ID, "task.id"); err != nil {
		return err
	}
	if strings.TrimSpace(t.Name) == "" {
		return FieldError(ErrCodeInvalidContract, "task.name", "task name is required")
	}
	if !t.Kind.Valid() {
		return FieldError(ErrCodeInvalidContract, "task.kind", fmt.Sprintf("unknown task kind %q", t.Kind))
	}
	if !t.RetryClass.Valid() {
		return FieldError(ErrCodeInvalidContract, "task.retry_class", fmt.Sprintf("unknown retry_class %q", t.RetryClass))
	}
	if t.MaxAttempts < 0 {
		return FieldError(ErrCodeInvalidContract, "task.max_attempts", "max_attempts cannot be negative")
	}
	if t.Capability != nil {
		if err := t.Capability.Validate(); err != nil {
			return err
		}
	}
	if t.Kind == TaskKindTool && t.Capability == nil {
		return FieldError(ErrCodeInvalidContract, "task.capability", "tool task requires capability specification")
	}
	if t.Model != nil {
		if err := t.Model.Validate(); err != nil {
			return err
		}
	}
	for _, in := range t.Inputs {
		if err := in.Validate(expectedProjectID); err != nil {
			return err
		}
	}
	if err := t.ExpectedOutput.Validate(); err != nil {
		return err
	}
	for _, pred := range t.CompletionPredicates {
		if err := pred.Validate(); err != nil {
			return err
		}
	}
	if err := t.Validation.Validate(); err != nil {
		return err
	}
	if err := t.Approval.Validate(); err != nil {
		return err
	}
	if len(t.Arguments) > DefaultMaxArgumentsBytes {
		return FieldError(ErrCodePayloadTooLarge, "task.arguments", "task arguments exceed maximum size")
	}
	if len(t.Arguments) > 0 && !json.Valid(t.Arguments) {
		return FieldError(ErrCodeInvalidContract, "task.arguments", "task arguments must be valid JSON")
	}
	return nil
}

// EffectiveMaxAttempts returns MaxAttempts or 1 if unset.
func (t TaskSpec) EffectiveMaxAttempts() int {
	if t.MaxAttempts <= 0 {
		return 1
	}
	return t.MaxAttempts
}

// PlanRevision is an immutable, versioned DAG snapshot for a workflow run.
type PlanRevision struct {
	SchemaVersion  string              `json:"schema_version"`
	ID             string              `json:"id"`
	RunID          string              `json:"run_id"`
	Revision       int                 `json:"revision"`
	ParentRevision int                 `json:"parent_revision,omitempty"`
	CreatedAt      time.Time           `json:"created_at"`
	Reason         string              `json:"reason,omitempty"`
	Template       *TemplateProvenance `json:"template,omitempty"`
	Tasks          []TaskSpec          `json:"tasks"`
	Deliverables   []DeliverableSpec   `json:"deliverables,omitempty"`
	ContentHash    string              `json:"content_hash,omitempty"`
}

func (p PlanRevision) Validate(expectedProjectID string) error {
	if p.SchemaVersion != SchemaVersion {
		return FieldError(ErrCodeUnsupportedVersion, "plan.schema_version", fmt.Sprintf("unsupported schema version %q (expected %q)", p.SchemaVersion, SchemaVersion))
	}
	if err := validateOpaqueID(p.ID, "plan.id"); err != nil {
		return err
	}
	if err := validateOpaqueID(p.RunID, "plan.run_id"); err != nil {
		return err
	}
	if p.Revision <= 0 {
		return FieldError(ErrCodeInvalidContract, "plan.revision", "revision must be positive")
	}
	if p.ParentRevision < 0 || p.ParentRevision >= p.Revision {
		return FieldError(ErrCodeInvalidContract, "plan.parent_revision", "parent_revision must be >= 0 and < revision")
	}
	if p.Template != nil {
		if err := p.Template.Validate(); err != nil {
			return err
		}
	}
	if len(p.Tasks) == 0 {
		return FieldError(ErrCodePlanInvalid, "plan.tasks", "plan must contain at least one task")
	}
	if len(p.Tasks) > DefaultMaxTasksPerPlan {
		return FieldError(ErrCodePayloadTooLarge, "plan.tasks", fmt.Sprintf("plan task count %d exceeds limit %d", len(p.Tasks), DefaultMaxTasksPerPlan))
	}
	if len(p.Deliverables) > DefaultMaxDeliverables {
		return FieldError(ErrCodePayloadTooLarge, "plan.deliverables", fmt.Sprintf("deliverable count %d exceeds limit %d", len(p.Deliverables), DefaultMaxDeliverables))
	}
	for _, t := range p.Tasks {
		if err := t.Validate(expectedProjectID); err != nil {
			return err
		}
	}
	for _, d := range p.Deliverables {
		if err := d.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// TaskAttempt records a single leased execution attempt of a task.
type TaskAttempt struct {
	SchemaVersion     string               `json:"schema_version"`
	ID                string               `json:"id"`
	RunID             string               `json:"run_id"`
	TaskID            string               `json:"task_id"`
	PlanRevision      int                  `json:"plan_revision"`
	AttemptNumber     int                  `json:"attempt_number"`
	LeaseEpoch        int64                `json:"lease_epoch"`
	WorkerID          string               `json:"worker_id,omitempty"`
	Status            AttemptStatus        `json:"status"`
	ValidationStatus  ValidationStatus     `json:"validation_status"`
	SourceCoverage    SourceCoverageStatus `json:"source_coverage"`
	RouteAudit        *RouteAudit          `json:"route_audit,omitempty"`
	Output            *OutputRef           `json:"output,omitempty"`
	ReliabilityReport *reliability.Report  `json:"reliability_report,omitempty"`
	ErrorCode         ErrorCode            `json:"error_code,omitempty"`
	ErrorMessage      string               `json:"error_message,omitempty"`
	Warnings          []string             `json:"warnings,omitempty"`
	StartedAt         time.Time            `json:"started_at"`
	UpdatedAt         time.Time            `json:"updated_at"`
	CompletedAt       *time.Time           `json:"completed_at,omitempty"`
}

func (a TaskAttempt) Validate() error {
	if a.SchemaVersion != SchemaVersion {
		return FieldError(ErrCodeUnsupportedVersion, "attempt.schema_version", fmt.Sprintf("unsupported schema version %q", a.SchemaVersion))
	}
	if err := validateOpaqueID(a.ID, "attempt.id"); err != nil {
		return err
	}
	if err := validateOpaqueID(a.RunID, "attempt.run_id"); err != nil {
		return err
	}
	if err := validateOpaqueID(a.TaskID, "attempt.task_id"); err != nil {
		return err
	}
	if a.PlanRevision <= 0 || a.AttemptNumber <= 0 || a.LeaseEpoch <= 0 {
		return FieldError(ErrCodeInvalidContract, "attempt", "plan_revision, attempt_number, and lease_epoch must be positive")
	}
	if !a.Status.Valid() {
		return FieldError(ErrCodeInvalidContract, "attempt.status", fmt.Sprintf("unknown attempt status %q", a.Status))
	}
	if !a.ValidationStatus.Valid() {
		return FieldError(ErrCodeInvalidContract, "attempt.validation_status", fmt.Sprintf("unknown validation status %q", a.ValidationStatus))
	}
	if !a.SourceCoverage.Valid() {
		return FieldError(ErrCodeInvalidContract, "attempt.source_coverage", fmt.Sprintf("unknown source coverage %q", a.SourceCoverage))
	}
	if a.Output != nil {
		if err := a.Output.Validate(); err != nil {
			return err
		}
	}
	if a.Status == AttemptStatusAccepted {
		if err := ValidateTaskAcceptance(a); err != nil {
			return err
		}
	}
	return nil
}

// TaskState summarizes the durable current state of a task within a run.
type TaskState struct {
	TaskID            string           `json:"task_id"`
	Status            TaskStatus       `json:"status"`
	LatestAttemptID   string           `json:"latest_attempt_id,omitempty"`
	AcceptedAttemptID string           `json:"accepted_attempt_id,omitempty"`
	AcceptedOutput    *OutputRef       `json:"accepted_output,omitempty"`
	ValidationStatus  ValidationStatus `json:"validation_status"`
	AttemptCount      int              `json:"attempt_count"`
	ErrorCode         ErrorCode        `json:"error_code,omitempty"`
	ErrorMessage      string           `json:"error_message,omitempty"`
	UpdatedAt         time.Time        `json:"updated_at"`
}

// RunSnapshot captures the immutable authorized objective, constraints, policy,
// initial inputs, deliverables, and budget at run creation time.
// Server authorization is still re-resolved at execution time.
type RunSnapshot struct {
	Objective         string              `json:"objective"`
	AllowCrossDevice  bool                `json:"allow_cross_device,omitempty"`
	ContextMode       string              `json:"context_mode,omitempty"`
	ContextMaxTokens  int                 `json:"context_max_tokens,omitempty"`
	Constraints       []string            `json:"constraints,omitempty"`
	InitialInputs     []InputRef          `json:"initial_inputs,omitempty"`
	Deliverables      []DeliverableSpec   `json:"deliverables,omitempty"`
	ReliabilityPolicy reliability.Policy  `json:"reliability_policy"`
	Budget            Budget              `json:"budget"`
	Template          *TemplateProvenance `json:"template,omitempty"`
	CreatedAt         time.Time           `json:"created_at"`
}

func (s RunSnapshot) Validate(expectedProjectID string) error {
	if s.ContextMode != "" && s.ContextMode != "default" && s.ContextMode != "auto" && s.ContextMode != "fixed" {
		return FieldError(ErrCodeInvalidContract, "snapshot.context_mode", "must be default, auto, or fixed")
	}
	if s.ContextMaxTokens != 0 && (s.ContextMaxTokens < 4096 || s.ContextMaxTokens > 131072) {
		return FieldError(ErrCodeInvalidContract, "snapshot.context_max_tokens", "must be 0 or between 4096 and 131072")
	}
	if strings.TrimSpace(s.Objective) == "" {
		return FieldError(ErrCodeInvalidContract, "snapshot.objective", "objective is required")
	}
	if len(s.Objective) > DefaultMaxObjectiveBytes {
		return FieldError(ErrCodePayloadTooLarge, "snapshot.objective", fmt.Sprintf("objective exceeds %d bytes", DefaultMaxObjectiveBytes))
	}
	if len(s.Constraints) > DefaultMaxConstraints {
		return FieldError(ErrCodePayloadTooLarge, "snapshot.constraints", fmt.Sprintf("constraint count exceeds %d", DefaultMaxConstraints))
	}
	for i, c := range s.Constraints {
		if len(c) > DefaultMaxConstraintBytes {
			return FieldError(ErrCodePayloadTooLarge, fmt.Sprintf("snapshot.constraints[%d]", i), "constraint exceeds maximum size")
		}
	}
	for _, in := range s.InitialInputs {
		if err := in.Validate(expectedProjectID); err != nil {
			return err
		}
	}
	for _, del := range s.Deliverables {
		if err := del.Validate(); err != nil {
			return err
		}
	}
	if err := s.ReliabilityPolicy.Validate(); err != nil {
		return WrapError(ErrCodeInvalidContract, "invalid reliability policy in snapshot", err)
	}
	if err := s.Budget.Validate(); err != nil {
		return err
	}
	if s.Template != nil {
		if err := s.Template.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Run is the durable top-level workflow execution record.
// Opaque runtime authorization context (Auth) is intentionally excluded from
// serialization so credentials and grants are never persisted or exposed.
type Run struct {
	SchemaVersion      string                  `json:"schema_version"`
	ID                 string                  `json:"id"`
	IdempotencyKey     string                  `json:"idempotency_key,omitempty"`
	SubmissionHash     string                  `json:"submission_hash,omitempty"`
	Scope              Scope                   `json:"scope"`
	Status             RunStatus               `json:"status"`
	ValidationStatus   ValidationStatus        `json:"validation_status"`
	SourceCoverage     SourceCoverageStatus    `json:"source_coverage"`
	Snapshot           RunSnapshot             `json:"snapshot"`
	ActivePlanRevision int                     `json:"active_plan_revision"`
	BudgetUsage        BudgetUsage             `json:"budget_usage"`
	DeliverableOutputs map[string]OutputRef    `json:"deliverable_outputs,omitempty"`
	ErrorCode          ErrorCode               `json:"error_code,omitempty"`
	ErrorMessage       string                  `json:"error_message,omitempty"`
	Warnings           []string                `json:"warnings,omitempty"`
	Version            int64                   `json:"version"`
	CreatedAt          time.Time               `json:"created_at"`
	UpdatedAt          time.Time               `json:"updated_at"`
	CompletedAt        *time.Time              `json:"completed_at,omitempty"`
	Auth               reliability.AuthContext `json:"-"`
}

func (r Run) Validate() error {
	if r.SchemaVersion != SchemaVersion {
		return FieldError(ErrCodeUnsupportedVersion, "run.schema_version", fmt.Sprintf("unsupported schema version %q (expected %q)", r.SchemaVersion, SchemaVersion))
	}
	if err := validateOpaqueID(r.ID, "run.id"); err != nil {
		return err
	}
	if err := r.Scope.Validate(); err != nil {
		return err
	}
	if !r.Status.Valid() {
		return FieldError(ErrCodeInvalidContract, "run.status", fmt.Sprintf("unknown run status %q", r.Status))
	}
	if !r.ValidationStatus.Valid() {
		return FieldError(ErrCodeInvalidContract, "run.validation_status", fmt.Sprintf("unknown validation status %q", r.ValidationStatus))
	}
	if !r.SourceCoverage.Valid() {
		return FieldError(ErrCodeInvalidContract, "run.source_coverage", fmt.Sprintf("unknown source coverage %q", r.SourceCoverage))
	}
	if err := r.Snapshot.Validate(r.Scope.ProjectID); err != nil {
		return err
	}
	if r.ActivePlanRevision < 0 {
		return FieldError(ErrCodeInvalidContract, "run.active_plan_revision", "active_plan_revision cannot be negative")
	}
	if r.Version < 0 {
		return FieldError(ErrCodeInvalidContract, "run.version", "version cannot be negative")
	}
	for name, out := range r.DeliverableOutputs {
		if strings.TrimSpace(name) == "" {
			return FieldError(ErrCodeInvalidContract, "run.deliverable_outputs", "deliverable name cannot be empty")
		}
		if err := out.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// PayloadRecord stores immutable, content-addressed output or artifact bytes
// scoped to a project and run. Payloads are staged privately and only become
// visible after atomic commit.
type PayloadRecord struct {
	PayloadID   string     `json:"payload_id"`
	RunID       string     `json:"run_id"`
	ProjectID   string     `json:"project_id"`
	TaskID      string     `json:"task_id,omitempty"`
	AttemptID   string     `json:"attempt_id,omitempty"`
	MediaType   string     `json:"media_type"`
	ContentHash string     `json:"content_hash"`
	ByteSize    int64      `json:"byte_size"`
	Published   bool       `json:"published"`
	CreatedAt   time.Time  `json:"created_at"`
	CommittedAt *time.Time `json:"committed_at,omitempty"`
}

// OutboxEvent is a privacy-safe, ordered operational event published atomically
// with state transitions. It must never contain raw prompts, credentials, or
// private evidence bodies.
type OutboxEvent struct {
	Sequence  int64             `json:"sequence"`
	EventID   string            `json:"event_id"`
	RunID     string            `json:"run_id"`
	ProjectID string            `json:"project_id"`
	TaskID    string            `json:"task_id,omitempty"`
	AttemptID string            `json:"attempt_id,omitempty"`
	Type      string            `json:"type"`
	Status    string            `json:"status,omitempty"`
	Meta      map[string]string `json:"meta,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
}

// ComputeCanonicalHash returns the lowercase SHA-256 hex digest of v's canonical JSON encoding.
func ComputeCanonicalHash(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", WrapError(ErrCodeInvalidContract, "failed to marshal value for hashing", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// ComputeBytesHash returns the lowercase SHA-256 hex digest of raw bytes.
func ComputeBytesHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validateOpaqueID(id, field string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return FieldError(ErrCodeInvalidContract, field, "identifier is required")
	}
	if len(trimmed) > DefaultMaxIDLength {
		return FieldError(ErrCodePayloadTooLarge, field, fmt.Sprintf("identifier exceeds %d bytes", DefaultMaxIDLength))
	}
	for _, r := range trimmed {
		if r <= 0x1f || r == 0x7f {
			return FieldError(ErrCodeInvalidContract, field, "identifier contains control characters")
		}
	}
	return nil
}

func validateSafeRelativePath(p string) error {
	p = strings.TrimSpace(p)
	if p == "" {
		return fmt.Errorf("artifact_path is required")
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") || strings.Contains(p, ":") {
		return fmt.Errorf("artifact_path must be a relative path")
	}
	if strings.Contains(p, "\x00") {
		return fmt.Errorf("artifact_path contains null byte")
	}
	for _, part := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." || part == "." {
			return fmt.Errorf("artifact_path must not contain traversal segments")
		}
	}
	return nil
}

package datastore

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/reliability"
)

const CurrentSchemaVersion = 1

var (
	ErrNotFound         = errors.New("record not found")
	ErrForbidden        = errors.New("forbidden")
	ErrInvalidInput     = errors.New("invalid input")
	ErrConnectorOffline = errors.New("local data connector is offline")
	ErrStoreLocked      = errors.New("local data store is locked by another writer")
	ErrStaleGeneration  = errors.New("stale writer generation")
	ErrDecryptFailed    = errors.New("failed to decrypt local data store (wrong key or corrupted file)")
	ErrReviewRequired   = errors.New("storage mode change requires explicit user confirmation")
	ErrVersionConflict  = errors.New("credential version conflict; reload and retry")
)

type AttachmentRef struct {
	FileID      string `json:"file_id"`
	ConnectorID string `json:"connector_id"`
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
}

type ToolCallRecord struct {
	CallID      string `json:"call_id"`
	ArtifactID  string `json:"artifact_id,omitempty"`
	UIFormat    string `json:"ui_format,omitempty"`
	ServerID    string `json:"server_id"`
	ToolName    string `json:"tool_name"`
	ConnectorID string `json:"connector_id"`
	Status      string `json:"status"`
	Summary     string `json:"summary,omitempty"`
	DurationMS  int64  `json:"duration_ms,omitempty"`
	Error       string `json:"error,omitempty"`
}

// ActivityEvent is the bounded, metadata-only lifecycle record for a chat turn.
// ActivitySeq orders events within the turn; SSE seq remains the transport cursor.
type ActivityEvent struct {
	Version     int            `json:"version"`
	EventID     string         `json:"event_id"`
	TurnID      string         `json:"turn_id"`
	ActivitySeq int            `json:"activity_seq"`
	Timestamp   time.Time      `json:"timestamp"`
	OperationID string         `json:"operation_id"`
	ParentID    string         `json:"parent_id,omitempty"`
	Source      string         `json:"source"`
	Kind        string         `json:"kind"`
	State       string         `json:"state"`
	Payload     map[string]any `json:"payload,omitempty"`
}

// ReliabilityPersistencePolicy controls how much reliability/evidence detail
// is persisted with a saved assistant message. By default (StoreContent=false),
// only minimal metadata is persisted; bounded content is stored only under an
// explicit retention policy.
type ReliabilityPersistencePolicy struct {
	StoreContent bool `json:"store_content"`
}

// EvidenceMetadata is the datastore-persisted summary of a single per-turn
// evidence entry. Content is omitted unless explicitly enabled by retention policy.
type EvidenceMetadata struct {
	ID                string    `json:"id"`
	Alias             string    `json:"alias,omitempty"`
	Kind              string    `json:"kind"`
	Origin            string    `json:"origin,omitempty"`
	GeneratorVisible  *bool     `json:"generator_visible,omitempty"`
	SourceURI         string    `json:"source_uri,omitempty"`
	SourcePath        string    `json:"source_path,omitempty"`
	Title             string    `json:"title,omitempty"`
	ToolCallID        string    `json:"tool_call_id,omitempty"`
	ContentHash       string    `json:"content_hash,omitempty"`
	ContentBytes      int       `json:"content_bytes,omitempty"`
	ModelVisibleBytes int       `json:"model_visible_bytes,omitempty"`
	Truncated         bool      `json:"truncated,omitempty"`
	ModelTruncated    bool      `json:"model_truncated,omitempty"`
	RetrievedAt       time.Time `json:"retrieved_at,omitempty"`
	Content           string    `json:"content,omitempty"`
}

// ReliabilityRecord stores per-turn reliability metadata within the conversation's
// selected hosted or local datastore boundary.
type ReliabilityRecord struct {
	PolicyVersion         string                               `json:"policy_version"`
	Mode                  string                               `json:"mode"`
	Profile               string                               `json:"profile,omitempty"`
	Delivery              string                               `json:"delivery,omitempty"`
	Outcome               string                               `json:"outcome,omitempty"`
	FailureAction         string                               `json:"failure_action,omitempty"`
	BudgetExceeded        bool                                 `json:"budget_exceeded,omitempty"`
	CheckedScope          []string                             `json:"checked_scope,omitempty"`
	UncheckedScope        []string                             `json:"unchecked_scope,omitempty"`
	Evidence              []EvidenceMetadata                   `json:"evidence,omitempty"`
	FailedToolCalls       int                                  `json:"failed_tool_calls,omitempty"`
	ClaimCount            int                                  `json:"claim_count,omitempty"`
	IssueCount            int                                  `json:"issue_count,omitempty"`
	DurationMS            int64                                `json:"duration_ms,omitempty"`
	ErrorCode             string                               `json:"error_code,omitempty"`
	PlannedChecks         []string                             `json:"planned_checks,omitempty"`
	ExecutedChecks        []string                             `json:"executed_checks,omitempty"`
	SkippedChecks         []string                             `json:"skipped_checks,omitempty"`
	ExtractedClaims       *int                                 `json:"extracted_claims,omitempty"`
	ActionClaims          *int                                 `json:"action_claims,omitempty"`
	ToolReceipts          *int                                 `json:"tool_receipts,omitempty"`
	CheckedClaims         *int                                 `json:"checked_claims,omitempty"`
	OmittedClaims         *int                                 `json:"omitted_claims,omitempty"`
	VisibleEvidence       *int                                 `json:"visible_evidence,omitempty"`
	SupportedClaims       *int                                 `json:"supported_claims,omitempty"`
	ContradictedClaims    *int                                 `json:"contradicted_claims,omitempty"`
	UnsupportedClaims     *int                                 `json:"unsupported_claims,omitempty"`
	UnknownClaims         *int                                 `json:"unknown_claims,omitempty"`
	VerifierModel         string                               `json:"verifier_model,omitempty"`
	SemanticIndependent   *bool                                `json:"semantic_independent,omitempty"`
	ModelCalls            *int                                 `json:"model_calls,omitempty"`
	Repairs               *int                                 `json:"repairs,omitempty"`
	Retrieval             *reliability.RetrievalSummary        `json:"retrieval,omitempty"`
	ToolAvailability      *reliability.ToolAvailabilitySummary `json:"tool_availability,omitempty"`
	SubstantiveEvaluation *bool                                `json:"substantive_evaluation,omitempty"`
	NoEvidenceReason      string                               `json:"no_evidence_reason,omitempty"`
	SourceFidelityOnly    bool                                 `json:"source_fidelity_only,omitempty"`
	EvaluatedClaims       *int                                 `json:"evaluated_claims,omitempty"`
	AmbiguousClaims       *int                                 `json:"ambiguous_claims,omitempty"`
	UnverifiableClaims    *int                                 `json:"unverifiable_claims,omitempty"`
	RecordedAt            time.Time                            `json:"recorded_at,omitempty"`
}

type TurnUsage struct {
	PromptTokens    int64 `json:"prompt_tokens,omitempty"`
	EvalCount       int64 `json:"eval_count,omitempty"`
	EvalDurationNS  int64 `json:"eval_duration_ns,omitempty"`
	LoadDurationNS  int64 `json:"load_duration_ns,omitempty"`
	TotalDurationNS int64 `json:"total_duration_ns,omitempty"`
}

// TokensPerSecond returns the truthful completed-turn generation speed in
// tokens/sec, or (0, false) when duration/count is missing or non-positive.
func (u *TurnUsage) TokensPerSecond() (float64, bool) {
	if u == nil || u.EvalCount <= 0 || u.EvalDurationNS <= 0 {
		return 0, false
	}
	return float64(u.EvalCount) / float64(u.EvalDurationNS) * 1e9, true
}

type Conversation struct {
	ID                       string             `json:"id"`
	ProjectID                string             `json:"project_id"`
	OwnerUserID              string             `json:"owner_user_id"`
	Title                    string             `json:"title"`
	PreferredModel           string             `json:"preferred_model,omitempty"`
	PreferredConnectorID     string             `json:"preferred_connector_id,omitempty"`
	AutoCompact              bool               `json:"auto_compact"`
	CompactionPolicy         *compaction.Policy `json:"compaction_policy,omitempty"`
	ToolBudgetPolicy         *ToolBudgetConfig  `json:"tool_budget_policy,omitempty"`
	InstructionOverride      *string            `json:"instruction_override,omitempty"`
	InstructionsDisabled     bool               `json:"instructions_disabled,omitempty"`
	OptInPrivateInstructions bool               `json:"opt_in_private_instructions,omitempty"`
	ArchivedAt               *time.Time         `json:"archived_at,omitempty"`
	LastActivityAt           time.Time          `json:"last_activity_at"`
	CreatedAt                time.Time          `json:"created_at"`
	UpdatedAt                time.Time          `json:"updated_at"`
}

type ToolExecutionLimits struct {
	MaxRounds         int   `json:"max_rounds"`
	MaxCalls          int   `json:"max_calls"`
	MaxParallelCalls  int   `json:"max_parallel_calls"`
	MaxInlineTokens   int   `json:"max_inline_tokens"`
	MaxTransportBytes int64 `json:"max_transport_bytes"`
}

type ToolBudgetConfig struct {
	Mode   string               `json:"mode,omitempty"`
	Limits *ToolExecutionLimits `json:"limits,omitempty"`
}

type ToolExecutionStats struct {
	Limits             ToolExecutionLimits `json:"limits"`
	Rounds             int                 `json:"rounds"`
	Calls              int                 `json:"calls"`
	ParallelCalls      int                 `json:"parallel_calls"`
	FailedCalls        int                 `json:"failed_calls"`
	RetrievedBytes     int64               `json:"retrieved_bytes"`
	InlineTokens       int                 `json:"inline_tokens"`
	DurationMS         int64               `json:"duration_ms"`
	ContextUsedTokens  int                 `json:"context_used_tokens"`
	ContextLimitTokens int                 `json:"context_limit_tokens"`
	Exhausted          bool                `json:"exhausted"`
	ToolSearch         *ToolSearchStats    `json:"tool_search,omitempty"`
}

// ToolSearchStats records discovery effectiveness without storing search text.
type ToolSearchStats struct {
	Searches      int                   `json:"searches"`
	Misses        int                   `json:"misses"`
	SelectedCount int                   `json:"selected_count"`
	Selections    []ToolSearchSelection `json:"selections,omitempty"`
}

type ToolSearchSelection struct {
	Alias   string `json:"alias"`
	Outcome string `json:"outcome"`
}

type Message struct {
	ID                    string              `json:"id"`
	ConversationID        string              `json:"conversation_id"`
	ProjectID             string              `json:"project_id"`
	TurnID                string              `json:"turn_id"`
	Role                  string              `json:"role"`
	Content               string              `json:"content"`
	WidgetBlocks          []WidgetBlock       `json:"widget_blocks,omitempty"`
	ComposedUI            []ComposedUIBlock   `json:"composed_ui,omitempty"`
	PluginSuggestions     []json.RawMessage   `json:"plugin_suggestions,omitempty"`
	PluginDrafts          []json.RawMessage   `json:"plugin_drafts,omitempty"`
	Attachments           []AttachmentRef     `json:"attachments,omitempty"`
	Model                 string              `json:"model,omitempty"`
	ConnectorID           string              `json:"connector_id,omitempty"`
	InstructionRevisionID string              `json:"instruction_revision_id,omitempty"`
	ToolCalls             []ToolCallRecord    `json:"tool_calls,omitempty"`
	ActivityEvents        []ActivityEvent     `json:"activity_events,omitempty"`
	ToolExecution         *ToolExecutionStats `json:"tool_execution,omitempty"`
	Usage                 *TurnUsage          `json:"usage,omitempty"`
	Reliability           *ReliabilityRecord  `json:"reliability,omitempty"`
	Interrupted           bool                `json:"interrupted,omitempty"`
	InterruptReason       string              `json:"interrupt_reason,omitempty"`
	CreatedAt             time.Time           `json:"created_at"`
}

// WidgetBlock is a server-created display reference. Live samples are never stored.
type WidgetBlock struct {
	InstanceID    string                          `json:"instance_id"`
	Placement     string                          `json:"placement,omitempty"`
	PreferredSize string                          `json:"preferred_size,omitempty"`
	ConnectorID   string                          `json:"connector_id"`
	PluginID      string                          `json:"plugin_id"`
	WidgetID      string                          `json:"widget_id"`
	Revision      int                             `json:"revision"`
	Parameters    map[string]any                  `json:"parameters,omitempty"`
	Mode          string                          `json:"mode"`
	Label         string                          `json:"label"`
	Snapshot      map[string]WidgetSourceSnapshot `json:"snapshot,omitempty"`
}

// ComposedUIBlock is a bounded, server-validated chat layout. Interactive
// content is an authorized WidgetBlock; the model cannot supply executable UI.
type ComposedUIBlock struct {
	ID         string                `json:"id"`
	Title      string                `json:"title"`
	Components []ComposedUIComponent `json:"components"`
}

type ComposedUIComponent struct {
	Type   string       `json:"type"`
	Text   string       `json:"text,omitempty"`
	Label  string       `json:"label,omitempty"`
	Value  string       `json:"value,omitempty"`
	Widget *WidgetBlock `json:"widget,omitempty"`
}

type WidgetSourceSnapshot struct {
	Data      any       `json:"data"`
	Timestamp time.Time `json:"timestamp"`
}

type CompactionCheckpoint struct {
	ID                    string    `json:"id"`
	ConversationID        string    `json:"conversation_id"`
	ProjectID             string    `json:"project_id"`
	Version               int       `json:"version"`
	FormatVersion         int       `json:"format_version,omitempty"`
	Strategy              string    `json:"strategy,omitempty"`
	ParentCheckpointID    string    `json:"parent_checkpoint_id,omitempty"`
	SourceMessageIDs      []string  `json:"source_message_ids,omitempty"`
	RetainedSourceIDs     []string  `json:"retained_source_ids,omitempty"`
	RetrievedSourceIDs    []string  `json:"retrieved_source_ids,omitempty"`
	TokensBefore          int       `json:"tokens_before,omitempty"`
	TokensAfter           int       `json:"tokens_after,omitempty"`
	LatencyMS             int64     `json:"latency_ms,omitempty"`
	VerificationResult    string    `json:"verification_result,omitempty"`
	FallbackReason        string    `json:"fallback_reason,omitempty"`
	Summary               string    `json:"summary"`
	CoveredUntilMessageID string    `json:"covered_until_message_id"`
	Reason                string    `json:"reason"`
	Model                 string    `json:"model,omitempty"`
	ConnectorID           string    `json:"connector_id,omitempty"`
	PromptTokens          int64     `json:"prompt_tokens,omitempty"`
	EvalCount             int64     `json:"eval_count,omitempty"`
	CreatedAt             time.Time `json:"created_at"`
}

// CheckpointActivation keeps immutable snapshots while allowing rollback to an
// earlier active context view. Backends without this optional interface retain
// the legacy latest-version behavior.
type CheckpointActivation interface {
	GetActiveCheckpoint(ctx context.Context, projectID, convID string) (*CompactionCheckpoint, error)
	ActivateCheckpoint(ctx context.Context, projectID, convID, checkpointID string) (CompactionCheckpoint, error)
}

// ToolOutputArtifact preserves the original bytes of a large tool response.
// The compact prompt contains only this scoped reference and an execution receipt.
type ToolOutputArtifact struct {
	ID             string          `json:"id"`
	ProjectID      string          `json:"project_id"`
	ConversationID string          `json:"conversation_id"`
	CallID         string          `json:"call_id"`
	ConnectorID    string          `json:"connector_id,omitempty"`
	ServerID       string          `json:"server_id,omitempty"`
	ToolName       string          `json:"tool_name,omitempty"`
	Content        string          `json:"content"`
	OutputSchema   json.RawMessage `json:"output_schema,omitempty"`
	Status         string          `json:"status"`
	ExitCode       *int            `json:"exit_code,omitempty"`
	Error          string          `json:"error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	ExpiresAt      *time.Time      `json:"expires_at,omitempty"`
}

type ToolOutputArtifacts interface {
	SaveToolOutput(context.Context, ToolOutputArtifact) (ToolOutputArtifact, error)
	GetToolOutput(context.Context, string, string, string) (ToolOutputArtifact, error)
}

type InstructionRevision struct {
	RevisionID string    `json:"revision_id"`
	Background string    `json:"background,omitempty"`
	Tone       string    `json:"tone,omitempty"`
	Additional string    `json:"additional,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type UserInstructions struct {
	UserID     string                `json:"user_id"`
	RevisionID string                `json:"revision_id,omitempty"`
	Background string                `json:"background,omitempty"`
	Tone       string                `json:"tone,omitempty"`
	Additional string                `json:"additional,omitempty"`
	Enabled    bool                  `json:"enabled"`
	UpdatedAt  time.Time             `json:"updated_at"`
	History    []InstructionRevision `json:"history,omitempty"`
}

type MemoryRecord struct {
	ID                   string     `json:"id"`
	ProjectID            string     `json:"project_id"`
	OwnerUserID          string     `json:"owner_user_id"`
	Status               string     `json:"status"`             // candidate | confirmed | forgotten
	Category             string     `json:"category,omitempty"` // general | preference | fact | project | workflow
	Content              string     `json:"content"`
	Tags                 []string   `json:"tags,omitempty"`
	Embedding            []float32  `json:"-"`
	SourceConversationID string     `json:"source_conversation_id,omitempty"`
	SourceMessageID      string     `json:"source_message_id,omitempty"`
	RetainOnChatDelete   bool       `json:"retain_on_chat_delete,omitempty"`
	ConfirmedAt          *time.Time `json:"confirmed_at,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

type RetentionPolicy struct {
	UserID               string    `json:"user_id"`
	ChatRetentionDays    *int      `json:"chat_retention_days,omitempty"`
	MemoryRetentionDays  *int      `json:"memory_retention_days,omitempty"`
	MemoryOptIn          bool      `json:"memory_opt_in"`
	MemoryAutoConfirm    bool      `json:"memory_auto_confirm"`
	MemoryExtractorModel string    `json:"memory_extractor_model,omitempty"`
	MemoryEmbeddingModel string    `json:"memory_embedding_model,omitempty"`
	StatsOptIn           bool      `json:"stats_opt_in"`
	StatsOverviewWidget  bool      `json:"stats_overview_widget"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// UsageTurnEvent is a compact, privacy-preserving usage record written only
// when the user has opted into usage stats (RetentionPolicy.StatsOptIn == true).
// Events are folded into daily rollups inside the user's selected datastore.
type UsageTurnEvent struct {
	UserID             string           `json:"user_id"`
	ProjectID          string           `json:"project_id"`
	OccurredAt         time.Time        `json:"occurred_at"`
	Model              string           `json:"model,omitempty"`
	ConnectorID        string           `json:"connector_id,omitempty"`
	Interrupted        bool             `json:"interrupted,omitempty"`
	PromptTokens       int64            `json:"prompt_tokens,omitempty"`
	EvalTokens         int64            `json:"eval_tokens,omitempty"`
	EvalDurationNS     int64            `json:"eval_duration_ns,omitempty"`
	LoadDurationNS     int64            `json:"load_duration_ns,omitempty"`
	TotalDurationNS    int64            `json:"total_duration_ns,omitempty"`
	CompactionCount    int64            `json:"compaction_count,omitempty"`
	ReliabilityChecked bool             `json:"reliability_checked,omitempty"`
	ReliabilityRepairs int64            `json:"reliability_repairs,omitempty"`
	ReliabilityIssues  int64            `json:"reliability_issues,omitempty"`
	ToolCalls          []ToolCallRecord `json:"tool_calls,omitempty"`
}

type UsageModelRollup struct {
	UserID             string    `json:"user_id"`
	ProjectID          string    `json:"project_id"`
	BucketDay          string    `json:"bucket_day"` // YYYY-MM-DD (UTC)
	Model              string    `json:"model"`
	ConnectorID        string    `json:"connector_id"`
	Turns              int64     `json:"turns"`
	InterruptedTurns   int64     `json:"interrupted_turns"`
	PromptTokens       int64     `json:"prompt_tokens"`
	EvalTokens         int64     `json:"eval_tokens"`
	EvalDurationNS     int64     `json:"eval_duration_ns"`
	LoadDurationNS     int64     `json:"load_duration_ns"`
	TotalDurationNS    int64     `json:"total_duration_ns"`
	Compactions        int64     `json:"compactions"`
	ReliabilityChecked int64     `json:"reliability_checked"`
	ReliabilityRepairs int64     `json:"reliability_repairs"`
	ReliabilityIssues  int64     `json:"reliability_issues"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type UsageToolRollup struct {
	UserID          string    `json:"user_id"`
	ProjectID       string    `json:"project_id"`
	BucketDay       string    `json:"bucket_day"` // YYYY-MM-DD (UTC)
	ServerID        string    `json:"server_id"`
	ToolName        string    `json:"tool_name"`
	ConnectorID     string    `json:"connector_id"`
	CallCount       int64     `json:"call_count"`
	SuccessCount    int64     `json:"success_count"`
	FailureCount    int64     `json:"failure_count"`
	TotalDurationMS int64     `json:"total_duration_ms"`
	LastError       string    `json:"last_error,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type UsageStatsQuery struct {
	UserID    string `json:"user_id"`
	ProjectID string `json:"project_id,omitempty"` // empty = all projects for user
	FromDay   string `json:"from_day,omitempty"`   // YYYY-MM-DD inclusive
	ToDay     string `json:"to_day,omitempty"`     // YYYY-MM-DD inclusive
}

type UsageSummaryTotals struct {
	Turns              int64   `json:"turns"`
	InterruptedTurns   int64   `json:"interrupted_turns"`
	PromptTokens       int64   `json:"prompt_tokens"`
	EvalTokens         int64   `json:"eval_tokens"`
	TotalTokens        int64   `json:"total_tokens"`
	EvalDurationNS     int64   `json:"eval_duration_ns"`
	LoadDurationNS     int64   `json:"load_duration_ns"`
	TotalDurationNS    int64   `json:"total_duration_ns"`
	AvgTokensPerSecond float64 `json:"avg_tokens_per_second"`
	ToolCalls          int64   `json:"tool_calls"`
	ToolSuccesses      int64   `json:"tool_successes"`
	ToolFailures       int64   `json:"tool_failures"`
	Compactions        int64   `json:"compactions"`
	ReliabilityChecked int64   `json:"reliability_checked"`
	ReliabilityRepairs int64   `json:"reliability_repairs"`
	ReliabilityIssues  int64   `json:"reliability_issues"`
}

type UsageDailyPoint struct {
	Day             string `json:"day"`
	Turns           int64  `json:"turns"`
	PromptTokens    int64  `json:"prompt_tokens"`
	EvalTokens      int64  `json:"eval_tokens"`
	TotalTokens     int64  `json:"total_tokens"`
	TotalDurationNS int64  `json:"total_duration_ns"`
	ToolCalls       int64  `json:"tool_calls"`
	ToolFailures    int64  `json:"tool_failures"`
}

type UsageModelSummary struct {
	Model              string  `json:"model"`
	Turns              int64   `json:"turns"`
	InterruptedTurns   int64   `json:"interrupted_turns"`
	PromptTokens       int64   `json:"prompt_tokens"`
	EvalTokens         int64   `json:"eval_tokens"`
	TotalTokens        int64   `json:"total_tokens"`
	EvalDurationNS     int64   `json:"eval_duration_ns"`
	LoadDurationNS     int64   `json:"load_duration_ns"`
	TotalDurationNS    int64   `json:"total_duration_ns"`
	AvgTokensPerSecond float64 `json:"avg_tokens_per_second"`
}

type UsageDeviceSummary struct {
	ConnectorID        string  `json:"connector_id"`
	Turns              int64   `json:"turns"`
	TotalTokens        int64   `json:"total_tokens"`
	EvalDurationNS     int64   `json:"eval_duration_ns"`
	TotalDurationNS    int64   `json:"total_duration_ns"`
	AvgTokensPerSecond float64 `json:"avg_tokens_per_second"`
}

type UsageToolSummary struct {
	ServerID        string  `json:"server_id"`
	ToolName        string  `json:"tool_name"`
	CallCount       int64   `json:"call_count"`
	SuccessCount    int64   `json:"success_count"`
	FailureCount    int64   `json:"failure_count"`
	FailureRate     float64 `json:"failure_rate"`
	AvgDurationMS   float64 `json:"avg_duration_ms"`
	TotalDurationMS int64   `json:"total_duration_ms"`
	LastError       string  `json:"last_error,omitempty"`
}

type UsageStatsReport struct {
	Range       string               `json:"range,omitempty"`
	ProjectID   string               `json:"project_id,omitempty"`
	FromDay     string               `json:"from_day,omitempty"`
	ToDay       string               `json:"to_day,omitempty"`
	Totals      UsageSummaryTotals   `json:"totals"`
	Daily       []UsageDailyPoint    `json:"daily"`
	Models      []UsageModelSummary  `json:"models"`
	Tools       []UsageToolSummary   `json:"tools"`
	Devices     []UsageDeviceSummary `json:"devices"`
	GeneratedAt time.Time            `json:"generated_at"`
}

type SearchQuery struct {
	ProjectID   string     `json:"project_id"`
	Query       string     `json:"query"`
	Model       string     `json:"model,omitempty"`
	ConnectorID string     `json:"connector_id,omitempty"`
	From        *time.Time `json:"from,omitempty"`
	To          *time.Time `json:"to,omitempty"`
	Limit       int        `json:"limit,omitempty"`
	Offset      int        `json:"offset,omitempty"`
}

type SearchHit struct {
	ConversationID    string    `json:"conversation_id"`
	ConversationTitle string    `json:"conversation_title"`
	MessageID         string    `json:"message_id"`
	TurnID            string    `json:"turn_id"`
	ProjectID         string    `json:"project_id"`
	Snippet           string    `json:"snippet"`
	Model             string    `json:"model,omitempty"`
	ConnectorID       string    `json:"connector_id,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

type DeleteReport struct {
	DeletedConversations int       `json:"deleted_conversations"`
	DeletedMessages      int       `json:"deleted_messages"`
	DeletedCheckpoints   int       `json:"deleted_checkpoints"`
	DeletedMemories      int       `json:"deleted_memories"`
	CompletedAt          time.Time `json:"completed_at"`
}

// OAuthCredential stores a user's OAuth2 token bundle for a plugin or MCP
// server integration. Stored encrypted at rest in HostedStore (AES-256-GCM)
// or inside the user's local `lma data` store (LocalStore) when in local mode.
type OAuthCredential struct {
	UserID            string     `json:"user_id"`
	IntegrationKey    string     `json:"integration_key"` // logical key (e.g. provider or server_id)
	Provider          string     `json:"provider"`
	AccessToken       string     `json:"access_token"`
	RefreshToken      string     `json:"refresh_token,omitempty"`
	TokenType         string     `json:"token_type,omitempty"` // default "Bearer"
	Scopes            []string   `json:"scopes,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	AuthURL           string     `json:"auth_url,omitempty"`
	TokenURL          string     `json:"token_url,omitempty"`
	ClientID          string     `json:"client_id,omitempty"`
	ClientSecret      string     `json:"client_secret,omitempty"`
	ResourceURL       string     `json:"resource_url,omitempty"`
	AccountLabel      string     `json:"account_label,omitempty"`
	TrustedConnectors []string   `json:"trusted_connectors,omitempty"`
	Version           int64      `json:"version"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// PluginCredential is a non-OAuth secret. Secret and Username are only returned
// to the execution broker; browser APIs must use Summary. Scope fields are
// exact matches, with empty values denoting a user-wide default.
type PluginCredential struct {
	UserID            string    `json:"user_id"`
	Key               string    `json:"key"`
	Kind              string    `json:"kind"` // api_key | bearer | basic
	Secret            string    `json:"secret"`
	Username          string    `json:"username,omitempty"`
	AccountLabel      string    `json:"account_label,omitempty"`
	ProjectID         string    `json:"project_id,omitempty"`
	ConnectorID       string    `json:"connector_id,omitempty"`
	AllowedOrigin     string    `json:"allowed_origin,omitempty"`
	TrustedConnectors []string  `json:"trusted_connectors,omitempty"`
	Version           int64     `json:"version"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type PluginCredentialSummary struct {
	Key               string    `json:"key"`
	Kind              string    `json:"kind"`
	Username          string    `json:"username,omitempty"`
	AccountLabel      string    `json:"account_label,omitempty"`
	ProjectID         string    `json:"project_id,omitempty"`
	ConnectorID       string    `json:"connector_id,omitempty"`
	AllowedOrigin     string    `json:"allowed_origin,omitempty"`
	TrustedConnectors []string  `json:"trusted_connectors,omitempty"`
	Version           int64     `json:"version"`
	UpdatedAt         time.Time `json:"updated_at"`
}

func (c PluginCredential) Summary() PluginCredentialSummary {
	return PluginCredentialSummary{Key: c.Key, Kind: c.Kind, Username: c.Username, AccountLabel: c.AccountLabel,
		ProjectID: c.ProjectID, ConnectorID: c.ConnectorID, AllowedOrigin: c.AllowedOrigin,
		TrustedConnectors: append([]string(nil), c.TrustedConnectors...), Version: c.Version, UpdatedAt: c.UpdatedAt}
}

// OAuthCredentialSummary is a safe, redacted view of OAuthCredential that never
// exposes access_token, refresh_token, or client_secret.
type OAuthCredentialSummary struct {
	IntegrationKey    string     `json:"integration_key"`
	Provider          string     `json:"provider"`
	Scopes            []string   `json:"scopes,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	HasRefreshToken   bool       `json:"has_refresh_token"`
	AccountLabel      string     `json:"account_label,omitempty"`
	TrustedConnectors []string   `json:"trusted_connectors,omitempty"`
	Version           int64      `json:"version"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func (c OAuthCredential) Summary() OAuthCredentialSummary {
	return OAuthCredentialSummary{
		IntegrationKey:    c.IntegrationKey,
		Provider:          c.Provider,
		Scopes:            append([]string(nil), c.Scopes...),
		ExpiresAt:         c.ExpiresAt,
		HasRefreshToken:   c.RefreshToken != "",
		AccountLabel:      c.AccountLabel,
		TrustedConnectors: append([]string(nil), c.TrustedConnectors...),
		Version:           c.Version,
		UpdatedAt:         c.UpdatedAt,
	}
}

type ExportBundle struct {
	SchemaVersion       int                    `json:"schema_version"`
	ExportedAt          time.Time              `json:"exported_at"`
	Conversations       []Conversation         `json:"conversations"`
	Messages            []Message              `json:"messages"`
	Checkpoints         []CompactionCheckpoint `json:"checkpoints"`
	ToolOutputs         []ToolOutputArtifact   `json:"tool_outputs,omitempty"`
	ActiveCheckpointIDs map[string]string      `json:"active_checkpoint_ids,omitempty"`
	Instructions        *UserInstructions      `json:"instructions,omitempty"`
	Memories            []MemoryRecord         `json:"memories"`
	Retention           *RetentionPolicy       `json:"retention,omitempty"`
}

// Backend is the unified private data persistence contract implemented by
// HostedStore (MySQL), LocalStore (CLI-owned encrypted/plain file DB), and
// RemoteStore (API-to-connector tunnel client over StreamData).
type Backend interface {
	CreateConversation(ctx context.Context, conv Conversation) (Conversation, error)
	GetConversation(ctx context.Context, projectID, convID string) (Conversation, error)
	ListConversations(ctx context.Context, projectID string, includeArchived bool, limit, offset int) ([]Conversation, error)
	UpdateConversation(ctx context.Context, conv Conversation) (Conversation, error)
	DeleteConversation(ctx context.Context, projectID, convID string) (DeleteReport, error)

	AppendMessage(ctx context.Context, msg Message) (Message, error)
	ListMessages(ctx context.Context, projectID, convID string) ([]Message, error)
	TruncateMessagesFrom(ctx context.Context, projectID, convID, fromMessageID string) (int, error)
	SearchMessages(ctx context.Context, q SearchQuery) ([]SearchHit, error)
	Reindex(ctx context.Context, projectID string) error

	SaveCheckpoint(ctx context.Context, cp CompactionCheckpoint) (CompactionCheckpoint, error)
	ListCheckpoints(ctx context.Context, projectID, convID string) ([]CompactionCheckpoint, error)

	GetInstructions(ctx context.Context, userID string) (UserInstructions, error)
	SaveInstructions(ctx context.Context, inst UserInstructions) (UserInstructions, error)
	ClearInstructionsHistory(ctx context.Context, userID string) error

	UpsertMemory(ctx context.Context, mem MemoryRecord) (MemoryRecord, error)
	ListMemories(ctx context.Context, projectID string, status string) ([]MemoryRecord, error)
	SearchMemories(ctx context.Context, projectID, query string, limit int) ([]MemoryRecord, error)
	ForgetMemory(ctx context.Context, projectID, memoryID string) error

	GetRetentionPolicy(ctx context.Context, userID string) (RetentionPolicy, error)
	SaveRetentionPolicy(ctx context.Context, pol RetentionPolicy) (RetentionPolicy, error)
	ApplyRetention(ctx context.Context, userID, projectID string, now time.Time) (DeleteReport, error)
	BulkDeleteBefore(ctx context.Context, userID, projectID string, chatsBefore, memoriesBefore *time.Time) (DeleteReport, error)

	ExportAll(ctx context.Context, userID, projectID string) (ExportBundle, error)
	ImportBundle(ctx context.Context, userID string, bundle ExportBundle) error

	GetOAuthCredential(ctx context.Context, userID, integrationKey string) (OAuthCredential, error)
	ListOAuthCredentials(ctx context.Context, userID string) ([]OAuthCredential, error)
	UpsertOAuthCredential(ctx context.Context, cred OAuthCredential, expectedVersion int64) (OAuthCredential, error)
	DeleteOAuthCredential(ctx context.Context, userID, integrationKey string) error
	GetPluginCredential(ctx context.Context, userID, key, projectID, connectorID string) (PluginCredential, error)
	ListPluginCredentials(ctx context.Context, userID string) ([]PluginCredential, error)
	UpsertPluginCredential(ctx context.Context, cred PluginCredential, expectedVersion int64) (PluginCredential, error)
	DeletePluginCredential(ctx context.Context, userID, key, projectID, connectorID string) error

	RecordUsageTurn(ctx context.Context, ev UsageTurnEvent) error
	GetUsageStats(ctx context.Context, q UsageStatsQuery) (UsageStatsReport, error)
	ClearUsageStats(ctx context.Context, userID, projectID string) error
}

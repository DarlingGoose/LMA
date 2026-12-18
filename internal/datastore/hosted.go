package datastore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/google/uuid"
)

func encodeCompactionPolicy(policy *compaction.Policy) any {
	if policy == nil {
		return nil
	}
	raw, _ := json.Marshal(policy)
	return string(raw)
}

func encodeToolBudgetPolicy(policy *ToolBudgetConfig) any {
	if policy == nil {
		return nil
	}
	raw, _ := json.Marshal(policy)
	return string(raw)
}

type StorageMode string

const (
	ModeHosted StorageMode = "hosted"
	ModeLocal  StorageMode = "local"
)

type UserStoragePreference struct {
	UserID      string      `json:"user_id"`
	Mode        StorageMode `json:"mode"`
	ConnectorID string      `json:"connector_id,omitempty"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

// DeriveEncryptionKey derives a 32-byte AES-256-GCM key for encrypting hosted
// OAuth credentials at rest from a server secret.
func DeriveEncryptionKey(secret string) []byte {
	sum := sha256.Sum256([]byte("lma-hosted-oauth-cred-v1:" + secret))
	return sum[:]
}

// HostedStore implements Backend in shared MySQL/MariaDB for users/projects
// configured for hosted persistence, and stores only opaque storage-mode
// routing metadata for local-mode users (never their private content).
type HostedStore struct {
	DB            *sql.DB
	EncryptionKey []byte // 32-byte AES-256-GCM key for encrypting OAuth credentials at rest
}

func Migrate(ctx context.Context, db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS lma_user_storage_modes (
			user_id VARCHAR(36) PRIMARY KEY,
			mode VARCHAR(16) NOT NULL DEFAULT 'hosted',
			connector_id VARCHAR(36) NOT NULL DEFAULT '',
			updated_at DATETIME(6) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_chat_conversations (
			id CHAR(36) PRIMARY KEY,
			project_id CHAR(36) NOT NULL,
			owner_user_id VARCHAR(36) NOT NULL,
			title VARCHAR(255) NOT NULL,
			preferred_model VARCHAR(128) NOT NULL DEFAULT '',
			preferred_connector_id VARCHAR(36) NOT NULL DEFAULT '',
			auto_compact TINYINT(1) NOT NULL DEFAULT 1,
			compaction_policy_json MEDIUMTEXT NULL,
			tool_budget_policy_json MEDIUMTEXT NULL,
			instruction_override MEDIUMTEXT NULL,
			instructions_disabled TINYINT(1) NOT NULL DEFAULT 0,
			opt_in_private_instructions TINYINT(1) NOT NULL DEFAULT 0,
			archived_at DATETIME(6) NULL,
			last_activity_at DATETIME(6) NOT NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			INDEX (project_id, last_activity_at),
			INDEX (owner_user_id, last_activity_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_chat_messages (
			id CHAR(36) PRIMARY KEY,
			conversation_id CHAR(36) NOT NULL,
			project_id CHAR(36) NOT NULL,
			turn_id VARCHAR(64) NOT NULL,
			role VARCHAR(16) NOT NULL,
			content MEDIUMTEXT NOT NULL,
			attachments_json MEDIUMTEXT NULL,
			model VARCHAR(128) NOT NULL DEFAULT '',
			connector_id VARCHAR(36) NOT NULL DEFAULT '',
			instruction_revision_id VARCHAR(64) NOT NULL DEFAULT '',
			tool_calls_json MEDIUMTEXT NULL,
			activity_events_json MEDIUMTEXT NULL,
			tool_execution_json MEDIUMTEXT NULL,
			usage_json TEXT NULL,
			widget_blocks_json MEDIUMTEXT NULL,
			composed_ui_json MEDIUMTEXT NULL,
			plugin_suggestions_json MEDIUMTEXT NULL,
			plugin_drafts_json MEDIUMTEXT NULL,
			interrupted TINYINT(1) NOT NULL DEFAULT 0,
			interrupt_reason VARCHAR(255) NOT NULL DEFAULT '',
			created_at DATETIME(6) NOT NULL,
			UNIQUE KEY uniq_conv_turn_role (conversation_id, turn_id, role),
			INDEX (project_id, created_at),
			INDEX (conversation_id, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_chat_checkpoints (
			id CHAR(36) PRIMARY KEY,
			conversation_id CHAR(36) NOT NULL,
			project_id CHAR(36) NOT NULL,
			version INT NOT NULL,
			summary MEDIUMTEXT NOT NULL,
			covered_until_message_id CHAR(36) NOT NULL,
			reason VARCHAR(128) NOT NULL DEFAULT '',
			model VARCHAR(128) NOT NULL DEFAULT '',
			connector_id VARCHAR(36) NOT NULL DEFAULT '',
			prompt_tokens BIGINT NOT NULL DEFAULT 0,
			eval_count BIGINT NOT NULL DEFAULT 0,
			metadata_json MEDIUMTEXT NULL,
			created_at DATETIME(6) NOT NULL,
			UNIQUE KEY uniq_conv_covered (conversation_id, covered_until_message_id),
			INDEX (conversation_id, version)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_chat_tool_outputs (
			id CHAR(36) PRIMARY KEY,
			project_id CHAR(36) NOT NULL,
			conversation_id CHAR(36) NOT NULL,
			call_id VARCHAR(128) NOT NULL,
			connector_id VARCHAR(128) NOT NULL DEFAULT '',
			server_id VARCHAR(128) NOT NULL DEFAULT '',
			tool_name VARCHAR(128) NOT NULL DEFAULT '',
			content LONGTEXT NOT NULL,
			output_schema MEDIUMTEXT NULL,
			status VARCHAR(32) NOT NULL,
			exit_code INT NULL,
			error_text TEXT NOT NULL,
			created_at DATETIME(6) NOT NULL,
			expires_at DATETIME(6) NULL,
			INDEX (conversation_id, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_user_instructions (
			user_id VARCHAR(36) PRIMARY KEY,
			revision_id VARCHAR(64) NOT NULL DEFAULT '',
			background MEDIUMTEXT NOT NULL,
			tone MEDIUMTEXT NOT NULL,
			additional MEDIUMTEXT NOT NULL,
			enabled TINYINT(1) NOT NULL DEFAULT 0,
			history_json MEDIUMTEXT NULL,
			updated_at DATETIME(6) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_memories (
			id CHAR(36) PRIMARY KEY,
			project_id CHAR(36) NOT NULL,
			owner_user_id VARCHAR(36) NOT NULL,
			status VARCHAR(16) NOT NULL DEFAULT 'candidate',
			content MEDIUMTEXT NOT NULL,
			tags_json TEXT NULL,
			source_conversation_id VARCHAR(36) NOT NULL DEFAULT '',
			source_message_id VARCHAR(36) NOT NULL DEFAULT '',
			retain_on_chat_delete TINYINT(1) NOT NULL DEFAULT 0,
			confirmed_at DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			INDEX (project_id, status, updated_at),
			INDEX (source_conversation_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_retention_policies (
			user_id VARCHAR(36) PRIMARY KEY,
			chat_retention_days INT NULL,
			memory_retention_days INT NULL,
			memory_opt_in TINYINT(1) NOT NULL DEFAULT 0,
			memory_auto_confirm TINYINT(1) NOT NULL DEFAULT 0,
			memory_extractor_model VARCHAR(255) NOT NULL DEFAULT '',
			updated_at DATETIME(6) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`ALTER TABLE lma_retention_policies ADD COLUMN IF NOT EXISTS memory_auto_confirm TINYINT(1) NOT NULL DEFAULT 0`,
		`ALTER TABLE lma_retention_policies ADD COLUMN IF NOT EXISTS memory_extractor_model VARCHAR(255) NOT NULL DEFAULT ''`,
		`ALTER TABLE lma_retention_policies ADD COLUMN IF NOT EXISTS memory_embedding_model VARCHAR(255) NOT NULL DEFAULT ''`,
		`ALTER TABLE lma_retention_policies ADD COLUMN IF NOT EXISTS stats_opt_in TINYINT(1) NOT NULL DEFAULT 0`,
		`ALTER TABLE lma_retention_policies ADD COLUMN IF NOT EXISTS stats_overview_widget TINYINT(1) NOT NULL DEFAULT 1`,
		`ALTER TABLE lma_memories ADD COLUMN IF NOT EXISTS category VARCHAR(32) NOT NULL DEFAULT 'general'`,
		`ALTER TABLE lma_memories ADD COLUMN IF NOT EXISTS embedding_json LONGTEXT NULL`,
		`ALTER TABLE lma_chat_messages ADD COLUMN IF NOT EXISTS reliability_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_messages ADD COLUMN IF NOT EXISTS widget_blocks_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_messages ADD COLUMN IF NOT EXISTS composed_ui_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_messages ADD COLUMN IF NOT EXISTS plugin_suggestions_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_messages ADD COLUMN IF NOT EXISTS plugin_drafts_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_messages ADD COLUMN IF NOT EXISTS tool_execution_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_messages ADD COLUMN IF NOT EXISTS activity_events_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_conversations ADD COLUMN IF NOT EXISTS compaction_policy_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_conversations ADD COLUMN IF NOT EXISTS tool_budget_policy_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_checkpoints ADD COLUMN IF NOT EXISTS metadata_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_chat_tool_outputs ADD COLUMN IF NOT EXISTS connector_id VARCHAR(128) NOT NULL DEFAULT ''`,
		`ALTER TABLE lma_chat_tool_outputs ADD COLUMN IF NOT EXISTS server_id VARCHAR(128) NOT NULL DEFAULT ''`,
		`ALTER TABLE lma_chat_tool_outputs ADD COLUMN IF NOT EXISTS tool_name VARCHAR(128) NOT NULL DEFAULT ''`,
		`ALTER TABLE lma_chat_tool_outputs ADD COLUMN IF NOT EXISTS expires_at DATETIME(6) NULL`,
		`ALTER TABLE lma_chat_tool_outputs ADD COLUMN IF NOT EXISTS output_schema MEDIUMTEXT NULL`,
		`CREATE TABLE IF NOT EXISTS lma_chat_checkpoint_heads (
			conversation_id CHAR(36) PRIMARY KEY,
			project_id CHAR(36) NOT NULL,
			checkpoint_id CHAR(36) NOT NULL,
			updated_at DATETIME(6) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_user_oauth_credentials (
			user_id VARCHAR(36) NOT NULL,
			integration_key VARCHAR(128) NOT NULL,
			provider VARCHAR(128) NOT NULL DEFAULT '',
			payload_enc MEDIUMBLOB NOT NULL,
			version BIGINT NOT NULL DEFAULT 1,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id, integration_key),
			INDEX idx_oauth_cred_user (user_id, updated_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_plugin_credentials (
			user_id VARCHAR(36) NOT NULL,
			credential_key VARCHAR(128) NOT NULL,
			project_id VARCHAR(36) NOT NULL DEFAULT '',
			connector_id VARCHAR(128) NOT NULL DEFAULT '',
			payload_enc MEDIUMBLOB NOT NULL,
			version BIGINT NOT NULL DEFAULT 1,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id, credential_key, project_id, connector_id),
			INDEX idx_plugin_cred_user (user_id, updated_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_usage_model_rollups (
			user_id VARCHAR(36) NOT NULL,
			project_id VARCHAR(36) NOT NULL,
			bucket_day CHAR(10) NOT NULL,
			model VARCHAR(128) NOT NULL,
			connector_id VARCHAR(36) NOT NULL,
			turns BIGINT NOT NULL DEFAULT 0,
			interrupted_turns BIGINT NOT NULL DEFAULT 0,
			prompt_tokens BIGINT NOT NULL DEFAULT 0,
			eval_tokens BIGINT NOT NULL DEFAULT 0,
			eval_duration_ns BIGINT NOT NULL DEFAULT 0,
			load_duration_ns BIGINT NOT NULL DEFAULT 0,
			total_duration_ns BIGINT NOT NULL DEFAULT 0,
			compactions BIGINT NOT NULL DEFAULT 0,
			reliability_checked BIGINT NOT NULL DEFAULT 0,
			reliability_repairs BIGINT NOT NULL DEFAULT 0,
			reliability_issues BIGINT NOT NULL DEFAULT 0,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id, project_id, bucket_day, model, connector_id),
			INDEX idx_usage_model_user_day (user_id, bucket_day),
			INDEX idx_usage_model_user_proj_day (user_id, project_id, bucket_day)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_usage_tool_rollups (
			user_id VARCHAR(36) NOT NULL,
			project_id VARCHAR(36) NOT NULL,
			bucket_day CHAR(10) NOT NULL,
			server_id VARCHAR(128) NOT NULL,
			tool_name VARCHAR(128) NOT NULL,
			connector_id VARCHAR(36) NOT NULL,
			call_count BIGINT NOT NULL DEFAULT 0,
			success_count BIGINT NOT NULL DEFAULT 0,
			failure_count BIGINT NOT NULL DEFAULT 0,
			total_duration_ms BIGINT NOT NULL DEFAULT 0,
			last_error VARCHAR(255) NOT NULL DEFAULT '',
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id, project_id, bucket_day, server_id, tool_name, connector_id),
			INDEX idx_usage_tool_user_day (user_id, bucket_day),
			INDEX idx_usage_tool_user_proj_day (user_id, project_id, bucket_day)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate datastore schema: %w", err)
		}
	}
	return nil
}

func (s HostedStore) GetStoragePreference(ctx context.Context, userID string) (UserStoragePreference, error) {
	var p UserStoragePreference
	var modeStr string
	err := s.DB.QueryRowContext(ctx,
		`SELECT user_id, mode, connector_id, updated_at FROM lma_user_storage_modes WHERE user_id=?`,
		userID,
	).Scan(&p.UserID, &modeStr, &p.ConnectorID, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserStoragePreference{UserID: userID, Mode: ModeHosted}, nil
	}
	if err != nil {
		return UserStoragePreference{}, err
	}
	p.Mode = StorageMode(modeStr)
	return p, nil
}

func (s HostedStore) SetStoragePreference(ctx context.Context, userID string, mode StorageMode, connectorID string) (UserStoragePreference, error) {
	if mode != ModeHosted && mode != ModeLocal {
		return UserStoragePreference{}, ErrInvalidInput
	}
	if mode == ModeLocal && strings.TrimSpace(connectorID) == "" {
		return UserStoragePreference{}, fmt.Errorf("%w: connector_id is required for local storage mode", ErrInvalidInput)
	}
	if mode == ModeHosted {
		connectorID = ""
	}
	now := time.Now().UTC()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_user_storage_modes (user_id, mode, connector_id, updated_at)
		 VALUES (?,?,?,?)
		 ON DUPLICATE KEY UPDATE mode=VALUES(mode), connector_id=VALUES(connector_id), updated_at=VALUES(updated_at)`,
		userID, string(mode), strings.TrimSpace(connectorID), now,
	)
	if err != nil {
		return UserStoragePreference{}, err
	}
	return UserStoragePreference{
		UserID:      userID,
		Mode:        mode,
		ConnectorID: strings.TrimSpace(connectorID),
		UpdatedAt:   now,
	}, nil
}

// --- Backend implementation (Hosted MySQL) ---

func (s HostedStore) CreateConversation(ctx context.Context, conv Conversation) (Conversation, error) {
	if conv.ProjectID == "" || conv.OwnerUserID == "" {
		return Conversation{}, ErrInvalidInput
	}
	now := time.Now().UTC()
	if conv.ID == "" {
		conv.ID = uuid.NewString()
	}
	if strings.TrimSpace(conv.Title) == "" {
		conv.Title = "New chat"
	}
	conv.CreatedAt = now
	conv.UpdatedAt = now
	conv.LastActivityAt = now
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_chat_conversations (id, project_id, owner_user_id, title, preferred_model, preferred_connector_id, auto_compact, compaction_policy_json, tool_budget_policy_json, instruction_override, instructions_disabled, opt_in_private_instructions, archived_at, last_activity_at, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		conv.ID, conv.ProjectID, conv.OwnerUserID, conv.Title, conv.PreferredModel, conv.PreferredConnectorID,
		boolToInt(conv.AutoCompact), encodeCompactionPolicy(conv.CompactionPolicy), encodeToolBudgetPolicy(conv.ToolBudgetPolicy), conv.InstructionOverride, boolToInt(conv.InstructionsDisabled),
		boolToInt(conv.OptInPrivateInstructions), conv.ArchivedAt, conv.LastActivityAt, conv.CreatedAt, conv.UpdatedAt,
	)
	if err != nil {
		return Conversation{}, err
	}
	return conv, nil
}

func (s HostedStore) GetConversation(ctx context.Context, projectID, convID string) (Conversation, error) {
	q := `SELECT id, project_id, owner_user_id, title, preferred_model, preferred_connector_id, auto_compact, compaction_policy_json, tool_budget_policy_json, instruction_override, instructions_disabled, opt_in_private_instructions, archived_at, last_activity_at, created_at, updated_at
	      FROM lma_chat_conversations WHERE id=?`
	args := []any{convID}
	if projectID != "" {
		q += ` AND project_id=?`
		args = append(args, projectID)
	}
	row := s.DB.QueryRowContext(ctx, q, args...)
	return scanHostedConversation(row)
}

func (s HostedStore) ListConversations(ctx context.Context, projectID string, includeArchived bool, limit, offset int) ([]Conversation, error) {
	q := `SELECT id, project_id, owner_user_id, title, preferred_model, preferred_connector_id, auto_compact, compaction_policy_json, tool_budget_policy_json, instruction_override, instructions_disabled, opt_in_private_instructions, archived_at, last_activity_at, created_at, updated_at
	      FROM lma_chat_conversations WHERE project_id=?`
	if !includeArchived {
		q += ` AND archived_at IS NULL`
	}
	q += ` ORDER BY last_activity_at DESC`
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	q += fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
	rows, err := s.DB.QueryContext(ctx, q, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanHostedConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s HostedStore) UpdateConversation(ctx context.Context, conv Conversation) (Conversation, error) {
	now := time.Now().UTC()
	conv.UpdatedAt = now
	res, err := s.DB.ExecContext(ctx,
		`UPDATE lma_chat_conversations
		 SET title=?, preferred_model=?, preferred_connector_id=?, auto_compact=?, compaction_policy_json=?, tool_budget_policy_json=?, instruction_override=?, instructions_disabled=?, opt_in_private_instructions=?, archived_at=?, updated_at=?
		 WHERE id=? AND project_id=?`,
		conv.Title, conv.PreferredModel, conv.PreferredConnectorID, boolToInt(conv.AutoCompact), encodeCompactionPolicy(conv.CompactionPolicy), encodeToolBudgetPolicy(conv.ToolBudgetPolicy),
		conv.InstructionOverride, boolToInt(conv.InstructionsDisabled), boolToInt(conv.OptInPrivateInstructions),
		conv.ArchivedAt, now, conv.ID, conv.ProjectID,
	)
	if err != nil {
		return Conversation{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Conversation{}, ErrNotFound
	}
	return s.GetConversation(ctx, conv.ProjectID, conv.ID)
}

func (s HostedStore) DeleteConversation(ctx context.Context, projectID, convID string) (DeleteReport, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return DeleteReport{}, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `DELETE FROM lma_chat_conversations WHERE id=? AND project_id=?`, convID, projectID)
	if err != nil {
		return DeleteReport{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return DeleteReport{}, ErrNotFound
	}
	mRes, err := tx.ExecContext(ctx, `DELETE FROM lma_chat_messages WHERE conversation_id=?`, convID)
	if err != nil {
		return DeleteReport{}, err
	}
	cpRes, err := tx.ExecContext(ctx, `DELETE FROM lma_chat_checkpoints WHERE conversation_id=?`, convID)
	if err != nil {
		return DeleteReport{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM lma_chat_checkpoint_heads WHERE conversation_id=?`, convID); err != nil {
		return DeleteReport{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM lma_chat_tool_outputs WHERE conversation_id=?`, convID); err != nil {
		return DeleteReport{}, err
	}
	memRes, err := tx.ExecContext(ctx, `DELETE FROM lma_memories WHERE source_conversation_id=? AND retain_on_chat_delete=0`, convID)
	if err != nil {
		return DeleteReport{}, err
	}
	if err := tx.Commit(); err != nil {
		return DeleteReport{}, err
	}
	mN, _ := mRes.RowsAffected()
	cpN, _ := cpRes.RowsAffected()
	memN, _ := memRes.RowsAffected()
	return DeleteReport{
		DeletedConversations: 1,
		DeletedMessages:      int(mN),
		DeletedCheckpoints:   int(cpN),
		DeletedMemories:      int(memN),
		CompletedAt:          time.Now().UTC(),
	}, nil
}

func (s HostedStore) AppendMessage(ctx context.Context, msg Message) (Message, error) {
	if msg.ConversationID == "" || msg.ProjectID == "" || msg.Role == "" {
		return Message{}, ErrInvalidInput
	}
	if msg.ID == "" {
		msg.ID = uuid.NewString()
	}
	if msg.TurnID == "" {
		msg.TurnID = uuid.NewString()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	attJSON := marshalNullable(msg.Attachments)
	tcJSON := marshalNullable(msg.ToolCalls)
	activityJSON := marshalNullable(msg.ActivityEvents)
	toolExecutionJSON := marshalNullable(msg.ToolExecution)
	usageJSON := marshalNullable(msg.Usage)
	relJSON := marshalNullable(msg.Reliability)
	widgetJSON := marshalNullable(msg.WidgetBlocks)
	composedJSON := marshalNullable(msg.ComposedUI)
	suggestionsJSON := marshalNullable(msg.PluginSuggestions)
	draftsJSON := marshalNullable(msg.PluginDrafts)

	_, err := s.DB.ExecContext(ctx,
		`INSERT IGNORE INTO lma_chat_messages (id, conversation_id, project_id, turn_id, role, content, attachments_json, model, connector_id, instruction_revision_id, tool_calls_json, activity_events_json, tool_execution_json, usage_json, reliability_json, widget_blocks_json, composed_ui_json, plugin_suggestions_json, plugin_drafts_json, interrupted, interrupt_reason, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		msg.ID, msg.ConversationID, msg.ProjectID, msg.TurnID, msg.Role, msg.Content,
		attJSON, msg.Model, msg.ConnectorID, msg.InstructionRevisionID, tcJSON, activityJSON, toolExecutionJSON, usageJSON, relJSON, widgetJSON, composedJSON, suggestionsJSON, draftsJSON,
		boolToInt(msg.Interrupted), msg.InterruptReason, msg.CreatedAt,
	)
	if err != nil {
		return Message{}, err
	}
	_, _ = s.DB.ExecContext(ctx,
		`UPDATE lma_chat_conversations SET last_activity_at=?, updated_at=? WHERE id=?`,
		msg.CreatedAt, msg.CreatedAt, msg.ConversationID,
	)
	row := s.DB.QueryRowContext(ctx,
		`SELECT id, conversation_id, project_id, turn_id, role, content, attachments_json, model, connector_id, instruction_revision_id, tool_calls_json, activity_events_json, tool_execution_json, usage_json, reliability_json, widget_blocks_json, composed_ui_json, plugin_suggestions_json, plugin_drafts_json, interrupted, interrupt_reason, created_at
		 FROM lma_chat_messages WHERE conversation_id=? AND turn_id=? AND role=?`,
		msg.ConversationID, msg.TurnID, msg.Role,
	)
	return scanHostedMessage(row)
}

func (s HostedStore) ListMessages(ctx context.Context, projectID, convID string) ([]Message, error) {
	if _, err := s.GetConversation(ctx, projectID, convID); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, conversation_id, project_id, turn_id, role, content, attachments_json, model, connector_id, instruction_revision_id, tool_calls_json, activity_events_json, tool_execution_json, usage_json, reliability_json, widget_blocks_json, composed_ui_json, plugin_suggestions_json, plugin_drafts_json, interrupted, interrupt_reason, created_at
		 FROM lma_chat_messages WHERE conversation_id=? ORDER BY created_at ASC`,
		convID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanHostedMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s HostedStore) TruncateMessagesFrom(ctx context.Context, projectID, convID, fromMessageID string) (int, error) {
	if _, err := s.GetConversation(ctx, projectID, convID); err != nil {
		return 0, err
	}
	target := strings.TrimSpace(fromMessageID)
	if target == "" {
		return 0, nil
	}
	turnCandidate := strings.TrimPrefix(strings.TrimPrefix(target, "u-"), "a-")
	var pivotAt time.Time
	err := s.DB.QueryRowContext(ctx,
		`SELECT created_at FROM lma_chat_messages WHERE conversation_id=? AND (id=? OR turn_id=?) ORDER BY created_at ASC LIMIT 1`,
		convID, target, turnCandidate,
	).Scan(&pivotAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	res, err := s.DB.ExecContext(ctx,
		`DELETE FROM lma_chat_messages WHERE conversation_id=? AND created_at >= ?`,
		convID, pivotAt,
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s HostedStore) SearchMessages(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
	term := strings.TrimSpace(q.Query)
	if term == "" {
		return []SearchHit{}, nil
	}
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(term, "%", "\\%"), "_", "\\_") + "%"
	sqlQ := `SELECT m.conversation_id, c.title, m.id, m.turn_id, m.project_id, m.content, m.model, m.connector_id, m.created_at
	         FROM lma_chat_messages m
	         JOIN lma_chat_conversations c ON c.id = m.conversation_id
	         WHERE m.project_id=? AND (m.content LIKE ? OR c.title LIKE ?)`
	args := []any{q.ProjectID, like, like}
	if q.Model != "" {
		sqlQ += ` AND m.model=?`
		args = append(args, q.Model)
	}
	if q.ConnectorID != "" {
		sqlQ += ` AND m.connector_id=?`
		args = append(args, q.ConnectorID)
	}
	if q.From != nil {
		sqlQ += ` AND m.created_at >= ?`
		args = append(args, *q.From)
	}
	if q.To != nil {
		sqlQ += ` AND m.created_at <= ?`
		args = append(args, *q.To)
	}
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	sqlQ += fmt.Sprintf(" ORDER BY m.created_at DESC LIMIT %d OFFSET %d", limit, offset)
	rows, err := s.DB.QueryContext(ctx, sqlQ, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []SearchHit
	for rows.Next() {
		var h SearchHit
		var content string
		if err := rows.Scan(&h.ConversationID, &h.ConversationTitle, &h.MessageID, &h.TurnID, &h.ProjectID, &content, &h.Model, &h.ConnectorID, &h.CreatedAt); err != nil {
			return nil, err
		}
		h.Snippet = makeSnippet(content, term)
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

func (s HostedStore) Reindex(_ context.Context, _ string) error {
	return nil
}

func (s HostedStore) SaveCheckpoint(ctx context.Context, cp CompactionCheckpoint) (CompactionCheckpoint, error) {
	if cp.ConversationID == "" || cp.ProjectID == "" {
		return CompactionCheckpoint{}, ErrInvalidInput
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CompactionCheckpoint{}, err
	}
	defer tx.Rollback()
	var lockedID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM lma_chat_conversations WHERE id=? AND project_id=? FOR UPDATE`, cp.ConversationID, cp.ProjectID).Scan(&lockedID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return CompactionCheckpoint{}, ErrNotFound
		}
		return CompactionCheckpoint{}, err
	}
	// The conversation row serializes version assignment across API pods. A
	// duplicate covered boundary returns its existing immutable snapshot.
	row := tx.QueryRowContext(ctx, `SELECT id, conversation_id, project_id, version, summary, covered_until_message_id, reason, model, connector_id, prompt_tokens, eval_count, metadata_json, created_at FROM lma_chat_checkpoints WHERE conversation_id=? AND covered_until_message_id=?`, cp.ConversationID, cp.CoveredUntilMessageID)
	if existing, lookupErr := scanHostedCheckpoint(row); lookupErr == nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO lma_chat_checkpoint_heads (conversation_id, project_id, checkpoint_id, updated_at) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE checkpoint_id=VALUES(checkpoint_id), updated_at=VALUES(updated_at)`, cp.ConversationID, cp.ProjectID, existing.ID, time.Now().UTC()); err != nil {
			return CompactionCheckpoint{}, err
		}
		return existing, tx.Commit()
	} else if !errors.Is(lookupErr, ErrNotFound) {
		return CompactionCheckpoint{}, lookupErr
	}
	if cp.ID == "" {
		cp.ID = uuid.NewString()
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now().UTC()
	}
	if cp.FormatVersion == 0 {
		cp.FormatVersion = 1
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM lma_chat_checkpoints WHERE conversation_id=?`, cp.ConversationID).Scan(&cp.Version); err != nil {
		return CompactionCheckpoint{}, err
	}
	metadata, err := json.Marshal(checkpointMetadata{FormatVersion: cp.FormatVersion, Strategy: cp.Strategy, ParentCheckpointID: cp.ParentCheckpointID, SourceMessageIDs: cp.SourceMessageIDs, RetainedSourceIDs: cp.RetainedSourceIDs, RetrievedSourceIDs: cp.RetrievedSourceIDs, TokensBefore: cp.TokensBefore, TokensAfter: cp.TokensAfter, LatencyMS: cp.LatencyMS, VerificationResult: cp.VerificationResult, FallbackReason: cp.FallbackReason})
	if err != nil {
		return CompactionCheckpoint{}, err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO lma_chat_checkpoints (id, conversation_id, project_id, version, summary, covered_until_message_id, reason, model, connector_id, prompt_tokens, eval_count, metadata_json, created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		cp.ID, cp.ConversationID, cp.ProjectID, cp.Version, cp.Summary, cp.CoveredUntilMessageID, cp.Reason, cp.Model, cp.ConnectorID, cp.PromptTokens, cp.EvalCount, string(metadata), cp.CreatedAt)
	if err != nil {
		return CompactionCheckpoint{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO lma_chat_checkpoint_heads (conversation_id, project_id, checkpoint_id, updated_at) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE checkpoint_id=VALUES(checkpoint_id), updated_at=VALUES(updated_at)`, cp.ConversationID, cp.ProjectID, cp.ID, cp.CreatedAt)
	if err != nil {
		return CompactionCheckpoint{}, err
	}
	if err := tx.Commit(); err != nil {
		return CompactionCheckpoint{}, err
	}
	return cp, nil
}

func (s HostedStore) ListCheckpoints(ctx context.Context, projectID, convID string) ([]CompactionCheckpoint, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, conversation_id, project_id, version, summary, covered_until_message_id, reason, model, connector_id, prompt_tokens, eval_count, metadata_json, created_at
		 FROM lma_chat_checkpoints WHERE conversation_id=? AND project_id=? ORDER BY version ASC`,
		convID, projectID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CompactionCheckpoint
	for rows.Next() {
		cp, err := scanHostedCheckpoint(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}

func (s HostedStore) GetActiveCheckpoint(ctx context.Context, projectID, convID string) (*CompactionCheckpoint, error) {
	var checkpointID string
	err := s.DB.QueryRowContext(ctx, `SELECT checkpoint_id FROM lma_chat_checkpoint_heads WHERE conversation_id=? AND project_id=?`, convID, projectID).Scan(&checkpointID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if checkpointID != "" {
		cp, err := scanHostedCheckpoint(s.DB.QueryRowContext(ctx, `SELECT id, conversation_id, project_id, version, summary, covered_until_message_id, reason, model, connector_id, prompt_tokens, eval_count, metadata_json, created_at FROM lma_chat_checkpoints WHERE id=? AND conversation_id=? AND project_id=?`, checkpointID, convID, projectID))
		if err != nil {
			return nil, err
		}
		return &cp, nil
	}
	cps, err := s.ListCheckpoints(ctx, projectID, convID)
	if err != nil || len(cps) == 0 {
		return nil, err
	}
	cp := cps[len(cps)-1]
	return &cp, nil
}

func (s HostedStore) SaveToolOutput(ctx context.Context, output ToolOutputArtifact) (ToolOutputArtifact, error) {
	if output.ProjectID == "" || output.ConversationID == "" || output.CallID == "" {
		return ToolOutputArtifact{}, ErrInvalidInput
	}
	if _, err := s.GetConversation(ctx, output.ProjectID, output.ConversationID); err != nil {
		return ToolOutputArtifact{}, err
	}
	if output.ID == "" {
		output.ID = uuid.NewString()
	}
	if output.CreatedAt.IsZero() {
		output.CreatedAt = time.Now().UTC()
	}
	if output.ExpiresAt != nil && !output.ExpiresAt.After(output.CreatedAt) {
		return ToolOutputArtifact{}, ErrInvalidInput
	}
	if len(output.OutputSchema) > 65536 || (len(output.OutputSchema) > 0 && !json.Valid(output.OutputSchema)) {
		return ToolOutputArtifact{}, ErrInvalidInput
	}
	var exit any
	if output.ExitCode != nil {
		exit = *output.ExitCode
	}
	var schema any
	if len(output.OutputSchema) > 0 {
		schema = string(output.OutputSchema)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO lma_chat_tool_outputs (id, project_id, conversation_id, call_id, connector_id, server_id, tool_name, content, output_schema, status, exit_code, error_text, created_at, expires_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, output.ID, output.ProjectID, output.ConversationID, output.CallID, output.ConnectorID, output.ServerID, output.ToolName, output.Content, schema, output.Status, exit, output.Error, output.CreatedAt, output.ExpiresAt)
	if err != nil {
		return ToolOutputArtifact{}, err
	}
	return output, nil
}

func (s HostedStore) GetToolOutput(ctx context.Context, projectID, convID, artifactID string) (ToolOutputArtifact, error) {
	var out ToolOutputArtifact
	var exit sql.NullInt64
	var expires sql.NullTime
	var schema sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT id, project_id, conversation_id, call_id, connector_id, server_id, tool_name, content, output_schema, status, exit_code, error_text, created_at, expires_at FROM lma_chat_tool_outputs WHERE id=? AND project_id=? AND conversation_id=? AND (expires_at IS NULL OR expires_at>?)`, artifactID, projectID, convID, time.Now().UTC()).Scan(&out.ID, &out.ProjectID, &out.ConversationID, &out.CallID, &out.ConnectorID, &out.ServerID, &out.ToolName, &out.Content, &schema, &out.Status, &exit, &out.Error, &out.CreatedAt, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return ToolOutputArtifact{}, ErrNotFound
	}
	if err != nil {
		return ToolOutputArtifact{}, err
	}
	if exit.Valid {
		code := int(exit.Int64)
		out.ExitCode = &code
	}
	if expires.Valid {
		out.ExpiresAt = &expires.Time
	}
	if schema.Valid {
		out.OutputSchema = json.RawMessage(schema.String)
	}
	return out, nil
}

func (s HostedStore) ActivateCheckpoint(ctx context.Context, projectID, convID, checkpointID string) (CompactionCheckpoint, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CompactionCheckpoint{}, err
	}
	defer tx.Rollback()
	var locked string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM lma_chat_conversations WHERE id=? AND project_id=? FOR UPDATE`, convID, projectID).Scan(&locked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return CompactionCheckpoint{}, ErrNotFound
		}
		return CompactionCheckpoint{}, err
	}
	cp, err := scanHostedCheckpoint(tx.QueryRowContext(ctx, `SELECT id, conversation_id, project_id, version, summary, covered_until_message_id, reason, model, connector_id, prompt_tokens, eval_count, metadata_json, created_at FROM lma_chat_checkpoints WHERE id=? AND conversation_id=? AND project_id=?`, checkpointID, convID, projectID))
	if err != nil {
		return CompactionCheckpoint{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO lma_chat_checkpoint_heads (conversation_id, project_id, checkpoint_id, updated_at) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE checkpoint_id=VALUES(checkpoint_id), updated_at=VALUES(updated_at)`, convID, projectID, checkpointID, time.Now().UTC())
	if err != nil {
		return CompactionCheckpoint{}, err
	}
	if err := tx.Commit(); err != nil {
		return CompactionCheckpoint{}, err
	}
	return cp, nil
}

func (s HostedStore) GetInstructions(ctx context.Context, userID string) (UserInstructions, error) {
	var inst UserInstructions
	var enabled int
	var histJSON sql.NullString
	err := s.DB.QueryRowContext(ctx,
		`SELECT user_id, revision_id, background, tone, additional, enabled, history_json, updated_at
		 FROM lma_user_instructions WHERE user_id=?`,
		userID,
	).Scan(&inst.UserID, &inst.RevisionID, &inst.Background, &inst.Tone, &inst.Additional, &enabled, &histJSON, &inst.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserInstructions{UserID: userID}, nil
	}
	if err != nil {
		return UserInstructions{}, err
	}
	inst.Enabled = enabled != 0
	if histJSON.Valid && histJSON.String != "" {
		_ = json.Unmarshal([]byte(histJSON.String), &inst.History)
	}
	return inst, nil
}

func (s HostedStore) SaveInstructions(ctx context.Context, inst UserInstructions) (UserInstructions, error) {
	existing, err := s.GetInstructions(ctx, inst.UserID)
	if err != nil {
		return UserInstructions{}, err
	}
	now := time.Now().UTC()
	inst.RevisionID = uuid.NewString()
	inst.UpdatedAt = now
	hist := append([]InstructionRevision(nil), existing.History...)
	hist = append(hist, InstructionRevision{
		RevisionID: inst.RevisionID,
		Background: inst.Background,
		Tone:       inst.Tone,
		Additional: inst.Additional,
		CreatedAt:  now,
	})
	if len(hist) > 50 {
		hist = hist[len(hist)-50:]
	}
	inst.History = hist
	histJSON := marshalNullable(hist)
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_user_instructions (user_id, revision_id, background, tone, additional, enabled, history_json, updated_at)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON DUPLICATE KEY UPDATE revision_id=VALUES(revision_id), background=VALUES(background), tone=VALUES(tone), additional=VALUES(additional), enabled=VALUES(enabled), history_json=VALUES(history_json), updated_at=VALUES(updated_at)`,
		inst.UserID, inst.RevisionID, inst.Background, inst.Tone, inst.Additional, boolToInt(inst.Enabled), histJSON, now,
	)
	if err != nil {
		return UserInstructions{}, err
	}
	return inst, nil
}

func (s HostedStore) ClearInstructionsHistory(ctx context.Context, userID string) error {
	now := time.Now().UTC()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_user_instructions (user_id, revision_id, background, tone, additional, enabled, history_json, updated_at)
		 VALUES (?,'','','','',0,NULL,?)
		 ON DUPLICATE KEY UPDATE background='', tone='', additional='', enabled=0, history_json=NULL, updated_at=VALUES(updated_at)`,
		userID, now,
	)
	return err
}

func (s HostedStore) UpsertMemory(ctx context.Context, mem MemoryRecord) (MemoryRecord, error) {
	if mem.ProjectID == "" || mem.OwnerUserID == "" || strings.TrimSpace(mem.Content) == "" {
		return MemoryRecord{}, ErrInvalidInput
	}
	now := time.Now().UTC()
	if mem.ID == "" {
		mem.ID = uuid.NewString()
	}
	if mem.Status == "" {
		mem.Status = "candidate"
	}
	if strings.TrimSpace(mem.Category) == "" {
		mem.Category = "general"
	}
	if mem.Status == "confirmed" && mem.ConfirmedAt == nil {
		mem.ConfirmedAt = &now
	}
	if mem.CreatedAt.IsZero() {
		mem.CreatedAt = now
	}
	mem.UpdatedAt = now
	tagsJSON := marshalNullable(mem.Tags)
	embJSON := marshalNullable(mem.Embedding)
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_memories (id, project_id, owner_user_id, status, category, content, tags_json, embedding_json, source_conversation_id, source_message_id, retain_on_chat_delete, confirmed_at, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON DUPLICATE KEY UPDATE status=VALUES(status), category=VALUES(category), content=VALUES(content), tags_json=VALUES(tags_json), embedding_json=COALESCE(VALUES(embedding_json), embedding_json), retain_on_chat_delete=VALUES(retain_on_chat_delete), confirmed_at=VALUES(confirmed_at), updated_at=VALUES(updated_at)`,
		mem.ID, mem.ProjectID, mem.OwnerUserID, mem.Status, mem.Category, mem.Content, tagsJSON, embJSON,
		mem.SourceConversationID, mem.SourceMessageID, boolToInt(mem.RetainOnChatDelete),
		mem.ConfirmedAt, mem.CreatedAt, mem.UpdatedAt,
	)
	if err != nil {
		return MemoryRecord{}, err
	}
	return mem, nil
}

func (s HostedStore) ListMemories(ctx context.Context, projectID string, status string) ([]MemoryRecord, error) {
	q := `SELECT id, project_id, owner_user_id, status, category, content, tags_json, embedding_json, source_conversation_id, source_message_id, retain_on_chat_delete, confirmed_at, created_at, updated_at
	      FROM lma_memories WHERE project_id=? AND status <> 'forgotten'`
	args := []any{projectID}
	if status != "" {
		q += ` AND status=?`
		args = append(args, status)
	}
	q += ` ORDER BY updated_at DESC`
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemoryRecord
	for rows.Next() {
		m, err := scanHostedMemory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s HostedStore) SearchMemories(ctx context.Context, projectID, query string, limit int) ([]MemoryRecord, error) {
	mems, err := s.ListMemories(ctx, projectID, "confirmed")
	if err != nil {
		return nil, err
	}
	toks := tokenize(query)
	var out []MemoryRecord
	for _, m := range mems {
		if len(toks) > 0 {
			low := strings.ToLower(m.Content + " " + strings.Join(m.Tags, " "))
			matched := false
			for _, t := range toks {
				if strings.Contains(low, t) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, m)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s HostedStore) ForgetMemory(ctx context.Context, projectID, memoryID string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM lma_memories WHERE id=? AND project_id=?`, memoryID, projectID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s HostedStore) GetRetentionPolicy(ctx context.Context, userID string) (RetentionPolicy, error) {
	var pol RetentionPolicy
	var chatDays, memDays sql.NullInt64
	var optIn, autoConfirm, statsOptIn, statsOverview int
	err := s.DB.QueryRowContext(ctx,
		`SELECT user_id, chat_retention_days, memory_retention_days, memory_opt_in, memory_auto_confirm, memory_extractor_model, memory_embedding_model, stats_opt_in, stats_overview_widget, updated_at
		 FROM lma_retention_policies WHERE user_id=?`,
		userID,
	).Scan(&pol.UserID, &chatDays, &memDays, &optIn, &autoConfirm, &pol.MemoryExtractorModel, &pol.MemoryEmbeddingModel, &statsOptIn, &statsOverview, &pol.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return RetentionPolicy{UserID: userID, StatsOverviewWidget: true}, nil
	}
	if err != nil {
		return RetentionPolicy{}, err
	}
	if chatDays.Valid {
		v := int(chatDays.Int64)
		pol.ChatRetentionDays = &v
	}
	if memDays.Valid {
		v := int(memDays.Int64)
		pol.MemoryRetentionDays = &v
	}
	pol.MemoryOptIn = optIn != 0
	pol.MemoryAutoConfirm = autoConfirm != 0
	pol.StatsOptIn = statsOptIn != 0
	pol.StatsOverviewWidget = statsOverview != 0
	return pol, nil
}

func (s HostedStore) SaveRetentionPolicy(ctx context.Context, pol RetentionPolicy) (RetentionPolicy, error) {
	pol.UpdatedAt = time.Now().UTC()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_retention_policies (user_id, chat_retention_days, memory_retention_days, memory_opt_in, memory_auto_confirm, memory_extractor_model, memory_embedding_model, stats_opt_in, stats_overview_widget, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?)
		 ON DUPLICATE KEY UPDATE
		   chat_retention_days=VALUES(chat_retention_days),
		   memory_retention_days=VALUES(memory_retention_days),
		   memory_opt_in=VALUES(memory_opt_in),
		   memory_auto_confirm=VALUES(memory_auto_confirm),
		   memory_extractor_model=VALUES(memory_extractor_model),
		   memory_embedding_model=VALUES(memory_embedding_model),
		   stats_opt_in=VALUES(stats_opt_in),
		   stats_overview_widget=VALUES(stats_overview_widget),
		   updated_at=VALUES(updated_at)`,
		pol.UserID, pol.ChatRetentionDays, pol.MemoryRetentionDays, boolToInt(pol.MemoryOptIn), boolToInt(pol.MemoryAutoConfirm), pol.MemoryExtractorModel, pol.MemoryEmbeddingModel, boolToInt(pol.StatsOptIn), boolToInt(pol.StatsOverviewWidget), pol.UpdatedAt,
	)
	if err != nil {
		return RetentionPolicy{}, err
	}
	return pol, nil
}

func (s HostedStore) ApplyRetention(ctx context.Context, userID, projectID string, now time.Time) (DeleteReport, error) {
	pol, err := s.GetRetentionPolicy(ctx, userID)
	if err != nil {
		return DeleteReport{}, err
	}
	var chatsBefore, memsBefore *time.Time
	if pol.ChatRetentionDays != nil && *pol.ChatRetentionDays > 0 {
		t := now.Add(-time.Duration(*pol.ChatRetentionDays) * 24 * time.Hour)
		chatsBefore = &t
	}
	if pol.MemoryRetentionDays != nil && *pol.MemoryRetentionDays > 0 {
		t := now.Add(-time.Duration(*pol.MemoryRetentionDays) * 24 * time.Hour)
		memsBefore = &t
	}
	return s.BulkDeleteBefore(ctx, userID, projectID, chatsBefore, memsBefore)
}

func (s HostedStore) BulkDeleteBefore(ctx context.Context, _, projectID string, chatsBefore, memoriesBefore *time.Time) (DeleteReport, error) {
	rep := DeleteReport{CompletedAt: time.Now().UTC()}
	if chatsBefore != nil {
		rows, err := s.DB.QueryContext(ctx, `SELECT id FROM lma_chat_conversations WHERE project_id=? AND last_activity_at < ?`, projectID, *chatsBefore)
		if err != nil {
			return DeleteReport{}, err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			sub, err := s.DeleteConversation(ctx, projectID, id)
			if err == nil {
				rep.DeletedConversations += sub.DeletedConversations
				rep.DeletedMessages += sub.DeletedMessages
				rep.DeletedCheckpoints += sub.DeletedCheckpoints
				rep.DeletedMemories += sub.DeletedMemories
			}
		}
	}
	if memoriesBefore != nil {
		res, err := s.DB.ExecContext(ctx,
			`DELETE FROM lma_memories WHERE project_id=? AND COALESCE(confirmed_at, updated_at) < ?`,
			projectID, *memoriesBefore,
		)
		if err != nil {
			return DeleteReport{}, err
		}
		n, _ := res.RowsAffected()
		rep.DeletedMemories += int(n)
	}
	return rep, nil
}

func (s HostedStore) ExportAll(ctx context.Context, userID, projectID string) (ExportBundle, error) {
	convs, err := s.ListConversations(ctx, projectID, true, 500, 0)
	if err != nil {
		return ExportBundle{}, err
	}
	bundle := ExportBundle{
		SchemaVersion:       CurrentSchemaVersion,
		ExportedAt:          time.Now().UTC(),
		Conversations:       convs,
		ActiveCheckpointIDs: make(map[string]string),
	}
	for _, c := range convs {
		msgs, _ := s.ListMessages(ctx, projectID, c.ID)
		bundle.Messages = append(bundle.Messages, msgs...)
		cps, _ := s.ListCheckpoints(ctx, projectID, c.ID)
		bundle.Checkpoints = append(bundle.Checkpoints, cps...)
		if active, err := s.GetActiveCheckpoint(ctx, projectID, c.ID); err == nil && active != nil {
			bundle.ActiveCheckpointIDs[c.ID] = active.ID
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT id FROM lma_chat_tool_outputs WHERE project_id=? AND conversation_id=? AND (expires_at IS NULL OR expires_at>?)`, projectID, c.ID, time.Now().UTC())
		if err != nil {
			return ExportBundle{}, err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return ExportBundle{}, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return ExportBundle{}, err
		}
		rows.Close()
		for _, id := range ids {
			output, err := s.GetToolOutput(ctx, projectID, c.ID, id)
			if errors.Is(err, ErrNotFound) { // It may have expired after the ID query.
				continue
			}
			if err != nil {
				return ExportBundle{}, err
			}
			bundle.ToolOutputs = append(bundle.ToolOutputs, output)
		}
	}
	mems, err := s.ListMemories(ctx, projectID, "")
	if err != nil {
		return ExportBundle{}, err
	}
	bundle.Memories = mems
	if inst, err := s.GetInstructions(ctx, userID); err == nil && inst.RevisionID != "" {
		bundle.Instructions = &inst
	}
	if pol, err := s.GetRetentionPolicy(ctx, userID); err == nil {
		bundle.Retention = &pol
	}
	return bundle, nil
}

func (s HostedStore) ImportBundle(ctx context.Context, userID string, bundle ExportBundle) error {
	for _, c := range bundle.Conversations {
		_, _ = s.CreateConversation(ctx, c)
	}
	for _, m := range bundle.Messages {
		_, _ = s.AppendMessage(ctx, m)
	}
	for _, cp := range bundle.Checkpoints {
		_, _ = s.SaveCheckpoint(ctx, cp)
	}
	for _, output := range bundle.ToolOutputs {
		_, _ = s.SaveToolOutput(ctx, output)
	}
	for convID, id := range bundle.ActiveCheckpointIDs {
		for _, c := range bundle.Conversations {
			if c.ID == convID {
				_, _ = s.ActivateCheckpoint(ctx, c.ProjectID, convID, id)
				break
			}
		}
	}
	for _, mem := range bundle.Memories {
		_, _ = s.UpsertMemory(ctx, mem)
	}
	if bundle.Instructions != nil {
		inst := *bundle.Instructions
		if inst.UserID == "" {
			inst.UserID = userID
		}
		_, _ = s.SaveInstructions(ctx, inst)
	}
	if bundle.Retention != nil {
		pol := *bundle.Retention
		if pol.UserID == "" {
			pol.UserID = userID
		}
		_, _ = s.SaveRetentionPolicy(ctx, pol)
	}
	return nil
}

func (s HostedStore) encryptOAuthPayload(cred OAuthCredential) ([]byte, error) {
	if len(s.EncryptionKey) != 32 {
		return nil, errors.New("hosted OAuth credential encryption key not configured")
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return nil, err
	}
	return encryptIfNeeded(raw, s.EncryptionKey)
}

func (s HostedStore) decryptOAuthPayload(enc []byte) (OAuthCredential, error) {
	if len(s.EncryptionKey) != 32 {
		return OAuthCredential{}, errors.New("hosted OAuth credential encryption key not configured")
	}
	plain, err := decryptIfNeeded(enc, s.EncryptionKey)
	if err != nil {
		return OAuthCredential{}, err
	}
	var cred OAuthCredential
	if err := json.Unmarshal(plain, &cred); err != nil {
		return OAuthCredential{}, err
	}
	return cred, nil
}

func (s HostedStore) GetOAuthCredential(ctx context.Context, userID, integrationKey string) (OAuthCredential, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(integrationKey) == "" {
		return OAuthCredential{}, ErrInvalidInput
	}
	var enc []byte
	var ver int64
	var createdAt, updatedAt time.Time
	err := s.DB.QueryRowContext(ctx,
		`SELECT payload_enc, version, created_at, updated_at
		 FROM lma_user_oauth_credentials WHERE user_id=? AND integration_key=?`,
		strings.TrimSpace(userID), strings.TrimSpace(integrationKey),
	).Scan(&enc, &ver, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OAuthCredential{}, ErrNotFound
	}
	if err != nil {
		return OAuthCredential{}, err
	}
	cred, err := s.decryptOAuthPayload(enc)
	if err != nil {
		return OAuthCredential{}, err
	}
	cred.Version = ver
	cred.CreatedAt = createdAt
	cred.UpdatedAt = updatedAt
	return cred, nil
}

func (s HostedStore) ListOAuthCredentials(ctx context.Context, userID string) ([]OAuthCredential, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, ErrInvalidInput
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT payload_enc, version, created_at, updated_at
		 FROM lma_user_oauth_credentials WHERE user_id=? ORDER BY integration_key ASC`,
		strings.TrimSpace(userID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OAuthCredential
	for rows.Next() {
		var enc []byte
		var ver int64
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&enc, &ver, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		cred, err := s.decryptOAuthPayload(enc)
		if err != nil {
			return nil, err
		}
		cred.Version = ver
		cred.CreatedAt = createdAt
		cred.UpdatedAt = updatedAt
		out = append(out, cred)
	}
	return out, rows.Err()
}

func (s HostedStore) UpsertOAuthCredential(ctx context.Context, cred OAuthCredential, expectedVersion int64) (OAuthCredential, error) {
	cred.UserID = strings.TrimSpace(cred.UserID)
	cred.IntegrationKey = strings.TrimSpace(cred.IntegrationKey)
	if cred.UserID == "" || cred.IntegrationKey == "" || strings.TrimSpace(cred.AccessToken) == "" {
		return OAuthCredential{}, ErrInvalidInput
	}
	if strings.TrimSpace(cred.Provider) == "" {
		cred.Provider = cred.IntegrationKey
	}
	if strings.TrimSpace(cred.TokenType) == "" {
		cred.TokenType = "Bearer"
	}
	now := time.Now().UTC()

	if expectedVersion > 0 {
		cred.Version = expectedVersion + 1
		cred.UpdatedAt = now
		enc, err := s.encryptOAuthPayload(cred)
		if err != nil {
			return OAuthCredential{}, err
		}
		res, err := s.DB.ExecContext(ctx,
			`UPDATE lma_user_oauth_credentials
			 SET provider=?, payload_enc=?, version=?, updated_at=?
			 WHERE user_id=? AND integration_key=? AND version=?`,
			cred.Provider, enc, cred.Version, now, cred.UserID, cred.IntegrationKey, expectedVersion,
		)
		if err != nil {
			return OAuthCredential{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return OAuthCredential{}, ErrVersionConflict
		}
		return cred, nil
	}

	cred.CreatedAt = now
	cred.UpdatedAt = now
	cred.Version = 1
	enc, err := s.encryptOAuthPayload(cred)
	if err != nil {
		return OAuthCredential{}, err
	}
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_user_oauth_credentials (user_id, integration_key, provider, payload_enc, version, created_at, updated_at)
		 VALUES (?,?,?,?,1,?,?)
		 ON DUPLICATE KEY UPDATE
		   provider=VALUES(provider),
		   payload_enc=VALUES(payload_enc),
		   version=version+1,
		   updated_at=VALUES(updated_at)`,
		cred.UserID, cred.IntegrationKey, cred.Provider, enc, now, now,
	)
	if err != nil {
		return OAuthCredential{}, err
	}
	return s.GetOAuthCredential(ctx, cred.UserID, cred.IntegrationKey)
}

func (s HostedStore) DeleteOAuthCredential(ctx context.Context, userID, integrationKey string) error {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(integrationKey) == "" {
		return ErrInvalidInput
	}
	res, err := s.DB.ExecContext(ctx,
		`DELETE FROM lma_user_oauth_credentials WHERE user_id=? AND integration_key=?`,
		strings.TrimSpace(userID), strings.TrimSpace(integrationKey),
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func marshalNullable(v any) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" || string(b) == "[]" {
		return sql.NullString{}
	}
	return sql.NullString{String: string(b), Valid: true}
}

type scanner interface {
	Scan(dest ...any) error
}

func scanHostedConversation(r scanner) (Conversation, error) {
	var c Conversation
	var autoComp, instDis, optIn int
	var instOver, policyJSON, toolBudgetJSON sql.NullString
	var archived sql.NullTime
	err := r.Scan(
		&c.ID, &c.ProjectID, &c.OwnerUserID, &c.Title, &c.PreferredModel, &c.PreferredConnectorID,
		&autoComp, &policyJSON, &toolBudgetJSON, &instOver, &instDis, &optIn, &archived, &c.LastActivityAt, &c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, ErrNotFound
	}
	if err != nil {
		return Conversation{}, err
	}
	c.AutoCompact = autoComp != 0
	if policyJSON.Valid && policyJSON.String != "" {
		var p compaction.Policy
		if err := json.Unmarshal([]byte(policyJSON.String), &p); err != nil {
			return Conversation{}, err
		}
		c.CompactionPolicy = &p
	}
	if toolBudgetJSON.Valid && toolBudgetJSON.String != "" {
		var p ToolBudgetConfig
		if err := json.Unmarshal([]byte(toolBudgetJSON.String), &p); err != nil {
			return Conversation{}, err
		}
		c.ToolBudgetPolicy = &p
	}
	c.InstructionsDisabled = instDis != 0
	c.OptInPrivateInstructions = optIn != 0
	if instOver.Valid {
		v := instOver.String
		c.InstructionOverride = &v
	}
	if archived.Valid {
		t := archived.Time
		c.ArchivedAt = &t
	}
	return c, nil
}

func scanHostedMessage(r scanner) (Message, error) {
	var m Message
	var attJSON, tcJSON, activityJSON, toolExecutionJSON, usageJSON, relJSON, widgetJSON, composedJSON, suggestionsJSON, draftsJSON sql.NullString
	var interrupted int
	err := r.Scan(
		&m.ID, &m.ConversationID, &m.ProjectID, &m.TurnID, &m.Role, &m.Content,
		&attJSON, &m.Model, &m.ConnectorID, &m.InstructionRevisionID, &tcJSON, &activityJSON, &toolExecutionJSON, &usageJSON, &relJSON, &widgetJSON, &composedJSON, &suggestionsJSON, &draftsJSON,
		&interrupted, &m.InterruptReason, &m.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	m.Interrupted = interrupted != 0
	if widgetJSON.Valid && widgetJSON.String != "" {
		_ = json.Unmarshal([]byte(widgetJSON.String), &m.WidgetBlocks)
	}
	if composedJSON.Valid && composedJSON.String != "" {
		_ = json.Unmarshal([]byte(composedJSON.String), &m.ComposedUI)
	}
	if suggestionsJSON.Valid && suggestionsJSON.String != "" {
		_ = json.Unmarshal([]byte(suggestionsJSON.String), &m.PluginSuggestions)
	}
	if draftsJSON.Valid && draftsJSON.String != "" {
		_ = json.Unmarshal([]byte(draftsJSON.String), &m.PluginDrafts)
	}
	if attJSON.Valid && attJSON.String != "" {
		_ = json.Unmarshal([]byte(attJSON.String), &m.Attachments)
	}
	if tcJSON.Valid && tcJSON.String != "" {
		_ = json.Unmarshal([]byte(tcJSON.String), &m.ToolCalls)
	}
	if activityJSON.Valid && activityJSON.String != "" {
		_ = json.Unmarshal([]byte(activityJSON.String), &m.ActivityEvents)
	}
	if toolExecutionJSON.Valid && toolExecutionJSON.String != "" {
		var stats ToolExecutionStats
		if err := json.Unmarshal([]byte(toolExecutionJSON.String), &stats); err == nil {
			m.ToolExecution = &stats
		}
	}
	if usageJSON.Valid && usageJSON.String != "" {
		var u TurnUsage
		if err := json.Unmarshal([]byte(usageJSON.String), &u); err == nil {
			m.Usage = &u
		}
	}
	if relJSON.Valid && relJSON.String != "" {
		var rel ReliabilityRecord
		if err := json.Unmarshal([]byte(relJSON.String), &rel); err == nil {
			m.Reliability = &rel
		}
	}
	return m, nil
}

func scanHostedCheckpoint(r scanner) (CompactionCheckpoint, error) {
	var cp CompactionCheckpoint
	var metadata sql.NullString
	err := r.Scan(
		&cp.ID, &cp.ConversationID, &cp.ProjectID, &cp.Version, &cp.Summary, &cp.CoveredUntilMessageID,
		&cp.Reason, &cp.Model, &cp.ConnectorID, &cp.PromptTokens, &cp.EvalCount, &metadata, &cp.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CompactionCheckpoint{}, ErrNotFound
	}
	if err != nil {
		return cp, err
	}
	if metadata.Valid && metadata.String != "" {
		var fields checkpointMetadata
		if err := json.Unmarshal([]byte(metadata.String), &fields); err != nil {
			return cp, err
		}
		cp.FormatVersion, cp.Strategy, cp.ParentCheckpointID, cp.SourceMessageIDs = fields.FormatVersion, fields.Strategy, fields.ParentCheckpointID, fields.SourceMessageIDs
		cp.RetainedSourceIDs, cp.TokensBefore, cp.TokensAfter, cp.LatencyMS = fields.RetainedSourceIDs, fields.TokensBefore, fields.TokensAfter, fields.LatencyMS
		cp.RetrievedSourceIDs = fields.RetrievedSourceIDs
		cp.VerificationResult, cp.FallbackReason = fields.VerificationResult, fields.FallbackReason
	}
	return cp, nil
}

type checkpointMetadata struct {
	FormatVersion      int      `json:"format_version"`
	Strategy           string   `json:"strategy,omitempty"`
	ParentCheckpointID string   `json:"parent_checkpoint_id,omitempty"`
	SourceMessageIDs   []string `json:"source_message_ids,omitempty"`
	RetainedSourceIDs  []string `json:"retained_source_ids,omitempty"`
	RetrievedSourceIDs []string `json:"retrieved_source_ids,omitempty"`
	TokensBefore       int      `json:"tokens_before,omitempty"`
	TokensAfter        int      `json:"tokens_after,omitempty"`
	LatencyMS          int64    `json:"latency_ms,omitempty"`
	VerificationResult string   `json:"verification_result,omitempty"`
	FallbackReason     string   `json:"fallback_reason,omitempty"`
}

func scanHostedMemory(r scanner) (MemoryRecord, error) {
	var m MemoryRecord
	var tagsJSON, embJSON sql.NullString
	var retain int
	var confirmed sql.NullTime
	err := r.Scan(
		&m.ID, &m.ProjectID, &m.OwnerUserID, &m.Status, &m.Category, &m.Content, &tagsJSON, &embJSON,
		&m.SourceConversationID, &m.SourceMessageID, &retain, &confirmed, &m.CreatedAt, &m.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return MemoryRecord{}, ErrNotFound
	}
	if err != nil {
		return MemoryRecord{}, err
	}
	if m.Category == "" {
		m.Category = "general"
	}
	m.RetainOnChatDelete = retain != 0
	if tagsJSON.Valid && tagsJSON.String != "" {
		_ = json.Unmarshal([]byte(tagsJSON.String), &m.Tags)
	}
	if embJSON.Valid && embJSON.String != "" {
		_ = json.Unmarshal([]byte(embJSON.String), &m.Embedding)
	}
	if confirmed.Valid {
		t := confirmed.Time
		m.ConfirmedAt = &t
	}
	return m, nil
}

func (s HostedStore) RecordUsageTurn(ctx context.Context, ev UsageTurnEvent) error {
	ev.UserID = strings.TrimSpace(ev.UserID)
	ev.ProjectID = strings.TrimSpace(ev.ProjectID)
	if ev.UserID == "" {
		return ErrInvalidInput
	}
	day := UsageBucketDay(ev.OccurredAt)
	now := time.Now().UTC()
	model := strings.TrimSpace(ev.Model)
	connID := strings.TrimSpace(ev.ConnectorID)

	turns := int64(1)
	if ev.CompactionCount > 0 && model == "" && ev.PromptTokens == 0 && ev.EvalTokens == 0 && len(ev.ToolCalls) == 0 {
		turns = 0
	}
	interrupted := int64(0)
	if ev.Interrupted {
		interrupted = 1
	}
	relChecked := int64(0)
	if ev.ReliabilityChecked {
		relChecked = 1
	}

	if turns > 0 || ev.CompactionCount > 0 || ev.PromptTokens > 0 || ev.EvalTokens > 0 || ev.TotalDurationNS > 0 {
		_, err := s.DB.ExecContext(ctx,
			`INSERT INTO lma_usage_model_rollups
				(user_id, project_id, bucket_day, model, connector_id, turns, interrupted_turns, prompt_tokens, eval_tokens, eval_duration_ns, load_duration_ns, total_duration_ns, compactions, reliability_checked, reliability_repairs, reliability_issues, updated_at)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			 ON DUPLICATE KEY UPDATE
				turns = turns + VALUES(turns),
				interrupted_turns = interrupted_turns + VALUES(interrupted_turns),
				prompt_tokens = prompt_tokens + VALUES(prompt_tokens),
				eval_tokens = eval_tokens + VALUES(eval_tokens),
				eval_duration_ns = eval_duration_ns + VALUES(eval_duration_ns),
				load_duration_ns = load_duration_ns + VALUES(load_duration_ns),
				total_duration_ns = total_duration_ns + VALUES(total_duration_ns),
				compactions = compactions + VALUES(compactions),
				reliability_checked = reliability_checked + VALUES(reliability_checked),
				reliability_repairs = reliability_repairs + VALUES(reliability_repairs),
				reliability_issues = reliability_issues + VALUES(reliability_issues),
				updated_at = VALUES(updated_at)`,
			ev.UserID, ev.ProjectID, day, model, connID,
			turns, interrupted, ev.PromptTokens, ev.EvalTokens,
			ev.EvalDurationNS, ev.LoadDurationNS, ev.TotalDurationNS,
			ev.CompactionCount, relChecked, ev.ReliabilityRepairs, ev.ReliabilityIssues, now,
		)
		if err != nil {
			return err
		}
	}

	for _, tc := range ev.ToolCalls {
		toolName := strings.TrimSpace(tc.ToolName)
		if toolName == "" {
			continue
		}
		serverID := strings.TrimSpace(tc.ServerID)
		tcConnID := strings.TrimSpace(tc.ConnectorID)
		if tcConnID == "" {
			tcConnID = connID
		}
		failed := IsToolCallFailure(tc)
		var succ, fail int64
		var lastErr string
		if failed {
			fail = 1
			lastErr = truncateUsageError(tc.Error)
			if lastErr == "" {
				lastErr = truncateUsageError(tc.Status)
			}
		} else {
			succ = 1
		}
		durMS := tc.DurationMS
		if durMS < 0 {
			durMS = 0
		}
		_, err := s.DB.ExecContext(ctx,
			`INSERT INTO lma_usage_tool_rollups
				(user_id, project_id, bucket_day, server_id, tool_name, connector_id, call_count, success_count, failure_count, total_duration_ms, last_error, updated_at)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
			 ON DUPLICATE KEY UPDATE
				call_count = call_count + VALUES(call_count),
				success_count = success_count + VALUES(success_count),
				failure_count = failure_count + VALUES(failure_count),
				total_duration_ms = total_duration_ms + VALUES(total_duration_ms),
				last_error = IF(VALUES(last_error) <> '', VALUES(last_error), last_error),
				updated_at = VALUES(updated_at)`,
			ev.UserID, ev.ProjectID, day, serverID, toolName, tcConnID,
			int64(1), succ, fail, durMS, lastErr, now,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s HostedStore) GetUsageStats(ctx context.Context, q UsageStatsQuery) (UsageStatsReport, error) {
	q.UserID = strings.TrimSpace(q.UserID)
	q.ProjectID = strings.TrimSpace(q.ProjectID)
	if q.UserID == "" {
		return UsageStatsReport{}, ErrInvalidInput
	}

	buildWhere := func() (string, []any) {
		var clauses []string
		var args []any
		clauses = append(clauses, "user_id=?")
		args = append(args, q.UserID)
		if q.ProjectID != "" {
			clauses = append(clauses, "project_id=?")
			args = append(args, q.ProjectID)
		}
		if q.FromDay != "" {
			clauses = append(clauses, "bucket_day>=?")
			args = append(args, q.FromDay)
		}
		if q.ToDay != "" {
			clauses = append(clauses, "bucket_day<=?")
			args = append(args, q.ToDay)
		}
		return strings.Join(clauses, " AND "), args
	}

	where, args := buildWhere()
	mRows, err := s.DB.QueryContext(ctx,
		`SELECT user_id, project_id, bucket_day, model, connector_id, turns, interrupted_turns, prompt_tokens, eval_tokens, eval_duration_ns, load_duration_ns, total_duration_ns, compactions, reliability_checked, reliability_repairs, reliability_issues, updated_at
		 FROM lma_usage_model_rollups WHERE `+where,
		args...,
	)
	if err != nil {
		return UsageStatsReport{}, err
	}
	defer mRows.Close()
	var modelRollups []UsageModelRollup
	for mRows.Next() {
		var r UsageModelRollup
		if err := mRows.Scan(
			&r.UserID, &r.ProjectID, &r.BucketDay, &r.Model, &r.ConnectorID,
			&r.Turns, &r.InterruptedTurns, &r.PromptTokens, &r.EvalTokens,
			&r.EvalDurationNS, &r.LoadDurationNS, &r.TotalDurationNS,
			&r.Compactions, &r.ReliabilityChecked, &r.ReliabilityRepairs, &r.ReliabilityIssues,
			&r.UpdatedAt,
		); err != nil {
			return UsageStatsReport{}, err
		}
		modelRollups = append(modelRollups, r)
	}
	if err := mRows.Err(); err != nil {
		return UsageStatsReport{}, err
	}

	tRows, err := s.DB.QueryContext(ctx,
		`SELECT user_id, project_id, bucket_day, server_id, tool_name, connector_id, call_count, success_count, failure_count, total_duration_ms, last_error, updated_at
		 FROM lma_usage_tool_rollups WHERE `+where,
		args...,
	)
	if err != nil {
		return UsageStatsReport{}, err
	}
	defer tRows.Close()
	var toolRollups []UsageToolRollup
	for tRows.Next() {
		var r UsageToolRollup
		if err := tRows.Scan(
			&r.UserID, &r.ProjectID, &r.BucketDay, &r.ServerID, &r.ToolName, &r.ConnectorID,
			&r.CallCount, &r.SuccessCount, &r.FailureCount, &r.TotalDurationMS, &r.LastError,
			&r.UpdatedAt,
		); err != nil {
			return UsageStatsReport{}, err
		}
		toolRollups = append(toolRollups, r)
	}
	if err := tRows.Err(); err != nil {
		return UsageStatsReport{}, err
	}

	return BuildUsageStatsReport(q, modelRollups, toolRollups), nil
}

func (s HostedStore) ClearUsageStats(ctx context.Context, userID, projectID string) error {
	userID = strings.TrimSpace(userID)
	projectID = strings.TrimSpace(projectID)
	if userID == "" {
		return ErrInvalidInput
	}
	if projectID != "" {
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM lma_usage_model_rollups WHERE user_id=? AND project_id=?`, userID, projectID); err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM lma_usage_tool_rollups WHERE user_id=? AND project_id=?`, userID, projectID); err != nil {
			return err
		}
		return nil
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM lma_usage_model_rollups WHERE user_id=?`, userID); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM lma_usage_tool_rollups WHERE user_id=?`, userID); err != nil {
		return err
	}
	return nil
}

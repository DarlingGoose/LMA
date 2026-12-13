package datastore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
)

const MaxDataRPCPayloadBytes = 4 << 20 // 4 MiB bounded in-memory relay buffer

type DataRPCRequest struct {
	Op                 string          `json:"op"`
	ExpectedGeneration int64           `json:"expected_generation,omitempty"`
	Payload            json.RawMessage `json:"payload,omitempty"`
}

type DataRPCResponse struct {
	OK           bool            `json:"ok"`
	ErrorCode    string          `json:"error_code,omitempty"`
	ErrorMessage string          `json:"error_message,omitempty"`
	Payload      json.RawMessage `json:"payload,omitempty"`
}

// HandleLocalRPC executes a single StreamData RPC against the CLI's LocalStore.
func HandleLocalRPC(ctx context.Context, store *LocalStore, raw []byte) []byte {
	var req DataRPCRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return encodeRPCError("invalid_request", "malformed data RPC request")
	}
	if err := store.CheckGeneration(req.ExpectedGeneration); err != nil {
		return encodeRPCError("stale_generation", err.Error())
	}

	var (
		res any
		err error
	)
	switch req.Op {
	case "create_conversation":
		var in Conversation
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.CreateConversation(ctx, in)
		}
	case "get_conversation":
		var in struct {
			ProjectID string `json:"project_id"`
			ConvID    string `json:"conv_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.GetConversation(ctx, in.ProjectID, in.ConvID)
		}
	case "list_conversations":
		var in struct {
			ProjectID       string `json:"project_id"`
			IncludeArchived bool   `json:"include_archived"`
			Limit           int    `json:"limit"`
			Offset          int    `json:"offset"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.ListConversations(ctx, in.ProjectID, in.IncludeArchived, in.Limit, in.Offset)
		}
	case "update_conversation":
		var in Conversation
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.UpdateConversation(ctx, in)
		}
	case "delete_conversation":
		var in struct {
			ProjectID string `json:"project_id"`
			ConvID    string `json:"conv_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.DeleteConversation(ctx, in.ProjectID, in.ConvID)
		}
	case "append_message":
		var in Message
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.AppendMessage(ctx, in)
		}
	case "list_messages":
		var in struct {
			ProjectID string `json:"project_id"`
			ConvID    string `json:"conv_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.ListMessages(ctx, in.ProjectID, in.ConvID)
		}
	case "truncate_messages_from":
		var in struct {
			ProjectID     string `json:"project_id"`
			ConvID        string `json:"conv_id"`
			FromMessageID string `json:"from_message_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.TruncateMessagesFrom(ctx, in.ProjectID, in.ConvID, in.FromMessageID)
		}
	case "search_messages":
		var in SearchQuery
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.SearchMessages(ctx, in)
		}
	case "reindex":
		var in struct {
			ProjectID string `json:"project_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			err = store.Reindex(ctx, in.ProjectID)
		}
	case "save_checkpoint":
		var in CompactionCheckpoint
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.SaveCheckpoint(ctx, in)
		}
	case "save_tool_output":
		var in ToolOutputArtifact
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.SaveToolOutput(ctx, in)
		}
	case "get_tool_output":
		var in struct {
			ProjectID  string `json:"project_id"`
			ConvID     string `json:"conv_id"`
			ArtifactID string `json:"artifact_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.GetToolOutput(ctx, in.ProjectID, in.ConvID, in.ArtifactID)
		}
	case "list_checkpoints":
		var in struct {
			ProjectID string `json:"project_id"`
			ConvID    string `json:"conv_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.ListCheckpoints(ctx, in.ProjectID, in.ConvID)
		}
	case "get_active_checkpoint", "activate_checkpoint":
		var in struct {
			ProjectID    string `json:"project_id"`
			ConvID       string `json:"conv_id"`
			CheckpointID string `json:"checkpoint_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			if req.Op == "get_active_checkpoint" {
				res, err = store.GetActiveCheckpoint(ctx, in.ProjectID, in.ConvID)
			} else {
				res, err = store.ActivateCheckpoint(ctx, in.ProjectID, in.ConvID, in.CheckpointID)
			}
		}
	case "get_instructions":
		var in struct {
			UserID string `json:"user_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.GetInstructions(ctx, in.UserID)
		}
	case "save_instructions":
		var in UserInstructions
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.SaveInstructions(ctx, in)
		}
	case "clear_instructions_history":
		var in struct {
			UserID string `json:"user_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			err = store.ClearInstructionsHistory(ctx, in.UserID)
		}
	case "upsert_memory":
		var in MemoryRecord
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.UpsertMemory(ctx, in)
		}
	case "list_memories":
		var in struct {
			ProjectID string `json:"project_id"`
			Status    string `json:"status"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.ListMemories(ctx, in.ProjectID, in.Status)
		}
	case "search_memories":
		var in struct {
			ProjectID string `json:"project_id"`
			Query     string `json:"query"`
			Limit     int    `json:"limit"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.SearchMemories(ctx, in.ProjectID, in.Query, in.Limit)
		}
	case "forget_memory":
		var in struct {
			ProjectID string `json:"project_id"`
			MemoryID  string `json:"memory_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			err = store.ForgetMemory(ctx, in.ProjectID, in.MemoryID)
		}
	case "get_retention_policy":
		var in struct {
			UserID string `json:"user_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.GetRetentionPolicy(ctx, in.UserID)
		}
	case "save_retention_policy":
		var in RetentionPolicy
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.SaveRetentionPolicy(ctx, in)
		}
	case "apply_retention":
		var in struct {
			UserID    string    `json:"user_id"`
			ProjectID string    `json:"project_id"`
			Now       time.Time `json:"now"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.ApplyRetention(ctx, in.UserID, in.ProjectID, in.Now)
		}
	case "bulk_delete_before":
		var in struct {
			UserID         string     `json:"user_id"`
			ProjectID      string     `json:"project_id"`
			ChatsBefore    *time.Time `json:"chats_before,omitempty"`
			MemoriesBefore *time.Time `json:"memories_before,omitempty"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.BulkDeleteBefore(ctx, in.UserID, in.ProjectID, in.ChatsBefore, in.MemoriesBefore)
		}
	case "export_all":
		var in struct {
			UserID    string `json:"user_id"`
			ProjectID string `json:"project_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.ExportAll(ctx, in.UserID, in.ProjectID)
		}
	case "import_bundle":
		var in struct {
			UserID string       `json:"user_id"`
			Bundle ExportBundle `json:"bundle"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			err = store.ImportBundle(ctx, in.UserID, in.Bundle)
		}
	case "get_oauth_credential":
		var in struct {
			UserID         string `json:"user_id"`
			IntegrationKey string `json:"integration_key"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.GetOAuthCredential(ctx, in.UserID, in.IntegrationKey)
		}
	case "list_oauth_credentials":
		var in struct {
			UserID string `json:"user_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.ListOAuthCredentials(ctx, in.UserID)
		}
	case "upsert_oauth_credential":
		var in struct {
			Credential      OAuthCredential `json:"credential"`
			ExpectedVersion int64           `json:"expected_version,omitempty"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.UpsertOAuthCredential(ctx, in.Credential, in.ExpectedVersion)
		}
	case "delete_oauth_credential":
		var in struct {
			UserID         string `json:"user_id"`
			IntegrationKey string `json:"integration_key"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			err = store.DeleteOAuthCredential(ctx, in.UserID, in.IntegrationKey)
		}
	case "get_plugin_credential":
		var in struct {
			UserID      string `json:"user_id"`
			Key         string `json:"key"`
			ProjectID   string `json:"project_id"`
			ConnectorID string `json:"connector_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.GetPluginCredential(ctx, in.UserID, in.Key, in.ProjectID, in.ConnectorID)
		}
	case "list_plugin_credentials":
		var in struct {
			UserID string `json:"user_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.ListPluginCredentials(ctx, in.UserID)
		}
	case "upsert_plugin_credential":
		var in struct {
			Credential      PluginCredential `json:"credential"`
			ExpectedVersion int64            `json:"expected_version"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.UpsertPluginCredential(ctx, in.Credential, in.ExpectedVersion)
		}
	case "delete_plugin_credential":
		var in struct {
			UserID      string `json:"user_id"`
			Key         string `json:"key"`
			ProjectID   string `json:"project_id"`
			ConnectorID string `json:"connector_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			err = store.DeletePluginCredential(ctx, in.UserID, in.Key, in.ProjectID, in.ConnectorID)
		}
	case "record_usage_turn":
		var in UsageTurnEvent
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			err = store.RecordUsageTurn(ctx, in)
		}
	case "get_usage_stats":
		var in UsageStatsQuery
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			res, err = store.GetUsageStats(ctx, in)
		}
	case "clear_usage_stats":
		var in struct {
			UserID    string `json:"user_id"`
			ProjectID string `json:"project_id"`
		}
		if err = json.Unmarshal(req.Payload, &in); err == nil {
			err = store.ClearUsageStats(ctx, in.UserID, in.ProjectID)
		}
	default:
		return encodeRPCError("unsupported_op", "unknown data operation")
	}

	if err != nil {
		code := "upstream_error"
		switch {
		case errors.Is(err, ErrNotFound):
			code = "not_found"
		case errors.Is(err, ErrForbidden):
			code = "forbidden"
		case errors.Is(err, ErrInvalidInput):
			code = "invalid_request"
		case errors.Is(err, ErrStaleGeneration):
			code = "stale_generation"
		case errors.Is(err, ErrVersionConflict):
			code = "version_conflict"
		}
		return encodeRPCError(code, err.Error())
	}
	var payload json.RawMessage
	if res != nil {
		b, _ := json.Marshal(res)
		payload = b
	}
	b, _ := json.Marshal(DataRPCResponse{OK: true, Payload: payload})
	return b
}

func encodeRPCError(code, msg string) []byte {
	b, _ := json.Marshal(DataRPCResponse{OK: false, ErrorCode: code, ErrorMessage: msg})
	return b
}

// RemoteStore implements Backend by forwarding private data operations through
// tunnel.Hub over StreamData to the owning data connector without persisting
// any private content in hosted MySQL or logs.
type RemoteStore struct {
	Hub         *tunnel.Hub
	ConnectorID string
	Actor       authz.Principal
	Timeout     time.Duration
}

func (r RemoteStore) call(ctx context.Context, op string, action authz.Action, in any, out any) error {
	if r.Hub == nil || r.ConnectorID == "" {
		return ErrConnectorOffline
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var payload json.RawMessage
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		payload = b
	}
	wireReq, err := json.Marshal(DataRPCRequest{Op: op, Payload: payload})
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	err = r.Hub.RouteStream(callCtx, tunnel.RouteRequest{
		ConnectorID: r.ConnectorID,
		Actor:       r.Actor,
		Action:      action,
		StreamType:  tunnel.StreamData,
		Envelope: tunnel.StreamEnvelope{
			RequestID:       uuid.NewString(),
			Service:         "data",
			TargetID:        op,
			Method:          op,
			ContentType:     "application/json",
			Deadline:        time.Now().UTC().Add(timeout),
			MaxPayloadBytes: MaxDataRPCPayloadBytes,
		},
		Body: wireReq,
	}, nil, func(chunk []byte) error {
		if buf.Len()+len(chunk) > MaxDataRPCPayloadBytes {
			return errors.New("data response exceeded maximum size")
		}
		_, _ = buf.Write(chunk)
		return nil
	})
	if err != nil {
		if tunnel.IsCode(err, tunnel.ErrCodeConnectorOffline) || tunnel.IsCode(err, tunnel.ErrCodeConnectionLost) {
			return ErrConnectorOffline
		}
		if tunnel.IsCode(err, tunnel.ErrCodeForbidden) {
			return ErrForbidden
		}
		return err
	}

	var resp DataRPCResponse
	if err := json.Unmarshal(buf.Bytes(), &resp); err != nil {
		return fmt.Errorf("invalid data connector response: %w", err)
	}
	if !resp.OK {
		switch resp.ErrorCode {
		case "not_found":
			return ErrNotFound
		case "forbidden":
			return ErrForbidden
		case "invalid_request":
			return ErrInvalidInput
		case "stale_generation":
			return ErrStaleGeneration
		case "version_conflict":
			return ErrVersionConflict
		default:
			return errors.New(resp.ErrorMessage)
		}
	}
	if out != nil && len(resp.Payload) > 0 {
		return json.Unmarshal(resp.Payload, out)
	}
	return nil
}

func (r RemoteStore) CreateConversation(ctx context.Context, conv Conversation) (Conversation, error) {
	var out Conversation
	err := r.call(ctx, "create_conversation", authz.ChatWrite, conv, &out)
	return out, err
}

func (r RemoteStore) GetConversation(ctx context.Context, projectID, convID string) (Conversation, error) {
	var out Conversation
	err := r.call(ctx, "get_conversation", authz.ChatRead, map[string]string{"project_id": projectID, "conv_id": convID}, &out)
	return out, err
}

func (r RemoteStore) ListConversations(ctx context.Context, projectID string, includeArchived bool, limit, offset int) ([]Conversation, error) {
	var out []Conversation
	err := r.call(ctx, "list_conversations", authz.ChatRead, map[string]any{
		"project_id": projectID, "include_archived": includeArchived, "limit": limit, "offset": offset,
	}, &out)
	return out, err
}

func (r RemoteStore) UpdateConversation(ctx context.Context, conv Conversation) (Conversation, error) {
	var out Conversation
	err := r.call(ctx, "update_conversation", authz.ChatWrite, conv, &out)
	return out, err
}

func (r RemoteStore) DeleteConversation(ctx context.Context, projectID, convID string) (DeleteReport, error) {
	var out DeleteReport
	err := r.call(ctx, "delete_conversation", authz.ChatWrite, map[string]string{"project_id": projectID, "conv_id": convID}, &out)
	return out, err
}

func (r RemoteStore) AppendMessage(ctx context.Context, msg Message) (Message, error) {
	var out Message
	err := r.call(ctx, "append_message", authz.ChatWrite, msg, &out)
	return out, err
}

func (r RemoteStore) ListMessages(ctx context.Context, projectID, convID string) ([]Message, error) {
	var out []Message
	err := r.call(ctx, "list_messages", authz.ChatRead, map[string]string{"project_id": projectID, "conv_id": convID}, &out)
	return out, err
}

func (r RemoteStore) TruncateMessagesFrom(ctx context.Context, projectID, convID, fromMessageID string) (int, error) {
	var out int
	err := r.call(ctx, "truncate_messages_from", authz.ChatWrite, map[string]string{
		"project_id":      projectID,
		"conv_id":         convID,
		"from_message_id": fromMessageID,
	}, &out)
	return out, err
}

func (r RemoteStore) SearchMessages(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
	var out []SearchHit
	err := r.call(ctx, "search_messages", authz.ChatRead, q, &out)
	return out, err
}

func (r RemoteStore) Reindex(ctx context.Context, projectID string) error {
	return r.call(ctx, "reindex", authz.ChatWrite, map[string]string{"project_id": projectID}, nil)
}

func (r RemoteStore) SaveCheckpoint(ctx context.Context, cp CompactionCheckpoint) (CompactionCheckpoint, error) {
	var out CompactionCheckpoint
	err := r.call(ctx, "save_checkpoint", authz.ChatWrite, cp, &out)
	return out, err
}

func (r RemoteStore) SaveToolOutput(ctx context.Context, output ToolOutputArtifact) (ToolOutputArtifact, error) {
	var out ToolOutputArtifact
	err := r.call(ctx, "save_tool_output", authz.ChatWrite, output, &out)
	return out, err
}

func (r RemoteStore) GetToolOutput(ctx context.Context, projectID, convID, artifactID string) (ToolOutputArtifact, error) {
	var out ToolOutputArtifact
	err := r.call(ctx, "get_tool_output", authz.ChatRead, map[string]string{"project_id": projectID, "conv_id": convID, "artifact_id": artifactID}, &out)
	return out, err
}

func (r RemoteStore) ListCheckpoints(ctx context.Context, projectID, convID string) ([]CompactionCheckpoint, error) {
	var out []CompactionCheckpoint
	err := r.call(ctx, "list_checkpoints", authz.ChatRead, map[string]string{"project_id": projectID, "conv_id": convID}, &out)
	return out, err
}

func (r RemoteStore) GetActiveCheckpoint(ctx context.Context, projectID, convID string) (*CompactionCheckpoint, error) {
	var out *CompactionCheckpoint
	err := r.call(ctx, "get_active_checkpoint", authz.ChatRead, map[string]string{"project_id": projectID, "conv_id": convID}, &out)
	return out, err
}

func (r RemoteStore) ActivateCheckpoint(ctx context.Context, projectID, convID, checkpointID string) (CompactionCheckpoint, error) {
	var out CompactionCheckpoint
	err := r.call(ctx, "activate_checkpoint", authz.ChatWrite, map[string]string{"project_id": projectID, "conv_id": convID, "checkpoint_id": checkpointID}, &out)
	return out, err
}

func (r RemoteStore) GetInstructions(ctx context.Context, userID string) (UserInstructions, error) {
	var out UserInstructions
	err := r.call(ctx, "get_instructions", authz.ChatRead, map[string]string{"user_id": userID}, &out)
	return out, err
}

func (r RemoteStore) SaveInstructions(ctx context.Context, inst UserInstructions) (UserInstructions, error) {
	var out UserInstructions
	err := r.call(ctx, "save_instructions", authz.ChatWrite, inst, &out)
	return out, err
}

func (r RemoteStore) ClearInstructionsHistory(ctx context.Context, userID string) error {
	return r.call(ctx, "clear_instructions_history", authz.ChatWrite, map[string]string{"user_id": userID}, nil)
}

func (r RemoteStore) UpsertMemory(ctx context.Context, mem MemoryRecord) (MemoryRecord, error) {
	var out MemoryRecord
	err := r.call(ctx, "upsert_memory", authz.ChatWrite, mem, &out)
	return out, err
}

func (r RemoteStore) ListMemories(ctx context.Context, projectID string, status string) ([]MemoryRecord, error) {
	var out []MemoryRecord
	err := r.call(ctx, "list_memories", authz.ChatRead, map[string]string{"project_id": projectID, "status": status}, &out)
	return out, err
}

func (r RemoteStore) SearchMemories(ctx context.Context, projectID, query string, limit int) ([]MemoryRecord, error) {
	var out []MemoryRecord
	err := r.call(ctx, "search_memories", authz.ChatRead, map[string]any{"project_id": projectID, "query": query, "limit": limit}, &out)
	return out, err
}

func (r RemoteStore) ForgetMemory(ctx context.Context, projectID, memoryID string) error {
	return r.call(ctx, "forget_memory", authz.ChatWrite, map[string]string{"project_id": projectID, "memory_id": memoryID}, nil)
}

func (r RemoteStore) GetRetentionPolicy(ctx context.Context, userID string) (RetentionPolicy, error) {
	var out RetentionPolicy
	err := r.call(ctx, "get_retention_policy", authz.ChatRead, map[string]string{"user_id": userID}, &out)
	return out, err
}

func (r RemoteStore) SaveRetentionPolicy(ctx context.Context, pol RetentionPolicy) (RetentionPolicy, error) {
	var out RetentionPolicy
	err := r.call(ctx, "save_retention_policy", authz.ChatWrite, pol, &out)
	return out, err
}

func (r RemoteStore) ApplyRetention(ctx context.Context, userID, projectID string, now time.Time) (DeleteReport, error) {
	var out DeleteReport
	err := r.call(ctx, "apply_retention", authz.ChatWrite, map[string]any{"user_id": userID, "project_id": projectID, "now": now}, &out)
	return out, err
}

func (r RemoteStore) BulkDeleteBefore(ctx context.Context, userID, projectID string, chatsBefore, memoriesBefore *time.Time) (DeleteReport, error) {
	var out DeleteReport
	err := r.call(ctx, "bulk_delete_before", authz.ChatWrite, map[string]any{
		"user_id": userID, "project_id": projectID, "chats_before": chatsBefore, "memories_before": memoriesBefore,
	}, &out)
	return out, err
}

func (r RemoteStore) ExportAll(ctx context.Context, userID, projectID string) (ExportBundle, error) {
	var out ExportBundle
	err := r.call(ctx, "export_all", authz.ChatRead, map[string]string{"user_id": userID, "project_id": projectID}, &out)
	return out, err
}

func (r RemoteStore) ImportBundle(ctx context.Context, userID string, bundle ExportBundle) error {
	return r.call(ctx, "import_bundle", authz.ChatWrite, map[string]any{"user_id": userID, "bundle": bundle}, nil)
}

func (r RemoteStore) GetOAuthCredential(ctx context.Context, userID, integrationKey string) (OAuthCredential, error) {
	var out OAuthCredential
	err := r.call(ctx, "get_oauth_credential", authz.ChatRead, map[string]string{
		"user_id":         userID,
		"integration_key": integrationKey,
	}, &out)
	return out, err
}

func (r RemoteStore) ListOAuthCredentials(ctx context.Context, userID string) ([]OAuthCredential, error) {
	var out []OAuthCredential
	err := r.call(ctx, "list_oauth_credentials", authz.ChatRead, map[string]string{
		"user_id": userID,
	}, &out)
	return out, err
}

func (r RemoteStore) UpsertOAuthCredential(ctx context.Context, cred OAuthCredential, expectedVersion int64) (OAuthCredential, error) {
	var out OAuthCredential
	err := r.call(ctx, "upsert_oauth_credential", authz.ChatWrite, map[string]any{
		"credential":       cred,
		"expected_version": expectedVersion,
	}, &out)
	return out, err
}

func (r RemoteStore) DeleteOAuthCredential(ctx context.Context, userID, integrationKey string) error {
	return r.call(ctx, "delete_oauth_credential", authz.ChatWrite, map[string]string{
		"user_id":         userID,
		"integration_key": integrationKey,
	}, nil)
}

func (r RemoteStore) GetPluginCredential(ctx context.Context, userID, key, projectID, connectorID string) (PluginCredential, error) {
	var out PluginCredential
	err := r.call(ctx, "get_plugin_credential", authz.ChatRead, map[string]string{"user_id": userID, "key": key, "project_id": projectID, "connector_id": connectorID}, &out)
	return out, err
}

func (r RemoteStore) ListPluginCredentials(ctx context.Context, userID string) ([]PluginCredential, error) {
	var out []PluginCredential
	err := r.call(ctx, "list_plugin_credentials", authz.ChatRead, map[string]string{"user_id": userID}, &out)
	return out, err
}

func (r RemoteStore) UpsertPluginCredential(ctx context.Context, cred PluginCredential, expectedVersion int64) (PluginCredential, error) {
	var out PluginCredential
	err := r.call(ctx, "upsert_plugin_credential", authz.ChatWrite, map[string]any{"credential": cred, "expected_version": expectedVersion}, &out)
	return out, err
}

func (r RemoteStore) DeletePluginCredential(ctx context.Context, userID, key, projectID, connectorID string) error {
	return r.call(ctx, "delete_plugin_credential", authz.ChatWrite, map[string]string{"user_id": userID, "key": key, "project_id": projectID, "connector_id": connectorID}, nil)
}

func (r RemoteStore) RecordUsageTurn(ctx context.Context, ev UsageTurnEvent) error {
	return r.call(ctx, "record_usage_turn", authz.ChatWrite, ev, nil)
}

func (r RemoteStore) GetUsageStats(ctx context.Context, q UsageStatsQuery) (UsageStatsReport, error) {
	var out UsageStatsReport
	err := r.call(ctx, "get_usage_stats", authz.ChatRead, q, &out)
	return out, err
}

func (r RemoteStore) ClearUsageStats(ctx context.Context, userID, projectID string) error {
	return r.call(ctx, "clear_usage_stats", authz.ChatWrite, map[string]string{
		"user_id":    userID,
		"project_id": projectID,
	}, nil)
}

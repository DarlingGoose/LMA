package chat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestToolResultInspectForAgentIsBoundedAndAuthorized(t *testing.T) {
	ctx := context.Background()
	store, err := datastore.OpenLocalStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	conv, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := store.SaveToolOutput(ctx, datastore.ToolOutputArtifact{
		ProjectID: "project", ConversationID: conv.ID, CallID: "call-1", Status: "failed",
		OutputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
		Content:      `{"result":{"isError":true,"content":[{"type":"text","text":"` + strings.Repeat("x", 20000) + `"}]}}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{}
	result, handled, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", conv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": artifact.ID, "view": "summary"})
	if err != nil || !handled || len(result) > 2048 || strings.Contains(result, strings.Repeat("x", 20000)) {
		t.Fatalf("unbounded inspect: len=%d handled=%v err=%v", len(result), handled, err)
	}
	var summary map[string]any
	if err := json.Unmarshal([]byte(result), &summary); err != nil || summary["content_format"] != "mcp_result" || summary["status"] != "failed" {
		t.Fatalf("inspect result: %s (%v)", result, err)
	}
	if _, ok := summary["output_schema"].(map[string]any); !ok {
		t.Fatalf("inspect lost output schema: %s", result)
	}
	if summary["projection"] != "model" {
		t.Fatalf("agent received wrong projection: %s", result)
	}
	if _, _, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "other", conv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": artifact.ID, "view": "summary"}); err == nil {
		t.Fatal("inspect leaked cross-user artifact")
	}
	if _, _, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", conv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": artifact.ID, "view": "summary", "path": "$.result"}); err == nil {
		t.Fatal("inspect accepted ambiguous path")
	}
}

func TestModelInspectBoundsSchemaErrorAndPreview(t *testing.T) {
	artifact := datastore.ToolOutputArtifact{
		ID: "artifact", ProjectID: "project", ConversationID: "conversation", CallID: "call",
		Status: "partial", Error: strings.Repeat("e", 2000), Content: strings.Repeat("long output ", 3000),
		OutputSchema: json.RawMessage(`{"description":"` + strings.Repeat("s", 4000) + `"}`),
	}
	model := toolResultModelSummary(artifact)
	ui := toolResultSummary(artifact)
	encoded, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > 2048 || model["output_schema_truncated"] != true || model["error_truncated"] != true || model["preview_truncated"] != true {
		t.Fatalf("model inspect exceeded budget: len=%d %+v", len(encoded), model)
	}
	if ui["projection"] != "ui" || ui["error"].(string) == model["error"].(string) {
		t.Fatal("browser and model inspect views were not separated")
	}
}

func TestToolResultJSONRejectsTrailingValues(t *testing.T) {
	for _, content := range []string{`{"result":1}{"result":2}`, `{"raw_response":"{\"id\":1}{\"id\":2}"}`} {
		path := "$"
		if strings.Contains(content, "raw_response") {
			path = "$.raw_response.id"
		}
		if _, err := selectToolResultJSON(datastore.ToolOutputArtifact{ID: "artifact", Content: content}, path, nil); err == nil {
			t.Fatalf("accepted malformed output %s", content)
		}
	}
}

func TestExpiredToolResultReferenceIsUnavailable(t *testing.T) {
	ctx := context.Background()
	store, err := datastore.OpenLocalStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	conv, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	created := time.Now().Add(-2 * time.Hour)
	expired := created.Add(time.Hour)
	artifact, err := store.SaveToolOutput(ctx, datastore.ToolOutputArtifact{
		ProjectID: "project", ConversationID: conv.ID, CallID: "call-expired", CreatedAt: created,
		ExpiresAt: &expired, Content: "temporary", Status: "finished",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetToolOutput(ctx, "project", conv.ID, artifact.ID); err != datastore.ErrNotFound {
		t.Fatalf("expired artifact retrieval: %v", err)
	}
	bundle, err := store.ExportAll(ctx, "owner", "project")
	if err != nil || len(bundle.ToolOutputs) != 0 {
		t.Fatalf("export included expired artifact: %d (%v)", len(bundle.ToolOutputs), err)
	}
	svc := &Service{}
	if _, _, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", conv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": artifact.ID, "view": "summary"}); err == nil {
		t.Fatal("agent read expired artifact")
	}
}

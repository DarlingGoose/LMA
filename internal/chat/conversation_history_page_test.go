package chat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestConversationMessagePageRecoversFullTextAndArtifactIDs(t *testing.T) {
	message := datastore.Message{
		ID: "message-1", Role: "assistant", Content: strings.Repeat("a", 4095) + "界" + "tail",
		ToolCalls: []datastore.ToolCallRecord{{ServerID: "example", ToolName: "read", ArtifactID: "artifact-1"}},
	}
	first, err := conversationMessagePage(message, 0, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if first["next_offset"] != 4095 || first["has_more"] != true {
		t.Fatalf("first page should stop at UTF-8 boundary: %+v", first)
	}
	artifacts := first["tool_artifacts"].([]map[string]string)
	if len(artifacts) != 1 || artifacts[0]["artifact_id"] != "artifact-1" {
		t.Fatalf("artifact reference missing: %+v", artifacts)
	}
	second, err := conversationMessagePage(message, first["next_offset"].(int), 4096)
	if err != nil || second["content"] != "界tail" || second["has_more"] != false {
		t.Fatalf("second page did not complete the message: %+v, %v", second, err)
	}
	if _, err := conversationMessagePage(message, 4096, 4096); err == nil {
		t.Fatal("mid-rune offset accepted")
	}
}

func TestHistoryToolsPageMessageAndPastArtifact(t *testing.T) {
	ctx := context.Background()
	store, err := datastore.OpenLocalStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	current, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	past, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	message, err := store.AppendMessage(ctx, datastore.Message{ProjectID: "project", ConversationID: past.ID, Role: "assistant", Content: strings.Repeat("detail ", 900)})
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := store.SaveToolOutput(ctx, datastore.ToolOutputArtifact{ProjectID: "project", ConversationID: past.ID, CallID: "call", Content: "original tool data", Status: "finished"})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{}
	readConversation := allowedToolSpec{ServerID: "lma_chat", ToolName: "read_conversation"}
	listing, _, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", current.ID, "", false, false, readConversation, map[string]any{"conversation_id": past.ID})
	if err != nil || !strings.Contains(listing, "message_id="+message.ID) || !strings.Contains(listing, "more available via message_id") {
		t.Fatalf("history listing lost paging pointer: %q, %v", listing, err)
	}
	customListing, _, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", current.ID, "", false, false, readConversation, map[string]any{"conversation_id": past.ID, "preview_bytes": float64(4096)}, 16384)
	if err != nil || !strings.Contains(customListing, strings.Repeat("detail ", 500)) {
		t.Fatalf("context-sized preview was not delivered: %q, %v", customListing, err)
	}
	if _, _, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", current.ID, "", false, false, readConversation, map[string]any{"conversation_id": past.ID, "preview_bytes": float64(8192)}, 16384); err == nil {
		t.Fatal("preview exceeded the active context limit")
	}
	pageRaw, _, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", current.ID, "", false, false, readConversation, map[string]any{"conversation_id": past.ID, "message_id": message.ID, "byte_limit": float64(4096)})
	if err != nil {
		t.Fatal(err)
	}
	var page map[string]any
	if json.Unmarshal([]byte(pageRaw), &page) != nil || page["has_more"] != true || page["next_offset"] != float64(4096) {
		t.Fatalf("history page: %s", pageRaw)
	}
	readArtifact := allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}
	result, _, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", current.ID, "", false, false, readArtifact, map[string]any{"conversation_id": past.ID, "artifact_id": artifact.ID, "limit": float64(4096)})
	if err != nil || !strings.Contains(result, "original tool data") {
		t.Fatalf("past artifact unavailable: %s, %v", result, err)
	}
	if _, _, err := svc.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "other", current.ID, "", false, false, readArtifact, map[string]any{"conversation_id": past.ID, "artifact_id": artifact.ID}); err == nil {
		t.Fatal("cross-owner artifact read was allowed")
	}
}

func TestBoundedUTF8Prefix(t *testing.T) {
	text, truncated := boundedUTF8Prefix("a界b", 2)
	if text != "a" || !truncated {
		t.Fatalf("invalid UTF-8 prefix: %q, %v", text, truncated)
	}
}

func TestHistoryReadLimitsFollowContext(t *testing.T) {
	for _, tc := range []struct {
		context, previewDefault, previewMax, pageDefault, pageMax int
	}{
		{4096, 512, 1024, 1024, 2048},
		{16384, 2048, 4096, 4096, 8192},
		{32768, 4096, 8192, 8192, 16384},
		{65536, 8192, 16384, 16384, 32768},
	} {
		previewDefault, previewMax, pageDefault, pageMax := historyReadLimits(tc.context)
		if previewDefault != tc.previewDefault || previewMax != tc.previewMax || pageDefault != tc.pageDefault || pageMax != tc.pageMax {
			t.Errorf("context %d: got %d/%d, %d/%d", tc.context, previewDefault, previewMax, pageDefault, pageMax)
		}
	}
}

package chat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/mcp"
)

func TestToolResultEnvelopeNormalizesCommandHTTPAndMCP(t *testing.T) {
	command := mcp.CallResponse{ServerID: "shell", ToolName: "run", Truncated: true,
		Result: mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": "partial"}}}}
	http := mcp.CallResponse{ServerID: "catalog", ToolName: "search", RawResponse: `{"items":[{"id":"001"}]}`,
		Result: mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": `{"items":[{"id":"001"}]}`}}, StructuredContent: map[string]any{"items": []any{map[string]any{"id": "001"}}}}}
	remote := mcp.CallResponse{ServerID: "remote", ToolName: "lookup",
		Result: mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": "unavailable"}}, IsError: true}}
	for _, tc := range []struct {
		name, status string
		response     mcp.CallResponse
		structured   bool
		raw          bool
		truncated    bool
		appError     bool
	}{
		{"command", "partial", command, false, false, true, false},
		{"http", "finished", http, true, true, false, false},
		{"mcp", "failed", remote, false, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire, err := json.Marshal(tc.response)
			if err != nil {
				t.Fatal(err)
			}
			artifact := datastore.ToolOutputArtifact{ID: "artifact", Status: tc.status, Content: string(wire)}
			summary := toolResultSummary(artifact)
			envelope := summary["result_envelope"].(map[string]any)
			if envelope["version"] != 1 || envelope["kind"] != "tool_call" || envelope["structured_content_available"] != tc.structured || envelope["original_response_available"] != tc.raw || envelope["source_truncated"] != tc.truncated || envelope["application_error"] != tc.appError {
				t.Fatalf("wrong envelope: %+v", envelope)
			}
			if _, ok := envelope["content"].(string); ok {
				t.Fatal("inspect included full tool content")
			}
		})
	}
	if got := toolResultEnvelope(`{"result":1}{"result":2}`); got["kind"] != "malformed_json" {
		t.Fatalf("malformed result treated as valid: %+v", got)
	}
	longType, _ := json.Marshal(mcp.CallResponse{Result: mcp.CallToolResult{Content: []map[string]any{{"type": strings.Repeat("x", 10000)}}}})
	boundedType := toolResultEnvelope(string(longType))["content_types"].([]string)[0]
	if len(boundedType) != 32 {
		t.Fatalf("untrusted content type was not bounded: %d", len(boundedType))
	}
}

func TestPartialToolResultReceiptAndRetrieval(t *testing.T) {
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
	response := mcp.CallResponse{ServerID: "shell", ToolName: "run", Truncated: true,
		Result: mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": strings.Repeat("output ", 1000)}}}}
	wire, _ := json.Marshal(response)
	if !toolResultSourceTruncated(string(wire)) {
		t.Fatal("truncated source was not recognized")
	}
	receipt, id, err := compactToolOutput(ctx, store, "project", conv.ID, "call", "shell/run", "partial", "", string(wire), 1024)
	if err != nil || id == "" || !strings.Contains(receipt, "partial") {
		t.Fatalf("partial receipt missing: %q (%v)", receipt, err)
	}
	service := &Service{}
	inspect, handled, err := service.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", conv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": id, "view": "summary"})
	if err != nil || !handled || !strings.Contains(inspect, `"source_truncated":true`) || !strings.Contains(inspect, `"status":"partial"`) {
		t.Fatalf("partial retrieval: %s (%v)", inspect, err)
	}
	stored, err := store.GetToolOutput(ctx, "project", conv.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	page, err := toolResultPage(stored, 0, 64)
	if err != nil || page["status"] != "partial" || page["source_truncated"] != true || page["projection"] != "page" {
		t.Fatalf("partial page: %+v (%v)", page, err)
	}
}

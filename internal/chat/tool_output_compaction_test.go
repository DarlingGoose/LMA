package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestLargeToolOutputStoredAndRetrieved(t *testing.T) {
	dir := t.TempDir()
	store, err := datastore.OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner", Title: "tool output"})
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.Repeat("important original tool bytes\n", 300)
	receipt, id, err := compactToolOutput(ctx, store, "project", conv.ID, "call-1", "shell", "finished", "", raw, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || strings.Contains(receipt, raw) || !strings.Contains(receipt, "finished") || !strings.Contains(receipt, id) {
		t.Fatalf("bad receipt %q", receipt)
	}
	got, err := store.GetToolOutput(ctx, "project", conv.ID, id)
	if err != nil || got.Content != raw || got.Status != "finished" || got.CallID != "call-1" {
		t.Fatalf("output not recoverable: %+v %v", got, err)
	}
	service := &Service{}
	result, handled, err := service.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", conv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": id, "offset": float64(0), "limit": float64(32)})
	if err != nil || !handled {
		t.Fatalf("model retrieval failed: %v handled=%v", err, handled)
	}
	var page struct {
		Content    string `json:"content"`
		NextOffset int    `json:"next_offset"`
		HasMore    bool   `json:"has_more"`
	}
	if err := json.Unmarshal([]byte(result), &page); err != nil || page.Content != raw[:32] || page.NextOffset != 32 || !page.HasMore {
		t.Fatalf("bad retrieval page: %s (%v)", result, err)
	}
	otherConv, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner", Title: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", otherConv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": id}); err == nil {
		t.Fatal("cross-conversation result exposed")
	}
	if _, _, err := service.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "other-member", conv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": id}); err == nil {
		t.Fatal("conversation owner's tool output exposed to another member")
	}
	if _, err := store.GetToolOutput(ctx, "other", conv.ID, id); err == nil {
		t.Fatal("cross-project output exposed")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := datastore.OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err = reopened.GetToolOutput(ctx, "project", conv.ID, id)
	if err != nil || got.Content != raw {
		t.Fatalf("output lost after restart: %v", err)
	}
	failedRaw := `{"exit_code":7,"stderr":"permission denied","stdout":"` + strings.Repeat("details ", 300) + `"}`
	failureReceipt, failureID, err := compactToolOutput(ctx, reopened, "project", conv.ID, "call-2", "shell", "failed", "permission denied", failedRaw, 1024)
	if err != nil || !strings.Contains(failureReceipt, "failed") || !strings.Contains(failureReceipt, "permission denied") {
		t.Fatalf("failed execution receipt lost: %q %v", failureReceipt, err)
	}
	failed, err := reopened.GetToolOutput(ctx, "project", conv.ID, failureID)
	if err != nil || failed.Status != "failed" || failed.Error != "permission denied" || failed.Content != failedRaw || failed.ExitCode == nil || *failed.ExitCode != 7 {
		t.Fatalf("failed output lost: %+v %v", failed, err)
	}
	bundle, err := reopened.ExportAll(ctx, "owner", "project")
	if err != nil || len(bundle.ToolOutputs) != 2 {
		t.Fatalf("export lost tool artifacts: %d %v", len(bundle.ToolOutputs), err)
	}
}

func TestModerateToolOutputStaysInlineWhenContextAllows(t *testing.T) {
	raw := strings.Repeat("Sasha Sloan discography and popular tracks. ", 180)
	inline, artifactID, err := compactToolOutput(context.Background(), nil, "project", "conversation", "call", "web/fetch", "finished", "", raw, 16384)
	if err != nil || artifactID != "" || inline != raw {
		t.Fatalf("moderate fetched page was unnecessarily hidden: artifact=%q error=%v", artifactID, err)
	}
}

func TestProjectedToolResultPreviewAndJSONPaging(t *testing.T) {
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
	const id = "001234567890123456789"
	raw := `{"results":{"songs":{"data":[{"id":"` + id + `","attributes":{"name":"Fixture Song","artistName":"IA"}},{"id":"other"}]}}}`
	toolOut, _ := json.Marshal(map[string]any{
		"result":       map[string]any{"structuredContent": map[string]any{"items": []any{map[string]any{"id": id, "title": "Fixture Song", "artist": "IA"}}}},
		"raw_response": raw,
	})
	if modelOnly := modelOnlyToolResult(string(toolOut)); strings.Contains(modelOnly, "raw_response") || !strings.Contains(modelOnly, id) {
		t.Fatalf("unsaved chat result did not keep projection separate: %q", modelOnly)
	}
	receipt, artifactID, err := compactToolOutput(ctx, store, "project", conv.ID, "search-1", "cider/search", "finished", "", string(toolOut), 4096)
	if err != nil || artifactID == "" || !strings.Contains(receipt, id) || strings.Contains(receipt, "raw_response") {
		t.Fatalf("bad projected receipt: %q, %v", receipt, err)
	}
	if got := fitArtifactReceipt(receipt, artifactID, 60, ""); got == "" || !strings.Contains(got, artifactID) {
		t.Fatalf("fitting lost artifact ID: %q", got)
	}
	service := &Service{}
	page, handled, err := service.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", conv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": artifactID, "path": "$.raw_response.results.songs.data", "offset": float64(0), "limit": float64(1)})
	if err != nil || !handled {
		t.Fatalf("JSON retrieval failed: %v", err)
	}
	var result struct {
		Records    []map[string]any `json:"records"`
		NextOffset int              `json:"next_offset"`
		HasMore    bool             `json:"has_more"`
	}
	if err := json.Unmarshal([]byte(page), &result); err != nil || len(result.Records) != 1 || result.Records[0]["id"] != id || result.NextOffset != 1 || !result.HasMore {
		t.Fatalf("bad JSON page: %s (%v)", page, err)
	}
	if _, _, err := service.invokeBuiltInHistoryOrMemoryTool(ctx, store, "project", "owner", conv.ID, "", false, false,
		allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}, map[string]any{"artifact_id": artifactID, "path": "$.raw_response.results.missing"}); err == nil {
		t.Fatal("missing JSON path succeeded")
	}
}

func TestToolOutputUsesRemainingInlineBudget(t *testing.T) {
	store, err := datastore.OpenLocalStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	// A 300-token result fits the old 1,024-token fixed threshold, but should
	// be stored when only about 64 tokens remain for this tool response.
	receipt, id, err := compactToolOutput(ctx, store, "project", conv.ID, "call-budget", "search", "finished", "", strings.Repeat("catalog result ", 300), 256)
	if err != nil || id == "" || !strings.Contains(receipt, id) {
		t.Fatalf("small-context result was cut without retrieval: %q %v", receipt, err)
	}
}

func TestToolResultOriginFollowsSelectedDeviceAndPersists(t *testing.T) {
	origin := toolResultOriginForCall(allowedToolSpec{
		ConnectorID: "default", ServerID: "cider", ToolName: "search_songs",
		OutputSchema:  json.RawMessage(`{"type":"object"}`),
		DeviceTargets: map[string]string{"studio": "studio-connector"},
	}, map[string]any{"device": "Studio"})
	if origin.ConnectorID != "studio-connector" {
		t.Fatalf("wrong device origin: %+v", origin)
	}
	if len(origin.OutputSchema) != 0 {
		t.Fatal("stored output schema from a different device")
	}
	dir := t.TempDir()
	store, err := datastore.OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	_, id, err := compactToolOutput(ctx, store, "project", conv.ID, "call", "cider/search_songs", "finished", "", strings.Repeat("catalog ", 300), 256, origin)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := datastore.OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	artifact, err := reopened.GetToolOutput(ctx, "project", conv.ID, id)
	if err != nil || artifact.ConnectorID != origin.ConnectorID || artifact.ServerID != origin.ServerID || artifact.ToolName != origin.ToolName {
		t.Fatalf("source identity lost: %+v %v", artifact, err)
	}
	service := &Service{}
	if err := service.authorizeToolResultArtifact(ctx, "owner", artifact); err == nil {
		t.Fatal("remote artifact allowed without a grant store")
	}
}

func TestLegacyToolResultChecksSavedCallProvenance(t *testing.T) {
	store, err := datastore.OpenLocalStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.AppendMessage(ctx, datastore.Message{ProjectID: "project", ConversationID: conv.ID, Role: "assistant",
		ToolCalls: []datastore.ToolCallRecord{{CallID: "old-call", ConnectorID: "remote", ServerID: "cider", ToolName: "search"}}})
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{}
	legacy := datastore.ToolOutputArtifact{ProjectID: "project", ConversationID: conv.ID, CallID: "old-call"}
	if err := service.authorizeStoredToolResultArtifact(ctx, store, "owner", legacy); err == nil {
		t.Fatal("legacy remote result bypassed current permissions")
	}
	legacy.CallID = "unknown"
	if err := service.authorizeStoredToolResultArtifact(ctx, store, "owner", legacy); err != nil {
		t.Fatalf("unattributed owner-only legacy result denied: %v", err)
	}
}

func TestCiderSearchResultIDSurvivesOffloadAndPlayback(t *testing.T) {
	const id = "00012345678901234567890"
	played := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/search":
			_, _ = w.Write([]byte(`{"results":{"songs":{"data":[{"id":"` + id + `","attributes":{"name":"Fixture Song","artistName":"IA","description":"` + strings.Repeat("details ", 5000) + `"}}]}}}`))
		case "/play":
			var body struct {
				ID string `json:"id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			played = body.ID
			_, _ = w.Write([]byte(`{"playing":true,"id":"` + id + `"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	manifest := fmt.Sprintf(`version: 1
id: cider_fixture
kind: http
enabled: true
base_url: %s
tools:
  - name: search_songs
    method: GET
    path: /search
    read_only: true
    response:
      path: results.songs.data
      fields: {id: id, title: attributes.name, artist: attributes.artistName}
      limit: 8
  - name: play_song
    method: POST
    path: /play
    body: {id: "{{id}}"}
    parameters:
      id: {type: string, required: true}
`, server.URL)
	plugin, err := plugins.ParseYAML(manifest)
	if err != nil {
		t.Fatal(err)
	}
	runner := plugins.NewCommandRunner([]plugins.Plugin{plugin}, nil)
	search, err := runner.CallMCP(context.Background(), "cider_fixture", "search_songs", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(search.RawResponse, id) {
		t.Fatal("raw response lost exact catalog ID")
	}
	if projected, _ := search.Result.Content[0]["text"].(string); !strings.Contains(projected, id) || strings.Contains(projected, "details") {
		t.Fatalf("bad projected result: %q", projected)
	}
	store, err := datastore.OpenLocalStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(search)
	receipt, artifactID, err := compactToolOutput(ctx, store, "project", conv.ID, "search-call", "cider_fixture/search_songs", "finished", "", string(wire), 4096)
	if err != nil || artifactID == "" || !strings.Contains(receipt, id) {
		t.Fatalf("search receipt lost ID: %q %v", receipt, err)
	}
	page, err := selectToolResultJSON(datastore.ToolOutputArtifact{ID: artifactID, Content: string(wire)}, "$.raw_response.results.songs.data[0].id", nil)
	if err != nil || !strings.Contains(page, id) {
		t.Fatalf("retrieval lost ID: %q %v", page, err)
	}
	for _, tool := range runner.MCPSummaries()[0].Tools {
		if tool.Name == "play_song" && !tool.RequireConfirmation {
			t.Fatal("playback mutation lacks approval")
		}
	}
	if _, err := runner.CallMCP(ctx, "cider_fixture", "play_song", map[string]any{"id": id}); err != nil {
		t.Fatal(err)
	}
	if played != id {
		t.Fatalf("playback used %q, want exact ID %q", played, id)
	}
}

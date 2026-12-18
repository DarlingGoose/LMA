package datastore

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestWidgetBlockSurvivesLocalMessageReload(t *testing.T) {
	key, err := GenerateKeyFile(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store, err := OpenLocalStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, Conversation{ProjectID: "project-a", OwnerUserID: "user-a", Title: "Widgets"})
	if err != nil {
		t.Fatal(err)
	}
	block := WidgetBlock{InstanceID: "instance-a", ConnectorID: "connector-a", PluginID: "gpu", WidgetID: "load", Revision: 3, Mode: "snapshot", Label: "GPU load", Snapshot: map[string]WidgetSourceSnapshot{"current": {Data: map[string]any{"percent": 42}, Timestamp: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}}}
	composed := ComposedUIBlock{ID: "composition-a", Title: "GPU overview", Components: []ComposedUIComponent{{Type: "widget", Widget: &block}}}
	if _, err = store.AppendMessage(ctx, Message{ConversationID: conv.ID, ProjectID: "project-a", TurnID: "turn-a", Role: "assistant", Content: "GPU load", WidgetBlocks: []WidgetBlock{block}, ComposedUI: []ComposedUIBlock{composed}, PluginSuggestions: []json.RawMessage{json.RawMessage(`{"query":"music","plugins":[{"slug":"cider"}]}`)}, PluginDrafts: []json.RawMessage{json.RawMessage(`{"slug":"video-skill","yaml_manifest":"version: 1"}`)}}); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenLocalStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	messages, err := store.ListMessages(ctx, "project-a", conv.ID)
	if err != nil || len(messages) != 1 || len(messages[0].WidgetBlocks) != 1 || messages[0].WidgetBlocks[0].Snapshot["current"].Data == nil {
		t.Fatalf("widget block lost after reload: %+v, %v", messages, err)
	}
	if len(messages[0].PluginSuggestions) != 1 || len(messages[0].PluginDrafts) != 1 {
		t.Fatalf("plugin cards lost after reload: %+v", messages[0])
	}
	if len(messages[0].ComposedUI) != 1 || messages[0].ComposedUI[0].Components[0].Widget == nil {
		t.Fatalf("composed UI lost after reload: %+v", messages[0])
	}
}

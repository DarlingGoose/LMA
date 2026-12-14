package datastore

import (
	"context"
	"encoding/json"
	"testing"
)

func TestLocalToolOutputSchemaPersists(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	store, err := OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := store.CreateConversation(ctx, Conversation{ProjectID: "project", OwnerUserID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	schema := json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)
	artifact, err := store.SaveToolOutput(ctx, ToolOutputArtifact{ProjectID: "project", ConversationID: conv.ID, CallID: "call", Content: `{"id":"001"}`, Status: "finished", OutputSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.GetToolOutput(ctx, "project", conv.ID, artifact.ID)
	if err != nil || string(got.OutputSchema) != string(schema) {
		t.Fatalf("schema lost after restart: %s (%v)", got.OutputSchema, err)
	}
	if _, err := reopened.SaveToolOutput(ctx, ToolOutputArtifact{ProjectID: "project", ConversationID: conv.ID, CallID: "bad", OutputSchema: json.RawMessage(`{"type":`)}); err != ErrInvalidInput {
		t.Fatalf("malformed schema accepted: %v", err)
	}
}

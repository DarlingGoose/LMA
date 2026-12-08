package datastore

import (
	"context"
	"sync"
	"testing"
)

func TestLocalCheckpointConcurrencyAndRollback(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, Conversation{ProjectID: "project-1", OwnerUserID: "user-1", Title: "test"})
	if err != nil {
		t.Fatal(err)
	}
	firstMsg, err := store.AppendMessage(ctx, Message{ConversationID: conv.ID, ProjectID: "project-1", TurnID: "turn-1", Role: "user", Content: "original history"})
	if err != nil {
		t.Fatal(err)
	}
	secondMsg, err := store.AppendMessage(ctx, Message{ConversationID: conv.ID, ProjectID: "project-1", TurnID: "turn-1", Role: "assistant", Content: "original answer"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.SaveCheckpoint(ctx, CompactionCheckpoint{ConversationID: conv.ID, ProjectID: "project-1", CoveredUntilMessageID: firstMsg.ID, Summary: "first", SourceMessageIDs: []string{firstMsg.ID}, Strategy: "extractive_v1"})
	if err != nil {
		t.Fatal(err)
	}
	const workers = 16
	var wg sync.WaitGroup
	results := make(chan CompactionCheckpoint, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cp, saveErr := store.SaveCheckpoint(ctx, CompactionCheckpoint{ConversationID: conv.ID, ProjectID: "project-1", CoveredUntilMessageID: secondMsg.ID, Summary: "second", ParentCheckpointID: first.ID})
			if saveErr != nil {
				t.Error(saveErr)
			}
			results <- cp
		}()
	}
	wg.Wait()
	close(results)
	var second CompactionCheckpoint
	for cp := range results {
		if second.ID == "" {
			second = cp
		}
		if cp.ID != second.ID || cp.Version != 2 {
			t.Fatalf("concurrent checkpoint diverged: %+v versus %+v", cp, second)
		}
	}
	active, err := store.GetActiveCheckpoint(ctx, "project-1", conv.ID)
	if err != nil || active == nil || active.ID != second.ID {
		t.Fatalf("wrong active checkpoint: %+v %v", active, err)
	}
	if _, err := store.ActivateCheckpoint(ctx, "project-1", conv.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	active, err = store.GetActiveCheckpoint(ctx, "project-1", conv.ID)
	if err != nil || active == nil || active.ID != first.ID || active.SourceMessageIDs[0] != firstMsg.ID {
		t.Fatalf("rollback lost snapshot metadata: %+v %v", active, err)
	}
	cps, err := store.ListCheckpoints(ctx, "project-1", conv.ID)
	if err != nil || len(cps) != 2 {
		t.Fatalf("snapshots lost on rollback: %d %v", len(cps), err)
	}
	msgs, err := store.ListMessages(ctx, "project-1", conv.ID)
	if err != nil || len(msgs) != 2 || msgs[0].Content != "original history" {
		t.Fatalf("raw history changed: %+v %v", msgs, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	active, err = reopened.GetActiveCheckpoint(ctx, "project-1", conv.ID)
	if err != nil || active == nil || active.ID != first.ID {
		t.Fatalf("rollback did not survive restart: %+v %v", active, err)
	}
}

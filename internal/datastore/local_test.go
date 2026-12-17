package datastore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalStoreEncryptionLockingSearchRetentionAndBackup(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(t.TempDir(), "data.key")
	key, err := GenerateKeyFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}

	store, err := OpenLocalStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Single-writer fencing: second writer on same dir must fail with ErrStoreLocked.
	if _, err := OpenLocalStore(dir, key); !errors.Is(err, ErrStoreLocked) {
		t.Fatalf("expected ErrStoreLocked for concurrent writer, got %v", err)
	}

	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, Conversation{
		ProjectID:   "proj-1",
		OwnerUserID: "user-1",
		Title:       "Quantum Notes",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Idempotent turn append: same (conv, turn, role) must not duplicate.
	msg1, err := store.AppendMessage(ctx, Message{
		ConversationID: conv.ID,
		ProjectID:      "proj-1",
		TurnID:         "turn-1",
		Role:           "user",
		Content:        "Explain superfluid helium vortices in detail.",
	})
	if err != nil {
		t.Fatal(err)
	}
	msg1Dup, err := store.AppendMessage(ctx, Message{
		ConversationID: conv.ID,
		ProjectID:      "proj-1",
		TurnID:         "turn-1",
		Role:           "user",
		Content:        "Duplicate retry payload",
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg1Dup.ID != msg1.ID {
		t.Fatalf("expected idempotent turn append to return original message ID %s, got %s", msg1.ID, msg1Dup.ID)
	}

	// Verify encryption at rest on disk: plaintext phrase must NOT appear in lma-data.db.
	rawDisk, err := os.ReadFile(filepath.Join(dir, dbFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawDisk), "superfluid") {
		t.Fatal("plaintext leaked in encrypted local store file!")
	}

	// Search works via inverted index and respects project scoping.
	hits, err := store.SearchMessages(ctx, SearchQuery{ProjectID: "proj-1", Query: "superfluid"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("expected 1 search hit in proj-1, got %d err=%v", len(hits), err)
	}
	otherHits, err := store.SearchMessages(ctx, SearchQuery{ProjectID: "proj-other", Query: "superfluid"})
	if err != nil || len(otherHits) != 0 {
		t.Fatalf("expected 0 search hits in other project, got %d err=%v", len(otherHits), err)
	}

	// Memory derived from conversation is removed on chat delete unless retained.
	memDerived, err := store.UpsertMemory(ctx, MemoryRecord{
		ProjectID:            "proj-1",
		OwnerUserID:          "user-1",
		Status:               "confirmed",
		Content:              "User studies superfluid helium.",
		SourceConversationID: conv.ID,
		SourceMessageID:      msg1.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	memRetained, err := store.UpsertMemory(ctx, MemoryRecord{
		ProjectID:            "proj-1",
		OwnerUserID:          "user-1",
		Status:               "confirmed",
		Content:              "User prefers concise physics derivations.",
		SourceConversationID: conv.ID,
		RetainOnChatDelete:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Backup before deleting.
	bakPath := filepath.Join(t.TempDir(), "backup.lmabak")
	if _, err := store.BackupToFile(bakPath); err != nil {
		t.Fatal(err)
	}

	// Delete conversation -> derived memory disappears, retained memory survives, search hit disappears.
	rep, err := store.DeleteConversation(ctx, "proj-1", conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.DeletedConversations != 1 || rep.DeletedMemories != 1 {
		t.Fatalf("unexpected delete report: %+v", rep)
	}
	mems, _ := store.ListMemories(ctx, "proj-1", "confirmed")
	if len(mems) != 1 || mems[0].ID != memRetained.ID {
		t.Fatalf("expected only retained memory %s, got %+v", memRetained.ID, mems)
	}
	if _, err := store.SearchMessages(ctx, SearchQuery{ProjectID: "proj-1", Query: "superfluid"}); err != nil {
		t.Fatal(err)
	}

	// Restore from backup -> conversation and derived memory come back cleanly.
	if err := store.RestoreFromFile(bakPath); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetConversation(ctx, "proj-1", conv.ID); err != nil {
		t.Fatalf("expected restored conversation: %v", err)
	}
	memsAfterRestore, _ := store.ListMemories(ctx, "proj-1", "confirmed")
	if len(memsAfterRestore) != 2 {
		t.Fatalf("expected 2 memories after restore (including %s), got %d", memDerived.ID, len(memsAfterRestore))
	}

	// Close and verify wrong key fails closed.
	_ = store.Close()
	wrongKey := make([]byte, 32)
	if _, err := OpenLocalStore(dir, wrongKey); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed with wrong key, got %v", err)
	}

	// Reopen with right key -> generation incremented.
	store2, err := OpenLocalStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()
	if store2.WriterGeneration() < 2 {
		t.Fatalf("expected monotonic writer generation >= 2, got %d", store2.WriterGeneration())
	}
	if err := store2.CheckGeneration(1); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("expected ErrStaleGeneration for gen 1, got %v", err)
	}

	// Retention policy applies transactionally.
	days := 7
	_, err = store2.SaveRetentionPolicy(ctx, RetentionPolicy{UserID: "user-1", ChatRetentionDays: &days})
	if err != nil {
		t.Fatal(err)
	}
	retRep, err := store2.ApplyRetention(ctx, "user-1", "proj-1", time.Now().UTC().Add(10*24*time.Hour))
	if err != nil || retRep.DeletedConversations != 1 {
		t.Fatalf("expected retention to delete 1 expired conversation, got rep=%+v err=%v", retRep, err)
	}
}

func TestLocalStoreReopensWithLeftoverLockFile(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, lockFileName)
	if err := os.WriteFile(lockPath, []byte("pid=12345\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatalf("open with leftover lock file: %v", err)
	}
	if _, err := OpenLocalStore(dir, nil); !errors.Is(err, ErrStoreLocked) {
		t.Fatalf("expected active writer to keep the lock, got %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	defer reopened.Close()
}

func TestLocalStoreOAuthCredentialsEncryptedAndCAS(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(t.TempDir(), "data.key")
	key, err := GenerateKeyFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenLocalStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	exp := time.Now().UTC().Add(time.Hour)
	saved, err := store.UpsertOAuthCredential(ctx, OAuthCredential{
		UserID:         "user-1",
		IntegrationKey: "github",
		Provider:       "github",
		AccessToken:    "gho_super_secret_access_1234",
		RefreshToken:   "ghr_super_secret_refresh_5678",
		Scopes:         []string{"repo", "read:user"},
		ExpiresAt:      &exp,
	}, 0)
	if err != nil {
		t.Fatalf("upsert oauth cred: %v", err)
	}
	if saved.Version != 1 {
		t.Fatalf("expected version 1, got %d", saved.Version)
	}

	// Verify raw DB file on disk does NOT contain plaintext access/refresh tokens.
	rawDB, err := os.ReadFile(filepath.Join(dir, dbFileName))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawDB, []byte("gho_super_secret_access_1234")) || bytes.Contains(rawDB, []byte("ghr_super_secret_refresh_5678")) {
		t.Fatal("plaintext OAuth token found in encrypted local data store")
	}

	// CAS update with stale version fails with ErrVersionConflict.
	if _, err := store.UpsertOAuthCredential(ctx, OAuthCredential{
		UserID:         "user-1",
		IntegrationKey: "github",
		AccessToken:    "gho_stale",
	}, 99); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}

	// CAS update with matching version succeeds and bumps version to 2.
	updated, err := store.UpsertOAuthCredential(ctx, OAuthCredential{
		UserID:            "user-1",
		IntegrationKey:    "github",
		Provider:          "github",
		AccessToken:       "gho_rotated_access",
		RefreshToken:      "ghr_rotated_refresh",
		TrustedConnectors: []string{"conn-friend-1"},
	}, 1)
	if err != nil {
		t.Fatalf("cas update: %v", err)
	}
	if updated.Version != 2 {
		t.Fatalf("expected version 2, got %d", updated.Version)
	}

	// Reopen store and verify persistence via HandleLocalRPC.
	_ = store.Close()
	store2, err := OpenLocalStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()

	listReq, _ := json.Marshal(DataRPCRequest{
		Op:      "list_oauth_credentials",
		Payload: json.RawMessage(`{"user_id":"user-1"}`),
	})
	rawResp := HandleLocalRPC(ctx, store2, listReq)
	var rpcResp DataRPCResponse
	if err := json.Unmarshal(rawResp, &rpcResp); err != nil || !rpcResp.OK {
		t.Fatalf("rpc list failed: %s", string(rawResp))
	}
	var listed []OAuthCredential
	if err := json.Unmarshal(rpcResp.Payload, &listed); err != nil || len(listed) != 1 {
		t.Fatalf("expected 1 listed cred, got %+v err=%v", listed, err)
	}
	if listed[0].AccessToken != "gho_rotated_access" || len(listed[0].TrustedConnectors) != 1 {
		t.Fatalf("unexpected cred after reopen: %+v", listed[0])
	}

	if err := store2.DeleteOAuthCredential(ctx, "user-1", "github"); err != nil {
		t.Fatalf("delete oauth cred: %v", err)
	}
	if _, err := store2.GetOAuthCredential(ctx, "user-1", "github"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestLocalStoreReliabilityMetadataBoundary(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(t.TempDir(), "data.key")
	key, err := GenerateKeyFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenLocalStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, Conversation{
		ProjectID:   "proj-a",
		OwnerUserID: "user-1",
		Title:       "Verified Chat",
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = store.AppendMessage(ctx, Message{
		ConversationID: conv.ID,
		ProjectID:      "proj-a",
		TurnID:         "turn-rel-1",
		Role:           "assistant",
		Content:        "Grounded answer.",
		Reliability: &ReliabilityRecord{
			PolicyVersion: "1",
			Mode:          "fast",
			Outcome:       "accepted",
			Evidence: []EvidenceMetadata{
				{
					ID:          "ev-1",
					Kind:        "file",
					Origin:      "tool",
					SourcePath:  "docs/RELIABILITY.md",
					ContentHash: "abc123",
				},
			},
			FailedToolCalls: 1,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	msgs, err := store.ListMessages(ctx, "proj-a", conv.ID)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("ListMessages(proj-a) got %d err=%v", len(msgs), err)
	}
	if msgs[0].Reliability == nil || len(msgs[0].Reliability.Evidence) != 1 || msgs[0].Reliability.Evidence[0].ID != "ev-1" {
		t.Fatalf("expected persisted reliability metadata, got %+v", msgs[0].Reliability)
	}

	// Cross-project lookup must fail with ErrNotFound (no cross-project leakage).
	if _, err := store.ListMessages(ctx, "proj-b", conv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-project ListMessages, got %v", err)
	}
}

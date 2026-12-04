package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestLocalPrivateDataStoreTwoPodZeroHostedLeakAndOfflineSemantics(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "data-pod-a", sessionSecret, peerSecret, 60)
	podB, urlB := startMCPRegistryPod(t, dsn, "data-pod-b", sessionSecret, peerSecret, 60)

	aliceID, aliceConnID, aliceConnTok, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_data", "AliceDataPass!2026")
	bobID, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_data", "BobDataPass!2026")

	// Provision Alice's personal workspace and Default project.
	_, aliceDefProj, err := podA.Workspaces.Store.EnsurePersonalWorkspace(context.Background(), aliceID)
	if err != nil {
		t.Fatal(err)
	}

	// Open an encrypted LocalStore on Alice's device and connect it to Pod A.
	storageDir := filepath.Join(t.TempDir(), "alice-local")
	keyPath := filepath.Join(t.TempDir(), "alice.key")
	key, err := datastore.GenerateKeyFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	ls, err := datastore.OpenLocalStore(storageDir, key)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()

	connectedA := make(chan int64, 2)
	agentA, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       aliceConnID,
		Token:             aliceConnTok,
		DeviceName:        "alice-data-device",
		DataStore:         ls,
		Capacity:          4,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(g int64) { connectedA <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	go func() { _ = agentA.Run(ctxA) }()
	<-connectedA

	httpClient := &http.Client{Timeout: 10 * time.Second}
	doJSON := func(method, url string, cookies []*http.Cookie, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, url, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	// 1. Switching to local mode without explicit confirmation is rejected.
	status, _ := doJSON(http.MethodPut, urlA+"/v1/storage/mode", aliceCookies, map[string]any{
		"mode":              "local",
		"connector_id":      aliceConnID,
		"confirm_migration": false,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("unconfirmed storage mode switch status=%d, want 400", status)
	}

	// Bob cannot bind Alice's connector as his own local store.
	status, _ = doJSON(http.MethodPut, urlB+"/v1/storage/mode", bobCookies, map[string]any{
		"mode":              "local",
		"connector_id":      aliceConnID,
		"confirm_migration": true,
	})
	if status != http.StatusForbidden {
		t.Fatalf("bob binding alice connector status=%d, want 403", status)
	}

	// Alice explicitly enables local mode.
	status, body := doJSON(http.MethodPut, urlA+"/v1/storage/mode", aliceCookies, map[string]any{
		"mode":              "local",
		"connector_id":      aliceConnID,
		"confirm_migration": true,
	})
	if status != http.StatusOK {
		t.Fatalf("alice set local mode status=%d body=%s", status, string(body))
	}
	var modeSt datastore.StorageModeStatus
	_ = json.Unmarshal(body, &modeSt)
	if modeSt.Mode != datastore.ModeLocal || !modeSt.ConnectorOnline || !modeSt.EncryptedAtRest || modeSt.LiveRelayNotice == "" {
		t.Fatalf("unexpected storage mode status: %+v", modeSt)
	}

	// 2. Write private chat, message, instructions, memory, and compaction checkpoint via Pod B (cross-pod StreamData!).
	ctx := context.Background()
	backendB, mode, _, err := podB.DataStore.ResolveBackend(ctx, aliceID, aliceDefProj.ID)
	if err != nil || mode != datastore.ModeLocal {
		t.Fatalf("ResolveBackend on Pod B: mode=%s err=%v", mode, err)
	}
	conv, err := backendB.CreateConversation(ctx, datastore.Conversation{
		ProjectID:   aliceDefProj.ID,
		OwnerUserID: aliceID,
		Title:       "Private Local Diary",
	})
	if err != nil {
		t.Fatalf("CreateConversation via Pod B: %v", err)
	}
	secretPhrase := "ALICE_ULTRA_PRIVATE_LOCAL_TRANSCRIPT_998877"
	msg, err := backendB.AppendMessage(ctx, datastore.Message{
		ConversationID: conv.ID,
		ProjectID:      aliceDefProj.ID,
		TurnID:         "turn-local-1",
		Role:           "user",
		Content:        "Remember this secret: " + secretPhrase,
	})
	if err != nil {
		t.Fatalf("AppendMessage via Pod B: %v", err)
	}
	_, err = backendB.SaveInstructions(ctx, datastore.UserInstructions{
		UserID:     aliceID,
		Background: "ALICE_PRIVATE_INSTRUCTION_TEXT",
		Tone:       "concise",
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("SaveInstructions via Pod B: %v", err)
	}
	_, err = backendB.UpsertMemory(ctx, datastore.MemoryRecord{
		ProjectID:            aliceDefProj.ID,
		OwnerUserID:          aliceID,
		Status:               "confirmed",
		Content:              "ALICE_PRIVATE_MEMORY_FACT",
		SourceConversationID: conv.ID,
		SourceMessageID:      msg.ID,
	})
	if err != nil {
		t.Fatalf("UpsertMemory via Pod B: %v", err)
	}
	_, err = backendB.SaveCheckpoint(ctx, datastore.CompactionCheckpoint{
		ConversationID:        conv.ID,
		ProjectID:             aliceDefProj.ID,
		Summary:               "ALICE_PRIVATE_CHECKPOINT_SUMMARY",
		CoveredUntilMessageID: msg.ID,
		Reason:                "manual",
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint via Pod B: %v", err)
	}

	// Search works cross-pod on Pod B.
	hits, err := backendB.SearchMessages(ctx, datastore.SearchQuery{ProjectID: aliceDefProj.ID, Query: secretPhrase})
	if err != nil || len(hits) != 1 {
		t.Fatalf("cross-pod local search expected 1 hit, got %d err=%v", len(hits), err)
	}

	// Bob cannot directly query Alice's data connector through RemoteStore.
	bobRemote := datastore.RemoteStore{
		Hub:         podB.Hub,
		ConnectorID: aliceConnID,
		Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: bobID},
	}
	if _, err := bobRemote.ListConversations(ctx, aliceDefProj.ID, true, 10, 0); !errors.Is(err, datastore.ErrForbidden) {
		t.Fatalf("bob querying alice data connector: expected ErrForbidden, got %v", err)
	}

	// 3. CRITICAL: Inspect hosted MariaDB tables — ZERO private content may exist in hosted MySQL!
	for _, tbl := range []string{"lma_chat_conversations", "lma_chat_messages", "lma_chat_checkpoints", "lma_user_instructions", "lma_memories"} {
		var count int
		if err := podA.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tbl).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", tbl, err)
		}
		if count != 0 {
			t.Fatalf("HOSTED DB LEAK: table %s has %d rows in local mode, want 0", tbl, count)
		}
	}

	// 4. Disconnect Alice's data connector -> mode stays local, connector_online=false, export returns 503.
	cancelA()
	deadline := time.Now().Add(4 * time.Second)
	for {
		status, body = doJSON(http.MethodGet, urlB+"/v1/storage/mode", aliceCookies, nil)
		if status == http.StatusOK {
			var st datastore.StorageModeStatus
			_ = json.Unmarshal(body, &st)
			if st.Mode == datastore.ModeLocal && !st.ConnectorOnline && st.UnsavedIfOffline {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected offline local mode status, last=%s", string(body))
		}
		time.Sleep(100 * time.Millisecond)
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/storage/export?project_id="+aliceDefProj.ID, aliceCookies, nil)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("export while local data connector offline status=%d, want 503", status)
	}
	if _, _, _, err := podB.DataStore.ResolveBackend(ctx, aliceID, aliceDefProj.ID); !errors.Is(err, datastore.ErrConnectorOffline) {
		t.Fatalf("expected ErrConnectorOffline while disconnected, got %v", err)
	}

	// 5. Reconnect Alice's data connector to Pod B -> history immediately accessible from Pod A!
	connectedB := make(chan int64, 2)
	agentB, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlB,
		ConnectorID:       aliceConnID,
		Token:             aliceConnTok,
		DeviceName:        "alice-data-device",
		DataStore:         ls,
		Capacity:          4,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(g int64) { connectedB <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	go func() { _ = agentB.Run(ctxB) }()
	<-connectedB

	status, body = doJSON(http.MethodGet, urlA+"/v1/storage/export?project_id="+aliceDefProj.ID, aliceCookies, nil)
	if status != http.StatusOK || !strings.Contains(string(body), secretPhrase) {
		t.Fatalf("export from Pod A after reconnect to Pod B failed: status=%d body=%s", status, string(body))
	}

	// 6. Explicit reviewed migration from local -> hosted transfers data only when confirmed.
	status, body = doJSON(http.MethodPut, urlA+"/v1/storage/mode", aliceCookies, map[string]any{
		"mode":              "hosted",
		"confirm_migration": true,
		"migrate_data":      true,
	})
	if status != http.StatusOK {
		t.Fatalf("explicit migration local->hosted failed: status=%d body=%s", status, string(body))
	}
	var hostedCount int
	if err := podA.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM lma_chat_conversations WHERE id=?", conv.ID).Scan(&hostedCount); err != nil || hostedCount != 1 {
		t.Fatalf("expected migrated conversation in hosted DB, count=%d err=%v", hostedCount, err)
	}
}

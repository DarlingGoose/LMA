package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestPrivateChatAndMemorySharingHostedAndLocalTwoPod(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("w", 48)
	peerSecret := strings.Repeat("z", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "item-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "item-pod-b", sessionSecret, peerSecret, 60)

	_, aliceConnID, aliceTok, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_item", "AliceItemPass!2026")
	_, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_item", "BobItemPass!2026")
	_, _, _, carolCookies := registerUserAndDevice(t, podA, urlA, "carol_item", "CarolItemPass!2026")

	httpClient := &http.Client{Timeout: 15 * time.Second}
	doJSON := func(method, target string, cookies []*http.Cookie, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, target, r)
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

	// === PART 1: HOSTED MODE ===
	// Alice creates 2 hosted conversations and 2 confirmed memories (after opting in).
	status, body := doJSON(http.MethodPost, urlA+"/v1/chat/conversations", aliceCookies, map[string]any{"title": "Shared Trip Plan"})
	if status != http.StatusCreated {
		t.Fatalf("create conv1 status=%d body=%s", status, string(body))
	}
	var conv1, conv2 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &conv1)

	status, body = doJSON(http.MethodPost, urlA+"/v1/chat/conversations", aliceCookies, map[string]any{"title": "Private Diary"})
	if status != http.StatusCreated {
		t.Fatalf("create conv2 status=%d", status)
	}
	_ = json.Unmarshal(body, &conv2)

	// Enable memory opt-in and create 2 confirmed memories.
	doJSON(http.MethodPut, urlA+"/v1/chat/retention", aliceCookies, map[string]any{
		"chat_retention_days": 30, "memory_retention_days": 60, "memory_opt_in": true,
	})
	_, b1 := doJSON(http.MethodPost, urlA+"/v1/chat/memories", aliceCookies, map[string]any{
		"status": "confirmed", "content": "SHARED_RECALL_FACT_KYOTO", "source_conversation_id": conv2.ID,
	})
	_, b2 := doJSON(http.MethodPost, urlA+"/v1/chat/memories", aliceCookies, map[string]any{
		"status": "confirmed", "content": "VIEW_ONLY_MEMORY_NO_RECALL",
	})
	var mem1, mem2 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(b1, &mem1)
	_ = json.Unmarshal(b2, &mem2)

	// Alice shares conv1 (live view) and mem1 (recall enabled) + mem2 (view only, recall=false) with Bob.
	status, body = doJSON(http.MethodPost, urlA+"/v1/item-shares", aliceCookies, map[string]any{
		"recipient_username": "bob_item",
		"item_kind":          "conversation",
		"item_ids":           []string{conv1.ID},
		"share_mode":         "live",
		"can_view_chat":      true,
	})
	if status != http.StatusCreated {
		t.Fatalf("share conv1 status=%d body=%s", status, string(body))
	}
	var chatShare struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &chatShare)

	status, body = doJSON(http.MethodPost, urlA+"/v1/item-shares", aliceCookies, map[string]any{
		"recipient_username": "bob_item",
		"item_kind":          "memory",
		"item_ids":           []string{mem1.ID},
		"can_view_memory":    true,
		"can_recall_memory":  true,
	})
	if status != http.StatusCreated {
		t.Fatalf("share mem1 status=%d body=%s", status, string(body))
	}
	var memShare1 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &memShare1)

	_, body = doJSON(http.MethodPost, urlA+"/v1/item-shares", aliceCookies, map[string]any{
		"recipient_username": "bob_item",
		"item_kind":          "memory",
		"item_ids":           []string{mem2.ID},
		"can_view_memory":    true,
		"can_recall_memory":  false,
	})
	var memShare2 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &memShare2)

	// Bob accepts all 3 on Pod B.
	doJSON(http.MethodPost, urlB+"/v1/item-shares/"+chatShare.ID+"/respond", bobCookies, map[string]string{"decision": "accept"})
	doJSON(http.MethodPost, urlB+"/v1/item-shares/"+memShare1.ID+"/respond", bobCookies, map[string]string{"decision": "accept"})
	doJSON(http.MethodPost, urlB+"/v1/item-shares/"+memShare2.ID+"/respond", bobCookies, map[string]string{"decision": "accept"})

	// Bob reads conv1 via Pod B -> 200 OK; cannot read conv2 -> 403; Carol cannot read conv1 -> 403!
	status, body = doJSON(http.MethodGet, urlB+"/v1/item-shares/"+chatShare.ID+"/conversations/"+conv1.ID, bobCookies, nil)
	if status != http.StatusOK || !strings.Contains(string(body), "Shared Trip Plan") {
		t.Fatalf("bob read shared conv1 failed: status=%d body=%s", status, string(body))
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/item-shares/"+chatShare.ID+"/conversations/"+conv2.ID, bobCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("bob reading unshared conv2 expected 403, got %d", status)
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/item-shares/"+chatShare.ID+"/conversations/"+conv1.ID, carolCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("carol reading conv1 expected 403, got %d", status)
	}

	// Bob's shared memory recall returns ONLY mem1 (with source_conversation_shared=false since conv2 is unshared) and NOT mem2!
	status, body = doJSON(http.MethodGet, urlB+"/v1/item-shares/memories/recall", bobCookies, nil)
	if status != http.StatusOK ||
		!strings.Contains(string(body), "SHARED_RECALL_FACT_KYOTO") ||
		!strings.Contains(string(body), `"source_conversation_shared":false`) ||
		strings.Contains(string(body), "VIEW_ONLY_MEMORY_NO_RECALL") {
		t.Fatalf("bob memory recall unexpected: status=%d body=%s", status, string(body))
	}

	// Owner deletes conv1 on Pod A -> share is automatically closed and Bob gets 403 on Pod B!
	status, _ = doJSON(http.MethodDelete, urlA+"/v1/chat/conversations/"+conv1.ID, aliceCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("alice delete conv1 status=%d", status)
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/item-shares/"+chatShare.ID+"/conversations/"+conv1.ID, bobCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("bob reading deleted shared conv1 expected 403, got %d", status)
	}

	// === PART 2: LOCAL DATA STORE MODE ===
	localStore, err := datastore.OpenLocalStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer localStore.Close()

	connected := make(chan int64, 2)
	agentCtx, cancelAgent := context.WithCancel(context.Background())
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       aliceConnID,
		Token:             aliceTok,
		DeviceName:        "alice-local-data",
		DataStore:         localStore,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(g int64) { connected <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = agent.Run(agentCtx) }()
	<-connected

	// Switch Alice's Default project to local storage mode.
	status, body = doJSON(http.MethodPut, urlA+"/v1/storage/mode", aliceCookies, map[string]any{
		"mode": "local", "connector_id": aliceConnID, "confirm_migration": true,
	})
	if status != http.StatusOK {
		t.Fatalf("switch alice to local mode failed: status=%d body=%s", status, string(body))
	}

	// Create a local-only conversation on Alice's device.
	status, body = doJSON(http.MethodPost, urlA+"/v1/chat/conversations", aliceCookies, map[string]any{
		"title": "LOCAL_ONLY_SPOUSE_CHAT_88",
	})
	if status != http.StatusCreated {
		t.Fatalf("create local conv status=%d body=%s", status, string(body))
	}
	var localConv struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &localConv)

	// Share local conversation with Bob; Bob accepts and reads it LIVE via Pod B -> Pod A -> Alice's local store!
	status, body = doJSON(http.MethodPost, urlA+"/v1/item-shares", aliceCookies, map[string]any{
		"recipient_username": "bob_item",
		"item_kind":          "conversation",
		"item_ids":           []string{localConv.ID},
		"can_view_chat":      true,
	})
	var localShare struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &localShare)
	doJSON(http.MethodPost, urlB+"/v1/item-shares/"+localShare.ID+"/respond", bobCookies, map[string]string{"decision": "accept"})

	status, body = doJSON(http.MethodGet, urlB+"/v1/item-shares/"+localShare.ID+"/conversations/"+localConv.ID, bobCookies, nil)
	if status != http.StatusOK || !strings.Contains(string(body), "LOCAL_ONLY_SPOUSE_CHAT_88") || !strings.Contains(string(body), `"storage_mode":"local"`) {
		t.Fatalf("bob live read of local shared chat failed: status=%d body=%s", status, string(body))
	}

	// Prove ZERO rows with LOCAL_ONLY_SPOUSE_CHAT_88 exist in hosted MySQL!
	var leaked int
	_ = podA.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM lma_chat_conversations WHERE title LIKE '%LOCAL_ONLY_SPOUSE_CHAT_88%'`).Scan(&leaked)
	if leaked != 0 {
		t.Fatalf("local shared chat leaked %d rows into hosted MySQL!", leaked)
	}

	// Disconnect Alice's local data connector -> Bob gets 503 unavailable (no cached private content)!
	cancelAgent()
	time.Sleep(350 * time.Millisecond)
	_, _ = podA.DB.ExecContext(context.Background(), `UPDATE lma_connectors SET connected=0, healthy=0 WHERE id=?`, aliceConnID)
	status, _ = doJSON(http.MethodGet, urlB+"/v1/item-shares/"+localShare.ID+"/conversations/"+localConv.ID, bobCookies, nil)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("offline local shared chat expected 503, got %d", status)
	}
}

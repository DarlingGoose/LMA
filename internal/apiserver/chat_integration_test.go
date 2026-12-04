package apiserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/mcp"
)

func TestChatEngineTwoPodStreamingToolsCompactionMemoryRetentionAndOfflineUnsaved(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "chat-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "chat-pod-b", sessionSecret, peerSecret, 60)

	_, aliceConnID, aliceConnTok, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_chat", "AliceChatPass!2026")
	_, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_chat", "BobChatPass!2026")
	// Second connector ID for Alice (never connected) to test offline local-data-store unsaved mode.
	offlineDataConnID, _ := issueExtraDeviceToken(t, urlA, aliceCookies)

	// Fake local Ollama server supporting:
	// 1. Tool-call round -> returns a tool_call for remote-calc__sum, then on follow-up streams final answer with exact eval_count/eval_duration.
	// 2. Slow stream ("SLOW_CANCEL_TEST") -> blocks until client cancels, proving upstream cancellation.
	// 3. Captures system prompt so we can assert global instructions + clearing.
	var (
		mu             sync.Mutex
		capturedSystem []string
		upstreamCancel = make(chan struct{}, 2)
	)
	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest","size":1024}]}`))
			return
		case "/api/ps":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[]}`))
			return
		case "/api/chat":
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)

			var sysPrompt, lastUser, lastRole string
			for _, m := range req.Messages {
				if m.Role == "system" {
					sysPrompt = m.Content
				}
				if m.Role == "user" {
					lastUser = m.Content
				}
				lastRole = m.Role
			}
			mu.Lock()
			capturedSystem = append(capturedSystem, sysPrompt)
			mu.Unlock()

			w.Header().Set("Content-Type", "application/x-ndjson")
			fl, _ := w.(http.Flusher)

			if strings.Contains(lastUser, "SLOW_CANCEL_TEST") {
				_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"Starting slow..."},"done":false}` + "\n"))
				if fl != nil {
					fl.Flush()
				}
				select {
				case <-r.Context().Done():
					select {
					case upstreamCancel <- struct{}{}:
					default:
					}
					return
				case <-time.After(10 * time.Second):
					return
				}
			}

			if strings.Contains(lastUser, "USE_SUM_TOOL") && lastRole == "user" {
				// First round: request the MCP tool remote-calc__sum.
				_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"remote-calc__sum","arguments":{"x":19,"y":23}}}]},"done":true,"prompt_eval_count":15,"eval_count":10,"eval_duration":500000000}` + "\n"))
				if fl != nil {
					fl.Flush()
				}
				return
			}

			// Final assistant response in Markdown with exact Ollama metrics: 40 tokens in 2s = 20.0 tok/s.
			_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"**Result**: "},"done":false}` + "\n"))
			if fl != nil {
				fl.Flush()
			}
			_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"The total is 42 and phrase is NEBULA_ARCHIVE_TOKEN."},"done":true,"prompt_eval_count":30,"eval_count":40,"eval_duration":2000000000,"load_duration":100000000,"total_duration":2100000000}` + "\n"))
			if fl != nil {
				fl.Flush()
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeOllama.Close()

	// Start a real stdio MCP server (remote-calc) and multiplex Ollama + MCP on Alice's connector connected to Pod A.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := mcp.NewManager(mcp.Config{
		Servers: []mcp.ServerConfig{
			{
				ID:        "remote-calc",
				Name:      "Remote Calc",
				Transport: mcp.TransportStdio,
				Command:   exe,
				Args:      []string{"-test.run=TestHelperApiserverMCPStdio"},
				Env:       map[string]string{"LMA_APISERVER_TEST_MCP": "1"},
			},
		},
	}, "test-1.0", slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	connected := make(chan int64, 2)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       aliceConnID,
		Token:             aliceConnTok,
		DeviceName:        "alice-gpu-and-mcp",
		EnableOllama:      true,
		OllamaURL:         fakeOllama.URL,
		MCPManager:        mgr,
		Capacity:          4,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(g int64) { connected <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	agentCtx, cancelAgent := context.WithCancel(context.Background())
	defer cancelAgent()
	go func() { _ = agent.Run(agentCtx) }()
	<-connected

	httpClient := &http.Client{Timeout: 15 * time.Second}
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

	// 1. Set Alice's global instructions on Pod A.
	status, body := doJSON(http.MethodPut, urlA+"/v1/chat/instructions", aliceCookies, map[string]any{
		"background": "Systems engineer",
		"tone":       "ALICE_TONE_CONCISE_99",
		"enabled":    true,
	})
	if status != http.StatusOK {
		t.Fatalf("save instructions status=%d body=%s", status, string(body))
	}
	var savedInst datastore.UserInstructions
	_ = json.Unmarshal(body, &savedInst)

	// 2. Stream a full chat turn with MCP tool calling + attachment metadata through Pod B!
	streamReqBody, _ := json.Marshal(map[string]any{
		"connector_id": aliceConnID,
		"model":        "llama3:latest",
		"content":      "Please USE_SUM_TOOL to add 19 and 23.",
		"attachments": []map[string]any{
			{"file_id": "file-123", "connector_id": aliceConnID, "name": "notes.md", "content_type": "text/markdown", "size_bytes": 42},
		},
		"allowed_tools": []map[string]any{
			{"server_id": "remote-calc", "tool_name": "sum", "connector_id": aliceConnID},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, urlB+"/v1/chat/stream", bytes.NewReader(streamReqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://lma.darlinggoose.com")
	for _, c := range aliceCookies {
		req.AddCookie(c)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sseRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chat stream status=%d body=%s", resp.StatusCode, string(sseRaw))
	}
	sseStr := string(sseRaw)
	for _, want := range []string{"event: connection_selected", "event: tool_started", "event: tool_finished", "event: text_delta", "event: final", `"tokens_per_second":20`, `"rolling_sample_count":1`} {
		if !strings.Contains(sseStr, want) {
			t.Fatalf("SSE output missing %q:\n%s", want, sseStr)
		}
	}

	// Extract conversation_id from the final SSE event.
	var convID string
	sc := bufio.NewScanner(strings.NewReader(sseStr))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"conversation_id"`) {
			var ev map[string]any
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) == nil {
				if id, _ := ev["conversation_id"].(string); id != "" {
					convID = id
				}
			}
		}
	}
	if convID == "" {
		t.Fatalf("failed to extract conversation_id from SSE:\n%s", sseStr)
	}

	// Verify global instructions were injected into Ollama prompt.
	mu.Lock()
	foundTone := len(capturedSystem) > 0 && strings.Contains(capturedSystem[0], "ALICE_TONE_CONCISE_99")
	mu.Unlock()
	if !foundTone {
		t.Fatalf("expected ALICE_TONE_CONCISE_99 in system prompt, got %v", capturedSystem)
	}

	// Verify reload on Pod A preserves Markdown source, attachment metadata, tool call record, and instruction revision ID.
	status, body = doJSON(http.MethodGet, urlA+"/v1/chat/conversations/"+convID, aliceCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("GET conversation on Pod A status=%d body=%s", status, string(body))
	}
	if !strings.Contains(string(body), "**Result**:") || !strings.Contains(string(body), "file-123") || !strings.Contains(string(body), savedInst.RevisionID) {
		t.Fatalf("reloaded conversation missing markdown/attachment/revision: %s", string(body))
	}

	// Cross-user isolation: Bob cannot read Alice's conversation or search Alice's chats.
	status, _ = doJSON(http.MethodGet, urlB+"/v1/chat/conversations/"+convID, bobCookies, nil)
	if status != http.StatusNotFound && status != http.StatusForbidden {
		t.Fatalf("bob reading alice conversation status=%d, want 403/404", status)
	}
	status, body = doJSON(http.MethodGet, urlB+"/v1/chat/search?q=NEBULA_ARCHIVE_TOKEN", bobCookies, nil)
	var bobSearch struct {
		Hits []datastore.SearchHit `json:"hits"`
	}
	_ = json.Unmarshal(body, &bobSearch)
	if status != http.StatusOK || len(bobSearch.Hits) != 0 {
		t.Fatalf("bob search leaked alice chat: status=%d body=%s", status, string(body))
	}

	// Alice's search finds the phrase with a snippet and conversation link.
	status, body = doJSON(http.MethodGet, urlA+"/v1/chat/search?q=NEBULA_ARCHIVE_TOKEN", aliceCookies, nil)
	if status != http.StatusOK || !strings.Contains(string(body), convID) {
		t.Fatalf("alice search failed: status=%d body=%s", status, string(body))
	}

	// 3. Clearing instruction history removes instruction text while prior turn retains only revision ID.
	status, _ = doJSON(http.MethodDelete, urlA+"/v1/chat/instructions/history", aliceCookies, nil)
	if status != http.StatusNoContent {
		t.Fatalf("clear instructions history status=%d, want 204", status)
	}
	status, body = doJSON(http.MethodGet, urlB+"/v1/chat/instructions", aliceCookies, nil)
	if status != http.StatusOK || strings.Contains(string(body), "ALICE_TONE_CONCISE_99") {
		t.Fatalf("instructions not cleared: status=%d body=%s", status, string(body))
	}

	// 4. Stop/cancel an active streaming turn -> cancels upstream Ollama request.
	cancelTurnID := "turn-cancel-test-1"
	cancelReqBody, _ := json.Marshal(map[string]any{
		"conversation_id": convID,
		"turn_id":         cancelTurnID,
		"connector_id":    aliceConnID,
		"model":           "llama3:latest",
		"content":         "SLOW_CANCEL_TEST please wait",
	})
	doneStream := make(chan string, 1)
	go func() {
		cReq, _ := http.NewRequest(http.MethodPost, urlB+"/v1/chat/stream", bytes.NewReader(cancelReqBody))
		cReq.Header.Set("Content-Type", "application/json")
		cReq.Header.Set("Origin", "https://lma.darlinggoose.com")
		for _, c := range aliceCookies {
			cReq.AddCookie(c)
		}
		cResp, err := httpClient.Do(cReq)
		if err != nil {
			doneStream <- err.Error()
			return
		}
		b, _ := io.ReadAll(cResp.Body)
		cResp.Body.Close()
		doneStream <- string(b)
	}()
	time.Sleep(350 * time.Millisecond)
	status, _ = doJSON(http.MethodPost, urlB+"/v1/chat/turns/"+cancelTurnID+"/cancel", aliceCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("cancel turn status=%d, want 200", status)
	}
	select {
	case <-upstreamCancel:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream Ollama request was not cancelled on turn cancel")
	}
	cancelSSE := <-doneStream
	if !strings.Contains(cancelSSE, "event: cancelled") {
		t.Fatalf("expected cancelled event in SSE, got:\n%s", cancelSSE)
	}

	// 5. Manual "Compact now" preview + apply preserves original messages and survives refresh.
	status, body = doJSON(http.MethodPost, urlA+"/v1/chat/conversations/"+convID+"/compact/preview", aliceCookies, map[string]any{
		"keep_recent": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("compact preview status=%d body=%s", status, string(body))
	}
	var preview struct {
		CoveredUntilMessageID string `json:"covered_until_message_id"`
		ProposedSummary       string `json:"proposed_summary"`
	}
	_ = json.Unmarshal(body, &preview)
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/conversations/"+convID+"/compact/apply", aliceCookies, map[string]any{
		"covered_until_message_id": preview.CoveredUntilMessageID,
		"summary":                  preview.ProposedSummary,
		"model":                    "llama3:latest",
		"connector_id":             aliceConnID,
	})
	if status != http.StatusOK {
		t.Fatalf("compact apply status=%d body=%s", status, string(body))
	}
	status, body = doJSON(http.MethodGet, urlA+"/v1/chat/conversations/"+convID, aliceCookies, nil)
	if !strings.Contains(string(body), preview.CoveredUntilMessageID) || !strings.Contains(string(body), "NEBULA_ARCHIVE_TOKEN") {
		t.Fatalf("compaction checkpoint or original transcript missing after refresh: %s", string(body))
	}

	// 6. Opt-in memory: blocked when memory_opt_in=false, allowed after opt-in, isolated from Bob.
	status, _ = doJSON(http.MethodPost, urlA+"/v1/chat/memories", aliceCookies, map[string]any{
		"content": "Should fail while opt-in is off",
	})
	if status != http.StatusForbidden {
		t.Fatalf("memory creation with opt-in off status=%d, want 403", status)
	}
	status, _ = doJSON(http.MethodPut, urlA+"/v1/chat/retention", aliceCookies, map[string]any{
		"chat_retention_days":   30,
		"memory_retention_days": 60,
		"memory_opt_in":         true,
	})
	if status != http.StatusOK {
		t.Fatalf("enable memory opt-in status=%d, want 200", status)
	}
	status, body = doJSON(http.MethodPost, urlA+"/v1/chat/memories", aliceCookies, map[string]any{
		"status":                 "candidate",
		"content":                "Alice prefers Go and MariaDB",
		"source_conversation_id": convID,
	})
	if status != http.StatusCreated {
		t.Fatalf("create memory candidate status=%d body=%s", status, string(body))
	}
	var mem datastore.MemoryRecord
	_ = json.Unmarshal(body, &mem)
	// Confirm candidate on Pod B.
	status, _ = doJSON(http.MethodPatch, urlB+"/v1/chat/memories/"+mem.ID, aliceCookies, map[string]any{
		"status": "confirmed",
	})
	if status != http.StatusOK {
		t.Fatalf("confirm memory status=%d, want 200", status)
	}
	// Recall works for Alice on Pod A, returns nothing for Bob on Pod B.
	status, body = doJSON(http.MethodGet, urlA+"/v1/chat/memories/search?q=MariaDB", aliceCookies, nil)
	if status != http.StatusOK || !strings.Contains(string(body), mem.ID) {
		t.Fatalf("alice memory recall failed: status=%d body=%s", status, string(body))
	}
	status, body = doJSON(http.MethodGet, urlB+"/v1/chat/memories/search?q=MariaDB", bobCookies, nil)
	if status != http.StatusOK || strings.Contains(string(body), mem.ID) {
		t.Fatalf("bob memory search leaked alice memory: %s", string(body))
	}

	// 7. Delete conversation -> purges chat, messages, checkpoints, search, and non-retained derived memory on both pods.
	status, _ = doJSON(http.MethodDelete, urlB+"/v1/chat/conversations/"+convID, aliceCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("delete conversation status=%d, want 200", status)
	}
	status, body = doJSON(http.MethodGet, urlA+"/v1/chat/search?q=NEBULA_ARCHIVE_TOKEN", aliceCookies, nil)
	if strings.Contains(string(body), convID) {
		t.Fatalf("deleted conversation still in search: %s", string(body))
	}
	status, body = doJSON(http.MethodGet, urlA+"/v1/chat/memories/search?q=MariaDB", aliceCookies, nil)
	if strings.Contains(string(body), mem.ID) {
		t.Fatalf("derived memory was not purged on chat delete: %s", string(body))
	}

	// 8. Local storage offline -> new chat streams in explicit unsaved browser-session-only mode with ZERO MySQL persistence!
	// Record Alice's offline data connector in lma_connectors (disconnected) and set local mode.
	_, err = podA.DB.ExecContext(context.Background(),
		`INSERT INTO lma_connectors (id, owner_user_id, device_name, protocol_version, generation, connected, draining, healthy, owner_pod_id, owner_peer_url, capacity, active_count, capabilities_json, tasks_json, updated_at)
		 VALUES (?,?, 'offline-data', 1, 1, 0, 0, 0, 'pod-x', 'http://127.0.0.1:1', 2, 0, '{}', '[]', NOW(6))
		 ON DUPLICATE KEY UPDATE connected=0, healthy=0`,
		offlineDataConnID,
		// fetch Alice's user ID from DB
		func() string {
			var uid string
			_ = podA.DB.QueryRowContext(context.Background(), `SELECT owner_user_id FROM lma_connectors WHERE id=?`, aliceConnID).Scan(&uid)
			return uid
		}(),
	)
	if err != nil {
		t.Fatal(err)
	}
	status, body = doJSON(http.MethodPut, urlA+"/v1/storage/mode", aliceCookies, map[string]any{
		"mode":              "local",
		"connector_id":      offlineDataConnID,
		"confirm_migration": true,
	})
	if status != http.StatusOK {
		t.Fatalf("switch to offline local data connector status=%d body=%s", status, string(body))
	}

	offlineBody, _ := json.Marshal(map[string]any{
		"connector_id": aliceConnID,
		"model":        "llama3:latest",
		"content":      "OFFLINE_EPHEMERAL_SECRET_MESSAGE",
		"ephemeral_messages": []map[string]string{
			{"role": "user", "content": "Prior browser-only turn"},
		},
	})
	offReq, _ := http.NewRequest(http.MethodPost, urlB+"/v1/chat/stream", bytes.NewReader(offlineBody))
	offReq.Header.Set("Content-Type", "application/json")
	offReq.Header.Set("Origin", "https://lma.darlinggoose.com")
	for _, c := range aliceCookies {
		offReq.AddCookie(c)
	}
	offResp, err := httpClient.Do(offReq)
	if err != nil {
		t.Fatal(err)
	}
	offSSE, _ := io.ReadAll(offResp.Body)
	offResp.Body.Close()
	if offResp.StatusCode != http.StatusOK || !strings.Contains(string(offSSE), `"unsaved":true`) || !strings.Contains(string(offSSE), `"storage_mode":"local_offline"`) {
		t.Fatalf("expected unsaved local_offline SSE stream, status=%d body=%s", offResp.StatusCode, string(offSSE))
	}
	var leaked int
	if err := podA.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM lma_chat_messages WHERE content LIKE '%OFFLINE_EPHEMERAL_SECRET_MESSAGE%'`).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatalf("offline unsaved chat leaked %d rows into hosted MySQL!", leaked)
	}
	_ = fmt.Sprintf("verified")
}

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
		mu                  sync.Mutex
		capturedSystem      []string
		chatCalls           int
		sawGenerationSchema bool
		sawToolsNoFormat    bool
		upstreamCancel      = make(chan struct{}, 2)
	)
	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.6.1"}`))
			return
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
				Format   json.RawMessage `json:"format"`
				Tools    []any           `json:"tools"`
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
			chatCalls++
			capturedSystem = append(capturedSystem, sysPrompt)
			if strings.Contains(lastUser, "REL_FIX_SCHEMA") && len(req.Format) > 0 {
				sawGenerationSchema = true
			}
			if strings.Contains(lastUser, "REL_FIX_SCHEMA_TOOLS") && lastRole == "user" && len(req.Tools) > 0 && len(req.Format) == 0 {
				sawToolsNoFormat = true
			}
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
			if strings.Contains(lastUser, "### Claims to Verify") {
				_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"{\"verdicts\":[{\"claim_id\":\"cl-1\",\"verdict\":\"supported\",\"evidence_ids\":[\"ev-1\"],\"excerpts\":[{\"evidence_id\":\"ev-1\",\"excerpt\":\"Alpha has 16 GB.\"}]}]}"},"done":true,"prompt_eval_count":30,"eval_count":20}` + "\n"))
				if fl != nil {
					fl.Flush()
				}
				return
			}
			if strings.Contains(sysPrompt, "repair-v1") {
				_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"Alpha has 16 GB [ev-1]."},"done":true,"prompt_eval_count":30,"eval_count":10}` + "\n"))
				if fl != nil {
					fl.Flush()
				}
				return
			}
			if strings.Contains(lastUser, "REL_FIX_FALSE") {
				_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"Alpha has 64 GB."},"done":true,"prompt_eval_count":20,"eval_count":10}` + "\n"))
				if fl != nil {
					fl.Flush()
				}
				return
			}
			if strings.Contains(lastUser, "REL_FIX_SCHEMA_TOOLS") && lastRole == "user" {
				_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"remote-calc__sum","arguments":{"x":19,"y":23}}}]},"done":true,"prompt_eval_count":15,"eval_count":10}` + "\n"))
				if fl != nil {
					fl.Flush()
				}
				return
			}
			if strings.Contains(lastUser, "REL_FIX_SCHEMA") {
				_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"{\"ok\":true}"},"done":true,"prompt_eval_count":20,"eval_count":10}` + "\n"))
				if fl != nil {
					fl.Flush()
				}
				return
			}
			if strings.Contains(lastUser, "REL_FIX_REFERENCE") {
				_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"Alpha has 16 GB."},"done":true,"prompt_eval_count":20,"eval_count":10}` + "\n"))
				if fl != nil {
					fl.Flush()
				}
				return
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
	for _, want := range []string{"event: connection_selected", "event: tool_started", "event: tool_finished", "event: activity_event", `"version":1`, `"operation_id":`, "event: text_delta", "event: final", `"tokens_per_second":20`, `"rolling_sample_count":1`} {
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
	status, body = doJSON(http.MethodGet, urlB+"/v1/chat/conversations/"+convID, aliceCookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"activity_events"`)) || !bytes.Contains(body, []byte(`"activity_seq"`)) || !bytes.Contains(body, []byte(`"operation_id"`)) {
		t.Fatalf("saved chat activity missing after reload: status=%d body=%s", status, body)
	}

	// Saved preference must affect the actual stream handler and execute a
	// semantic check on explicitly supplied reference material.
	status, body = doJSON(http.MethodPut, urlA+"/v1/chat/reliability/preferences", aliceCookies, map[string]any{
		"scope_kind": "user", "override": map[string]any{"mode": "balanced"},
	})
	if status != http.StatusOK {
		t.Fatalf("save balanced preference status=%d body=%s", status, body)
	}
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/stream", aliceCookies, map[string]any{
		"connector_id": aliceConnID, "model": "llama3:latest",
		"content": "REL_FIX_REFERENCE: summarize this source.\n```reference\nAlpha has 16 GB.\n```",
	})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"checked_claims":1`)) || !bytes.Contains(body, []byte(`"semantic"`)) {
		t.Fatalf("saved Balanced preference did not execute semantic verification: status=%d body=%s", status, body)
	}
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/stream", aliceCookies, map[string]any{
		"connector_id": aliceConnID, "model": "llama3:latest",
		"content": "REL_FIX_FALSE: summarize this source.\n```reference\nAlpha has 16 GB.\n```",
	})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"action":"repaired"`)) || !bytes.Contains(body, []byte(`"content":"Alpha has 16 GB [ev-1]`)) {
		t.Fatalf("contradicted quantity was not repaired and revalidated: status=%d body=%s", status, body)
	}
	status, body = doJSON(http.MethodPut, urlA+"/v1/chat/reliability/preferences", aliceCookies, map[string]any{
		"scope_kind": "user", "override": map[string]any{"mode": "strict"},
	})
	if status != http.StatusOK {
		t.Fatalf("save Strict preference status=%d body=%s", status, body)
	}
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/stream", aliceCookies, map[string]any{
		"connector_id": aliceConnID, "model": "llama3:latest",
		"content": "REL_FIX_REFERENCE: summarize this source.\n```reference\nAlpha has 16 GB.\n```",
	})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"error_code":"model_unavailable"`)) || bytes.Contains(body, []byte(`"content":"Alpha has 16 GB."`)) {
		t.Fatalf("Strict without independent verifier did not withhold draft: status=%d body=%s", status, body)
	}
	status, body = doJSON(http.MethodPut, urlA+"/v1/chat/reliability/preferences", aliceCookies, map[string]any{
		"scope_kind": "user", "override": map[string]any{"mode": "off"},
	})
	if status != http.StatusOK {
		t.Fatalf("restore Off preference status=%d body=%s", status, body)
	}

	// Handler-level Off and Fast modes must invoke zero additional model calls.
	mu.Lock()
	callsBeforeOff := chatCalls
	mu.Unlock()
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/stream", aliceCookies, map[string]any{
		"connector_id": aliceConnID, "model": "llama3:latest",
		"content": "REL_FIX_REFERENCE: summarize this source.\n```reference\nAlpha has 16 GB.\n```",
	})
	mu.Lock()
	offDelta := chatCalls - callsBeforeOff
	mu.Unlock()
	if status != http.StatusOK || offDelta != 1 || bytes.Contains(body, []byte(`verification_started`)) {
		t.Fatalf("Off mode made %d model calls or emitted verification events: status=%d body=%s", offDelta, status, body)
	}

	mu.Lock()
	callsBeforeFast := chatCalls
	mu.Unlock()
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/stream", aliceCookies, map[string]any{
		"connector_id": aliceConnID, "model": "llama3:latest", "content": "REL_FIX_SCHEMA",
		"reliability": map[string]any{"mode": "fast", "schema": map[string]any{"type": "object", "required": []string{"ok"}, "properties": map[string]any{"ok": map[string]any{"type": "boolean"}}}},
	})
	mu.Lock()
	fastDelta := chatCalls - callsBeforeFast
	gotSchema := sawGenerationSchema
	mu.Unlock()
	if status != http.StatusOK || fastDelta != 1 || !gotSchema || !bytes.Contains(body, []byte(`"schema"`)) {
		t.Fatalf("Fast+schema failed or invoked extra model calls: calls=%d status=%d forwarded=%v body=%s", fastDelta, status, gotSchema, body)
	}

	// Schema + explicit tools must keep tools working on the tool round (no format)
	// while still validating the final response against the supplied schema.
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/stream", aliceCookies, map[string]any{
		"connector_id": aliceConnID, "model": "llama3:latest", "content": "REL_FIX_SCHEMA_TOOLS",
		"allowed_tools": []map[string]any{
			{"server_id": "remote-calc", "tool_name": "sum", "connector_id": aliceConnID},
		},
		"reliability": map[string]any{"mode": "fast", "schema": map[string]any{"type": "object", "required": []string{"ok"}, "properties": map[string]any{"ok": map[string]any{"type": "boolean"}}}},
	})
	mu.Lock()
	gotToolsNoFormat := sawToolsNoFormat
	mu.Unlock()
	if status != http.StatusOK || !gotToolsNoFormat || !bytes.Contains(body, []byte(`event: tool_finished`)) || !bytes.Contains(body, []byte(`"validator":"schema"`)) {
		t.Fatalf("schema+tools broke tool round or skipped schema validation: status=%d sawToolsNoFormat=%v body=%s", status, gotToolsNoFormat, body)
	}

	// An idle conversation dispatches queued follow-ups on the server. The
	// worker reads the live conversation preference when it executes the turn.
	status, body = doJSON(http.MethodPut, urlA+"/v1/chat/reliability/preferences", aliceCookies, map[string]any{
		"scope_kind": "conversation", "scope_id": convID, "override": map[string]any{"mode": "balanced"},
	})
	if status != http.StatusOK {
		t.Fatalf("save conversation balanced preference status=%d body=%s", status, body)
	}
	status, body = doJSON(http.MethodPost, urlA+"/v1/chat/conversations/"+convID+"/queue", aliceCookies, map[string]any{
		"content":      "REL_FIX_REFERENCE: follow-up check.\n```reference\nAlpha has 16 GB.\n```",
		"connector_id": aliceConnID,
		"model":        "llama3:latest",
	})
	if status != http.StatusCreated {
		t.Fatalf("enqueue follow-up status=%d body=%s", status, body)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		status, body = doJSON(http.MethodGet, urlA+"/v1/chat/conversations/"+convID, aliceCookies, nil)
		if status == http.StatusOK && bytes.Contains(body, []byte(`"checked_claims":1`)) && bytes.Contains(body, []byte(`"semantic"`)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not dispatch queued follow-up with Balanced verification: status=%d body=%s", status, body)
		}
		time.Sleep(50 * time.Millisecond)
	}
	status, body = doJSON(http.MethodPut, urlA+"/v1/chat/reliability/preferences", aliceCookies, map[string]any{
		"scope_kind": "conversation", "scope_id": convID, "override": map[string]any{"mode": "off"},
	})
	if status != http.StatusOK {
		t.Fatalf("restore conversation Off preference status=%d body=%s", status, body)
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
	// A browser reconnect can land on the other API pod. It must still see the
	// live turn and be able to stop it there.
	activeDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(activeDeadline) {
		status, body = doJSON(http.MethodGet, urlA+"/v1/chat/conversations/"+convID+"/active", aliceCookies, nil)
		if status == http.StatusOK && strings.Contains(string(body), `"running":true`) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status != http.StatusOK || !strings.Contains(string(body), `"running":true`) {
		t.Fatalf("other pod cannot see active turn: status=%d body=%s", status, body)
	}
	status, body = doJSON(http.MethodPost, urlA+"/v1/chat/turns/"+cancelTurnID+"/cancel", aliceCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("cancel turn status=%d, want 200", status)
	}
	if !strings.Contains(string(body), `"cancelled":true`) {
		t.Fatalf("other pod did not cancel active turn: %s", body)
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

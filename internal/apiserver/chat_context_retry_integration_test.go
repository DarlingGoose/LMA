package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
)

func TestChatAutoRetryOnContextLimitIncreaseAndCompact(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "ctx-retry-pod-a", sessionSecret, peerSecret, 60)
	_, aliceConnID, aliceConnTok, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_ctx_retry", "AliceCtxPass!2026")

	var (
		mu              sync.Mutex
		recordedNumCtx  []int
		recordedMsgLens []int
	)
	resetRecorded := func() {
		mu.Lock()
		defer mu.Unlock()
		recordedNumCtx = nil
		recordedMsgLens = nil
	}
	getRecorded := func() ([]int, []int) {
		mu.Lock()
		defer mu.Unlock()
		ctxs := append([]int(nil), recordedNumCtx...)
		lens := append([]int(nil), recordedMsgLens...)
		return ctxs, lens
	}

	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.6.1"}`))
			return
		case "/api/tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest","size":1024}]}`))
			return
		case "/api/show":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model_info":{"llama.context_length":32768}}`))
			return
		case "/api/ps":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[]}`))
			return
		case "/api/chat":
			var req struct {
				Options struct {
					NumCtx int `json:"num_ctx"`
				} `json:"options"`
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)

			var sysPrompt, lastUser string
			for _, m := range req.Messages {
				if m.Role == "system" {
					sysPrompt = m.Content
				}
				if m.Role == "user" {
					lastUser = m.Content
				}
			}

			mu.Lock()
			recordedNumCtx = append(recordedNumCtx, req.Options.NumCtx)
			recordedMsgLens = append(recordedMsgLens, len(req.Messages))
			mu.Unlock()

			// Scenario 1: Require num_ctx >= 16384.
			if strings.Contains(lastUser, "NEED_16K_CTX") && req.Options.NumCtx < 16384 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"the input length exceeds the context length"}`))
				return
			}

			// Scenario 2: Already at max context (8192); require compaction so <= 4 messages remain.
			if strings.Contains(lastUser, "NEED_COMPACT_AT_MAX") {
				if len(req.Messages) > 4 || !strings.Contains(sysPrompt, "Conversation summary up to previous checkpoint:") {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"prompt is too long for context window"}`))
					return
				}
			}

			// Scenario 3: Require BOTH num_ctx >= 8192 AND compaction (<= 4 messages).
			if strings.Contains(lastUser, "NEED_GROW_THEN_COMPACT") {
				if req.Options.NumCtx < 8192 || len(req.Messages) > 4 || !strings.Contains(sysPrompt, "Conversation summary up to previous checkpoint:") {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"context length exceeded"}`))
					return
				}
			}

			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"Recovered successfully!"},"done":true,"prompt_eval_count":50,"eval_count":10,"eval_duration":500000000}` + "\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeOllama.Close()

	connected := make(chan int64, 2)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       aliceConnID,
		Token:             aliceConnTok,
		DeviceName:        "alice-ctx-retry-gpu",
		EnableOllama:      true,
		OllamaURL:         fakeOllama.URL,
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
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, url, rdr)
		if err != nil {
			t.Fatal(err)
		}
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

	// --- Scenario 1: Context too small, below max -> auto-increase num_ctx and retry ---
	resetRecorded()
	status, body := doJSON(http.MethodPost, urlA+"/v1/chat/stream", aliceCookies, map[string]any{
		"connector_id":       aliceConnID,
		"model":              "llama3:latest",
		"content":            "NEED_16K_CTX please answer",
		"context_mode":       "auto",
		"context_max_tokens": 16384,
	})
	if status != http.StatusOK {
		t.Fatalf("scenario 1 status=%d body=%s", status, string(body))
	}
	sse1 := string(body)
	if !strings.Contains(sse1, "retrying_context") {
		t.Fatalf("expected retrying_context status event in SSE, got:\n%s", sse1)
	}
	if !strings.Contains(sse1, "Recovered successfully!") {
		t.Fatalf("expected recovered assistant response in SSE, got:\n%s", sse1)
	}
	ctxs1, _ := getRecorded()
	if len(ctxs1) != 3 || ctxs1[0] != 4096 || ctxs1[1] != 8192 || ctxs1[2] != 16384 {
		t.Fatalf("expected num_ctx progression [4096 8192 16384], got %v", ctxs1)
	}

	// --- Scenario 2: Already at max context -> auto-compact conversation and retry ---
	status, convBody := doJSON(http.MethodPost, urlA+"/v1/chat/conversations", aliceCookies, map[string]any{
		"title":        "Compact Retry Chat",
		"auto_compact": false, // disable proactive 80% compaction so overflow retry triggers it
	})
	if status != http.StatusCreated && status != http.StatusOK {
		t.Fatalf("create conversation failed: %d %s", status, string(convBody))
	}
	var convResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(convBody, &convResp); err != nil || convResp.ID == "" {
		t.Fatalf("parse conversation id: %v body=%s", err, string(convBody))
	}
	// Seed 3 prior turns (6 messages) into this conversation.
	for i := 0; i < 3; i++ {
		st, b := doJSON(http.MethodPost, urlA+"/v1/chat/stream", aliceCookies, map[string]any{
			"conversation_id":    convResp.ID,
			"connector_id":       aliceConnID,
			"model":              "llama3:latest",
			"content":            "Prior turn message",
			"context_mode":       "fixed",
			"context_max_tokens": 8192,
		})
		if st != http.StatusOK || !strings.Contains(string(b), "Recovered successfully!") {
			t.Fatalf("seed turn %d failed: %d %s", i, st, string(b))
		}
	}

	resetRecorded()
	status, body = doJSON(http.MethodPost, urlA+"/v1/chat/stream", aliceCookies, map[string]any{
		"conversation_id":    convResp.ID,
		"connector_id":       aliceConnID,
		"model":              "llama3:latest",
		"content":            "NEED_COMPACT_AT_MAX please answer",
		"context_mode":       "fixed",
		"context_max_tokens": 8192,
	})
	if status != http.StatusOK {
		t.Fatalf("scenario 2 status=%d body=%s", status, string(body))
	}
	sse2 := string(body)
	if !strings.Contains(sse2, "event: compaction") || !strings.Contains(sse2, "auto_context_overflow_retry") {
		t.Fatalf("expected auto_context_overflow_retry compaction event in SSE, got:\n%s", sse2)
	}
	if !strings.Contains(sse2, "Recovered successfully!") {
		t.Fatalf("expected recovered assistant response after compaction, got:\n%s", sse2)
	}
	ctxs2, lens2 := getRecorded()
	if len(ctxs2) != 2 || ctxs2[0] != 8192 || ctxs2[1] != 8192 {
		t.Fatalf("expected 2 attempts at max num_ctx 8192, got %v", ctxs2)
	}
	if lens2[1] >= lens2[0] {
		t.Fatalf("expected compacted retry to have fewer messages than initial attempt, got %v", lens2)
	}

	// Verify checkpoint was persisted on the conversation.
	status, detailBody := doJSON(http.MethodGet, urlA+"/v1/chat/conversations/"+convResp.ID, aliceCookies, nil)
	if status != http.StatusOK || !strings.Contains(string(detailBody), "auto_context_overflow_retry") {
		t.Fatalf("expected persisted compaction checkpoint on conversation, status=%d body=%s", status, string(detailBody))
	}

	// --- Scenario 3: Below max -> grow to max, still fails -> auto-compact and retry ---
	status, convBody3 := doJSON(http.MethodPost, urlA+"/v1/chat/conversations", aliceCookies, map[string]any{
		"title":        "Grow Then Compact Chat",
		"auto_compact": false,
	})
	if status != http.StatusCreated && status != http.StatusOK {
		t.Fatalf("create conversation 3 failed: %d %s", status, string(convBody3))
	}
	var convResp3 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(convBody3, &convResp3)
	for i := 0; i < 3; i++ {
		st, _ := doJSON(http.MethodPost, urlA+"/v1/chat/stream", aliceCookies, map[string]any{
			"conversation_id":    convResp3.ID,
			"connector_id":       aliceConnID,
			"model":              "llama3:latest",
			"content":            "Earlier message for scenario 3",
			"context_mode":       "auto",
			"context_max_tokens": 8192,
		})
		if st != http.StatusOK {
			t.Fatalf("seed turn %d failed: %d", i, st)
		}
	}

	resetRecorded()
	status, body = doJSON(http.MethodPost, urlA+"/v1/chat/stream", aliceCookies, map[string]any{
		"conversation_id":    convResp3.ID,
		"connector_id":       aliceConnID,
		"model":              "llama3:latest",
		"content":            "NEED_GROW_THEN_COMPACT please answer",
		"context_mode":       "auto",
		"context_max_tokens": 8192,
	})
	if status != http.StatusOK {
		t.Fatalf("scenario 3 status=%d body=%s", status, string(body))
	}
	sse3 := string(body)
	if !strings.Contains(sse3, "retrying_context") || !strings.Contains(sse3, "auto_context_overflow_retry") {
		t.Fatalf("expected both context increase and compaction retry in SSE, got:\n%s", sse3)
	}
	if !strings.Contains(sse3, "Recovered successfully!") {
		t.Fatalf("expected recovered assistant response in scenario 3, got:\n%s", sse3)
	}
	ctxs3, lens3 := getRecorded()
	// Attempt 1: 4096 (fails) -> Attempt 2: 8192 (still fails, now at max) -> Attempt 3: 8192 + compacted (succeeds!)
	if len(ctxs3) != 3 || ctxs3[0] != 4096 || ctxs3[1] != 8192 || ctxs3[2] != 8192 {
		t.Fatalf("expected num_ctx sequence [4096 8192 8192], got %v", ctxs3)
	}
	if lens3[2] >= lens3[1] {
		t.Fatalf("expected message count to shrink on attempt 3 after compaction, got %v", lens3)
	}
}

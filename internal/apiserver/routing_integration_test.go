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
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
)

func TestRoutingAutoFallbackAndTwoModelDividedWorkWithCancel(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("r", 48)
	peerSecret := strings.Repeat("q", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "route-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "route-pod-b", sessionSecret, peerSecret, 60)

	_, connA, tokA, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_route", "AliceRoutePass!2026")
	connB, tokB := issueExtraDeviceToken(t, urlA, aliceCookies)

	// Fake Ollama A: has llama3:latest (digest sha256:same) and qwen2.5:7b, plus slow mode for cancel test.
	ollamaA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"0.6.0"}`))
		case "/api/tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest","digest":"sha256:same","size":1024},{"name":"qwen2.5:7b","digest":"sha256:qwen","size":1024}]}`))
		case "/api/ps":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"qwen2.5:7b"}]}`))
		case "/api/chat":
			var req struct {
				Model    string `json:"model"`
				Messages []struct {
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/x-ndjson")
			fl, _ := w.(http.Flusher)
			if len(req.Messages) > 0 && strings.Contains(req.Messages[len(req.Messages)-1].Content, "SLOW_DIVIDED") {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(10 * time.Second):
					return
				}
			}
			_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"Answer from A (` + req.Model + `)"},"done":true,"eval_count":12,"eval_duration":1000000000}` + "\n"))
			if fl != nil {
				fl.Flush()
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ollamaA.Close()

	// Fake Ollama B: has llama3:latest with identical digest sha256:same.
	ollamaB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"0.6.0"}`))
		case "/api/tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest","digest":"sha256:same","size":1024}]}`))
		case "/api/ps":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest"}]}`))
		case "/api/chat":
			var req struct {
				Model    string `json:"model"`
				Messages []struct {
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/x-ndjson")
			fl, _ := w.(http.Flusher)
			if len(req.Messages) > 0 && strings.Contains(req.Messages[len(req.Messages)-1].Content, "SLOW_DIVIDED") {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(10 * time.Second):
					return
				}
			}
			_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"Answer from B (` + req.Model + `)"},"done":true,"eval_count":15,"eval_duration":1000000000}` + "\n"))
			if fl != nil {
				fl.Flush()
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ollamaB.Close()

	// Connect both agents to Pod A.
	connReady := make(chan string, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	agentA, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       connA,
		Token:             tokA,
		DeviceName:        "device-A",
		EnableOllama:      true,
		OllamaURL:         ollamaA.URL,
		Capacity:          1,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(int64) { connReady <- "A" },
	})
	if err != nil {
		t.Fatal(err)
	}
	agentB, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       connB,
		Token:             tokB,
		DeviceName:        "device-B",
		EnableOllama:      true,
		OllamaURL:         ollamaB.URL,
		Capacity:          2,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(int64) { connReady <- "B" },
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = agentA.Run(ctx) }()
	go func() { _ = agentB.Run(ctx) }()
	<-connReady
	<-connReady
	// Wait briefly for initial heartbeat capabilities to persist.
	time.Sleep(350 * time.Millisecond)

	// Mark device-A at capacity (active_count=1/1) in DB so Auto picks device-B while pinning device-A refuses silent switch.
	if _, err := podA.DB.ExecContext(context.Background(), `UPDATE lma_connectors SET active_count=1, capacity=1 WHERE id=?`, connA); err != nil {
		t.Fatal(err)
	}

	httpClient := &http.Client{Timeout: 15 * time.Second}
	doJSON := func(method, target string, body any) (int, []byte) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, target, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		for _, c := range aliceCookies {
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

	// 1. Preview Auto route on Pod B -> selects device-B (available + loaded).
	status, body := doJSON(http.MethodPost, urlB+"/v1/routing/preview", map[string]any{
		"connector_id": "auto",
		"model":        "llama3:latest",
	})
	if status != http.StatusOK || !strings.Contains(string(body), connB) || !strings.Contains(string(body), `"eligible":true`) {
		t.Fatalf("auto preview failed: status=%d body=%s", status, string(body))
	}

	// 2. Preview Pinned busy device-A -> eligible:false, never silently replaced by device-B.
	status, body = doJSON(http.MethodPost, urlB+"/v1/routing/preview", map[string]any{
		"connector_id": connA,
		"model":        "llama3:latest",
	})
	if status != http.StatusOK || !strings.Contains(string(body), `"eligible":false`) || strings.Contains(string(body), `"connector_id":"`+connB+`"`) {
		t.Fatalf("pinned busy preview should not silently select connB: status=%d body=%s", status, string(body))
	}

	// 3. Auto chat stream routes to device-B and returns actual_route with device-B.
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/stream", map[string]any{
		"connector_id": "auto",
		"model":        "llama3:latest",
		"content":      "Hello auto router",
	})
	if status != http.StatusOK || !strings.Contains(string(body), "Answer from B (llama3:latest)") || !strings.Contains(string(body), connB) {
		t.Fatalf("auto chat stream did not route to device-B: status=%d body=%s", status, string(body))
	}

	// Free device-A for two-model divided work test.
	_, _ = podA.DB.ExecContext(context.Background(), `UPDATE lma_connectors SET active_count=0, capacity=2 WHERE id=?`, connA)

	// 4. Two-model sequential divided task shows subtask events + model/connector provenance.
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/divided", map[string]any{
		"mode":   "sequential",
		"prompt": "Plan and review a deployment",
		"roles": []map[string]any{
			{"name": "Planner", "model": "llama3:latest", "connector_id": connB, "prompt": "Create plan"},
			{"name": "Reviewer", "model": "qwen2.5:7b", "connector_id": connA, "prompt": "Review plan"},
		},
	})
	if status != http.StatusOK ||
		!strings.Contains(string(body), "event: subtask_started") ||
		!strings.Contains(string(body), "event: subtask_finished") ||
		!strings.Contains(string(body), "Answer from B (llama3:latest)") ||
		!strings.Contains(string(body), "Answer from A (qwen2.5:7b)") {
		t.Fatalf("two-model divided task failed: status=%d body=%s", status, string(body))
	}

	// 5. Cancelling a parallel divided task stops all active subtasks.
	cancelTurnID := "divided-cancel-1"
	doneDiv := make(chan string, 1)
	go func() {
		_, b := doJSON(http.MethodPost, urlB+"/v1/chat/divided", map[string]any{
			"turn_id": cancelTurnID,
			"mode":    "parallel",
			"prompt":  "SLOW_DIVIDED run both",
			"roles": []map[string]any{
				{"name": "SlowA", "model": "qwen2.5:7b", "connector_id": connA},
				{"name": "SlowB", "model": "llama3:latest", "connector_id": connB},
			},
		})
		doneDiv <- string(b)
	}()
	time.Sleep(300 * time.Millisecond)
	status, _ = doJSON(http.MethodPost, urlB+"/v1/chat/turns/"+cancelTurnID+"/cancel", nil)
	if status != http.StatusOK {
		t.Fatalf("cancel divided task status=%d, want 200", status)
	}
	divOut := <-doneDiv
	if !strings.Contains(divOut, "event: cancelled") {
		t.Fatalf("expected cancelled event for divided task, got:\n%s", divOut)
	}
}

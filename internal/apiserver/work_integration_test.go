package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/workflow"
)

func TestWorkRunThroughHTTPAndLiveConnector(t *testing.T) {
	dsn := startTempMariaDB(t)
	port := freePort(t)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	origin, _ := url.Parse("https://lma.darlinggoose.com")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt, err := Build(ctx, Config{
		Listen: fmt.Sprintf("0.0.0.0:%d", port), Port: port, PublicURL: origin,
		DSN: dsn, RBACDatabase: "lma_rbac", OAuthDatabase: "lma_oauth",
		SessionSecret: strings.Repeat("s", 48), PeerSecret: strings.Repeat("p", 48),
		PodID: "work-pod", PeerURL: baseURL, RegistrationMode: RegistrationModeOpen,
		WorkEnabled: true, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	go func() { _ = rt.Server.Run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, e := http.Get(baseURL + "/readyz")
		if e == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	_, connectorID, token, cookies := registerUserAndDevice(t, rt, baseURL, "alice_work", "AliceWorkPass!2026")
	var calls atomic.Int32
	draft := `{"schema_version":"1","status":"ready","summary":"Answer","tasks":[{"id":"answer","name":"Answer","kind":"generate","expected_output":{"output_name":"text","media_type":"text/plain"}}],"deliverables":[{"name":"answer.txt","required":true,"media_type":"text/plain","source_task_id":"answer","output_name":"text"}]}`
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.6.2"})
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{{"name": "test-model:latest", "digest": "sha256:work", "size": 4096}}})
		case "/api/ps":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{{"name": "test-model:latest", "size": 4096}}})
		case "/api/chat":
			content := "completed"
			if calls.Add(1) == 1 {
				content = draft
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"model": "test-model:latest", "message": map[string]string{"role": "assistant", "content": content}, "done": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollama.Close()
	connected := make(chan struct{}, 1)
	agent, err := connector.NewOllamaAgent(connector.OllamaAgentConfig{
		ServerURL: baseURL, ConnectorID: connectorID, Token: token, DeviceName: "work-device",
		OllamaURL: ollama.URL, Capacity: 2, HeartbeatInterval: 150 * time.Millisecond,
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected: func(int64) {
			select {
			case connected <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	agentCtx, stopAgent := context.WithCancel(ctx)
	defer stopAgent()
	go func() { _ = agent.Run(agentCtx) }()
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("connector did not connect")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	request := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var body io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			body = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, baseURL+path, body)
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	status, body := request(http.MethodGet, "/v1/projects", nil)
	if status != http.StatusOK {
		t.Fatalf("projects: %d %s", status, body)
	}
	var projects struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(body, &projects); err != nil || len(projects.Projects) == 0 {
		t.Fatalf("projects: %v %s", err, body)
	}
	projectID := projects.Projects[0].ID
	deadline = time.Now().Add(5 * time.Second)
	for {
		_, body = request(http.MethodGet, "/v1/work/capabilities", nil)
		if bytes.Contains(body, []byte(`"execution_available":true`)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("workflow readiness: %s", body)
		}
		time.Sleep(100 * time.Millisecond)
	}
	status, body = request(http.MethodPost, "/v1/projects/"+projectID+"/runs", map[string]any{"objective": "Say hello"})
	if status != http.StatusCreated && status != http.StatusAccepted {
		t.Fatalf("create run: %d %s", status, body)
	}
	var created struct {
		Run workflow.Run `json:"run"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.Run.ID == "" {
		t.Fatalf("created run: %v %s", err, body)
	}
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		status, body = request(http.MethodGet, "/v1/projects/"+projectID+"/runs/"+created.Run.ID, nil)
		if status != http.StatusOK {
			t.Fatalf("get run: %d %s", status, body)
		}
		var current struct {
			Run workflow.Run `json:"run"`
		}
		if err := json.Unmarshal(body, &current); err != nil {
			t.Fatal(err)
		}
		if current.Run.Status == workflow.RunStatusCompleted {
			if calls.Load() < 2 {
				t.Fatalf("model calls = %d", calls.Load())
			}
			return
		}
		if current.Run.Status.IsTerminal() {
			t.Fatalf("run ended %s: %s", current.Run.Status, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("run did not complete: %s", body)
}

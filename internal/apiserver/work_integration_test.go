package apiserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/security"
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
	var modelContext atomic.Int32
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
			var chatRequest struct {
				Options struct {
					NumCtx int32 `json:"num_ctx"`
				} `json:"options"`
			}
			if err := json.NewDecoder(r.Body).Decode(&chatRequest); err != nil {
				t.Errorf("decode chat request: %v", err)
			}
			modelContext.Store(chatRequest.Options.NumCtx)
			content := "completed"
			switch calls.Add(1) {
			case 1:
				content = `{"schema_version":"1","status":"ready","summary":"Answer","tasks":[]}`
			case 2:
				content = `{"value":` + draft + `}`
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"model": "test-model:latest", "message": map[string]string{"role": "assistant", "content": content}, "done": true, "prompt_eval_count": 130, "eval_count": 25})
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
	status, body = request(http.MethodPost, "/v1/projects/"+projectID+"/runs", map[string]any{"objective": "Say hello", "context_mode": "fixed", "context_max_tokens": 16384})
	if status != http.StatusCreated && status != http.StatusAccepted {
		t.Fatalf("create run: %d %s", status, body)
	}
	var created struct {
		Run workflow.Run `json:"run"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.Run.ID == "" {
		t.Fatalf("created run: %v %s", err, body)
	}
	if created.Run.Snapshot.ContextMode != "fixed" || created.Run.Snapshot.ContextMaxTokens != 16384 {
		t.Fatalf("run context settings were not persisted: %+v", created.Run.Snapshot)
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
			if calls.Load() < 3 {
				t.Fatalf("model calls = %d", calls.Load())
			}
			if modelContext.Load() != 16384 {
				t.Fatalf("workflow model context = %d, want 16384", modelContext.Load())
			}
			if current.Run.BudgetUsage.Tokens != int64(calls.Load())*155 {
				t.Fatalf("run token usage = %d for %d calls, want provider counts", current.Run.BudgetUsage.Tokens, calls.Load())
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

func TestWorkMutationApprovalAcrossPods(t *testing.T) {
	dsn := startTempMariaDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	origin, _ := url.Parse("https://lma.darlinggoose.com")
	start := func(id string) (*Runtime, string) {
		port := freePort(t)
		base := fmt.Sprintf("http://127.0.0.1:%d", port)
		rt, err := Build(ctx, Config{
			Listen: fmt.Sprintf("0.0.0.0:%d", port), Port: port, PublicURL: origin,
			DSN: dsn, RBACDatabase: "lma_rbac", OAuthDatabase: "lma_oauth",
			SessionSecret: strings.Repeat("s", 48), PeerSecret: strings.Repeat("p", 48),
			PodID: id, PeerURL: base, RegistrationMode: RegistrationModeOpen,
			WorkEnabled: true, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = rt.Close() })
		go func() { _ = rt.Server.Run(ctx) }()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := http.Get(base + "/readyz")
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return rt, base
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("work pod did not become ready")
		return nil, ""
	}
	podA, urlA := start("approval-pod-a")
	_, urlB := start("approval-pod-b")
	_, connectorID, token, cookies := registerUserAndDevice(t, podA, urlA, "alice_approval", "AliceApprovalPass!2026")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := mcp.NewManager(mcp.Config{Servers: []mcp.ServerConfig{{
		ID: "fixture-stdio", Name: "Fixture Stdio MCP", Transport: mcp.TransportStdio,
		Command: exe, Args: []string{"-test.run=TestHelperApiserverMCPStdio"},
		Env: map[string]string{"LMA_APISERVER_TEST_MCP": "1"}, Timeout: 5 * time.Second,
	}}}, "test-1.0", slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	capID := "mcp." + connectorID + ".fixture-stdio.danger_delete"
	draft := fmt.Sprintf(`{"schema_version":"1","status":"ready","summary":"Delete one item","tasks":[{"id":"delete","name":"Delete item","kind":"tool","capability_id":%q,"arguments":{"target":"item-1"},"require_approval_note":"Delete item-1","expected_output":{"output_name":"result","media_type":"application/json"}}],"deliverables":[{"name":"result.json","required":true,"media_type":"application/json","source_task_id":"delete","output_name":"result"}]}`, capID)
	var modelCalls atomic.Int32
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
			if modelCalls.Add(1) == 1 {
				content = draft
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"model": "test-model:latest", "message": map[string]string{"role": "assistant", "content": content}, "done": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollama.Close()
	connected := make(chan struct{}, 1)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL: urlA, ConnectorID: connectorID, Token: token, DeviceName: "approval-device",
		EnableOllama: true, OllamaURL: ollama.URL, MCPManager: mgr, Capacity: 4,
		HeartbeatInterval: 150 * time.Millisecond, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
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
	request := func(base, method, path string, payload any) (int, []byte) {
		t.Helper()
		var reader io.Reader
		if payload != nil {
			raw, _ := json.Marshal(payload)
			reader = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, base+path, reader)
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body
	}
	status, body := request(urlA, http.MethodGet, "/v1/projects", nil)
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
	deadline := time.Now().Add(8 * time.Second)
	for {
		_, body = request(urlB, http.MethodGet, "/v1/work/capabilities", nil)
		if bytes.Contains(body, []byte(`"execution_available":true`)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("workflow readiness: %s", body)
		}
		time.Sleep(100 * time.Millisecond)
	}
	status, body = request(urlA, http.MethodPost, "/v1/projects/"+projectID+"/runs", map[string]any{"objective": "Delete item-1 using the approved MCP tool"})
	if status != http.StatusCreated && status != http.StatusAccepted {
		t.Fatalf("create run: %d %s", status, body)
	}
	var created struct {
		Run workflow.Run `json:"run"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.Run.ID == "" {
		t.Fatalf("created: %v %s", err, body)
	}
	path := "/v1/projects/" + projectID + "/runs/" + created.Run.ID
	var approvalID string
	deadline = time.Now().Add(20 * time.Second)
	completed := false
	for time.Now().Before(deadline) {
		status, body = request(urlB, http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("get run: %d %s", status, body)
		}
		var current struct {
			Run       workflow.Run `json:"run"`
			Approvals []struct {
				ID     string `json:"id"`
				Target string `json:"target"`
			} `json:"approvals"`
		}
		if err := json.Unmarshal(body, &current); err != nil {
			t.Fatal(err)
		}
		if current.Run.Status.IsTerminal() {
			t.Fatalf("run ended before approval: %s", body)
		}
		if current.Run.Status == workflow.RunStatusWaitingApproval && len(current.Approvals) == 1 {
			approvalID = current.Approvals[0].ID
			if current.Approvals[0].Target != connectorID {
				t.Fatalf("approval target: %s", body)
			}
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if approvalID == "" {
		t.Fatalf("approval was not requested: %s", body)
	}
	decisionPath := path + "/approvals/" + approvalID
	status, body = request(urlB, http.MethodPost, decisionPath, map[string]any{"approve": true})
	if status != http.StatusOK {
		t.Fatalf("approve: %d %s", status, body)
	}
	status, body = request(urlA, http.MethodPost, decisionPath, map[string]any{"approve": true})
	if status != http.StatusConflict {
		t.Fatalf("duplicate approval: %d %s", status, body)
	}
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		status, body = request(urlA, http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("get approved run: %d %s", status, body)
		}
		var current struct {
			Run workflow.Run `json:"run"`
		}
		if err := json.Unmarshal(body, &current); err != nil {
			t.Fatal(err)
		}
		if current.Run.Status == workflow.RunStatusCompleted {
			completed = true
			break
		}
		if current.Run.Status.IsTerminal() {
			t.Fatalf("approved run ended %s: %s", current.Run.Status, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !completed {
		t.Fatalf("approved mutation did not complete: %s", body)
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var opRaw string
	if err := db.QueryRowContext(ctx, `SELECT record_json FROM lma_workflow_mutations WHERE run_id=? AND task_id='delete'`, created.Run.ID).Scan(&opRaw); err != nil {
		t.Fatal(err)
	}
	var op security.MutationRecord
	if err := json.Unmarshal([]byte(opRaw), &op); err != nil {
		t.Fatal(err)
	}
	if op.Status != security.MutationConfirmedSucceeded || op.ProviderReceiptID == "" {
		t.Fatalf("mutation outcome missing: %+v", op)
	}
	// Simulate a persisted lost response to exercise the HTTP reconciliation path.
	op.Status = security.MutationUnknownEffect
	op.ProviderReceiptID = ""
	updatedOpRaw, _ := json.Marshal(op)
	if _, err := db.ExecContext(ctx, `UPDATE lma_workflow_mutations SET status=?,record_json=? WHERE op_id=?`, string(op.Status), string(updatedOpRaw), op.OpID); err != nil {
		t.Fatal(err)
	}
	status, body = request(urlB, http.MethodGet, path, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"unknown_effect"`)) {
		t.Fatalf("unknown outcome not visible: %d %s", status, body)
	}
	status, body = request(urlB, http.MethodPost, path+"/mutations/"+op.OpID+"/reconcile", map[string]any{"confirmed_succeeded": true, "note": "Verified provider receipt"})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"confirmed_succeeded"`)) {
		t.Fatalf("reconcile: %d %s", status, body)
	}
}

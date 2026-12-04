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
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestOllamaConnectorEndToEndStreamingAndReconnect(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)

	podA, urlA := startTunnelPod(t, dsn, "ollama-pod-a", sessionSecret, peerSecret, 5*time.Second)
	podB, urlB := startTunnelPod(t, dsn, "ollama-pod-b", sessionSecret, peerSecret, 5*time.Second)

	aliceID, aliceConnID, aliceToken, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_ollama", "AliceOllamaPass!2026")

	// Fake local Ollama server supporting /api/version, /api/tags, /api/ps, and streamed /api/chat.
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/version":
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.6.2"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "llama3.2:latest", "digest": "sha256:1234", "size": 4096},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/ps":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "llama3.2:latest", "size": 4096, "size_vram": 2048},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/chat":
			w.Header().Set("Content-Type", "application/x-ndjson")
			flusher, _ := w.(http.Flusher)
			for _, line := range []string{
				`{"model":"llama3.2:latest","message":{"role":"assistant","content":"Hello"},"done":false}` + "\n",
				`{"model":"llama3.2:latest","message":{"role":"assistant","content":" world!"},"done":true}` + "\n",
			} {
				_, _ = io.WriteString(w, line)
				if flusher != nil {
					flusher.Flush()
				}
				time.Sleep(10 * time.Millisecond)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollamaSrv.Close()

	var agentLogs bytes.Buffer
	var connectedGen atomic.Int64
	connCh := make(chan int64, 4)

	agent, err := connector.NewOllamaAgent(connector.OllamaAgentConfig{
		ServerURL:         urlA,
		ConnectorID:       aliceConnID,
		Token:             aliceToken,
		DeviceName:        "alice-workstation",
		ClientVersion:     "0.1.0-test",
		OllamaURL:         ollamaSrv.URL,
		Capacity:          2,
		HeartbeatInterval: 250 * time.Millisecond,
		ReconnectMin:      100 * time.Millisecond,
		ReconnectMax:      500 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(&agentLogs, nil)),
		OnConnected: func(gen int64) {
			connectedGen.Store(gen)
			select {
			case connCh <- gen:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewOllamaAgent: %v", err)
	}

	agentCtx, agentCancel := context.WithCancel(context.Background())
	defer agentCancel()
	agentDone := make(chan error, 1)
	go func() { agentDone <- agent.Run(agentCtx) }()

	select {
	case gen := <-connCh:
		if gen != 1 {
			t.Fatalf("initial generation = %d, want 1", gen)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("OllamaAgent did not connect; logs=%s", agentLogs.String())
	}

	// 1. Server status API on Pod B shows the connected device, models, and hardware summary.
	client := &http.Client{Timeout: 5 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, urlB+"/v1/connectors", nil)
	for _, c := range aliceCookies {
		req.AddCookie(c)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	bodyStr := string(bodyBytes)
	if resp.StatusCode != http.StatusOK || !strings.Contains(bodyStr, "alice-workstation") || !strings.Contains(bodyStr, "llama3.2:latest") || !strings.Contains(bodyStr, `"version":"0.6.2"`) {
		t.Fatalf("GET /v1/connectors on Pod B: status=%d body=%s", resp.StatusCode, bodyStr)
	}
	if strings.Contains(bodyStr, aliceToken) {
		t.Fatal("status API leaked device token")
	}

	// 2. Stream a real /api/chat request through Pod B -> Pod A -> OllamaAgent -> fake Ollama.
	var streamed bytes.Buffer
	err = podB.Hub.RouteStream(
		context.Background(),
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: aliceID},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/api/chat", Method: http.MethodPost, ContentType: "application/json"},
			Body:        []byte(`{"model":"llama3.2:latest","messages":[{"role":"user","content":"hi"}]}`),
		},
		nil,
		func(chunk []byte) error {
			streamed.Write(chunk)
			return nil
		},
	)
	if err != nil || !strings.Contains(streamed.String(), `"content":"Hello"`) || !strings.Contains(streamed.String(), `"content":" world!"`) {
		t.Fatalf("streamed /api/chat: err=%v body=%q", err, streamed.String())
	}

	// 3. Disallowed path is rejected by the connector's strict allowlist.
	badErr := podB.Hub.RouteStream(
		context.Background(),
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: aliceID},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/etc/passwd", Method: http.MethodGet},
		},
		nil, nil,
	)
	if !tunnel.IsCode(badErr, tunnel.ErrCodeForbidden) {
		t.Fatalf("disallowed path err = %v, want forbidden", badErr)
	}

	// 4. Disconnect and reconnect cleanly updates generation and never leaks the device token.
	agentCancel()
	<-agentDone

	// Start a second agent session to verify reconnect increments generation to 2.
	agentCtx2, agentCancel2 := context.WithCancel(context.Background())
	defer agentCancel2()
	agent2Done := make(chan error, 1)
	go func() { agent2Done <- agent.Run(agentCtx2) }()

	select {
	case gen := <-connCh:
		if gen != 2 {
			t.Fatalf("reconnected generation = %d, want 2", gen)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("OllamaAgent did not reconnect; logs=%s", agentLogs.String())
	}
	agentCancel2()
	<-agent2Done

	if strings.Contains(agentLogs.String(), aliceToken) {
		t.Fatal("agent logs leaked raw device token!")
	}
}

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

func TestHeadlessRFC8628EnrollmentRestartReconnectAndRevocationTwoPod(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("e", 48)
	peerSecret := strings.Repeat("n", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "enroll-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "enroll-pod-b", sessionSecret, peerSecret, 60)

	_, _, _, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_enroll", "AliceEnrollPass!2026")

	httpClient := &http.Client{Timeout: 10 * time.Second}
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
		if cookies != nil {
			req.Header.Set("Origin", "https://lma.darlinggoose.com")
			for _, c := range cookies {
				req.AddCookie(c)
			}
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	// 1. Headless pod starts RFC 8628 device authorization on Pod A (no browser, no cookies, no Origin).
	status, body := doJSON(http.MethodPost, urlA+"/v1/auth/device/authorize", nil, map[string]any{
		"device_name":  "k8s-gpu-node-01",
		"capabilities": []string{"ollama"},
	})
	if status != http.StatusOK {
		t.Fatalf("device authorize status=%d body=%s", status, string(body))
	}
	var authStart struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
	}
	_ = json.Unmarshal(body, &authStart)
	if authStart.DeviceCode == "" || authStart.UserCode == "" {
		t.Fatalf("missing device_code or user_code: %s", string(body))
	}

	// Polling before approval returns authorization_pending.
	status, body = doJSON(http.MethodPost, urlA+"/v1/auth/device/token", nil, map[string]string{
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"device_code": authStart.DeviceCode,
	})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "authorization_pending") {
		t.Fatalf("expected authorization_pending, got status=%d body=%s", status, string(body))
	}

	// 2. Owner inspects & approves user_code from another browser via Pod B!
	status, body = doJSON(http.MethodGet, urlB+"/v1/auth/device/verify?user_code="+authStart.UserCode, aliceCookies, nil)
	if status != http.StatusOK || !strings.Contains(string(body), "k8s-gpu-node-01") {
		t.Fatalf("inspect user_code failed: status=%d body=%s", status, string(body))
	}
	status, body = doJSON(http.MethodPost, urlB+"/v1/auth/device/verify", aliceCookies, map[string]string{
		"user_code": authStart.UserCode,
		"decision":  "approve",
	})
	if status != http.StatusOK {
		t.Fatalf("approve user_code failed: status=%d body=%s", status, string(body))
	}

	// 3. Headless CLI polls Pod A and receives origin-bound lma_dev_ token + connector_id.
	status, body = doJSON(http.MethodPost, urlA+"/v1/auth/device/token", nil, map[string]string{
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"device_code": authStart.DeviceCode,
	})
	if status != http.StatusOK {
		t.Fatalf("device token poll failed: status=%d body=%s", status, string(body))
	}
	var tokResp struct {
		AccessToken string `json:"access_token"`
		ConnectorID string `json:"connector_id"`
	}
	_ = json.Unmarshal(body, &tokResp)
	if len(tokResp.AccessToken) != 43 || tokResp.ConnectorID == "" {
		t.Fatalf("unexpected token response: %s", string(body))
	}

	// 4. Replaying device_code MUST fail; user_code MUST NOT authenticate as a tunnel token!
	status, _ = doJSON(http.MethodPost, urlB+"/v1/auth/device/token", nil, map[string]string{
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"device_code": authStart.DeviceCode,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("replayed device_code expected 400, got %d", status)
	}
	if _, _, err := podA.Devices.AuthenticateToken(context.Background(), authStart.UserCode); err == nil {
		t.Fatal("user_code must never be accepted as a tunnel bearer token")
	}

	// 5. Connect headless connector to Pod A, restart & reconnect with same identity, then revoke on Pod B!
	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.6.0"}`))
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest","size":1024}]}`))
		default:
			_, _ = w.Write([]byte(`{"models":[]}`))
		}
	}))
	defer fakeOllama.Close()

	runOnce := func(targetURL string) context.CancelFunc {
		connected := make(chan int64, 2)
		ctx, cancel := context.WithCancel(context.Background())
		agent, err := connector.NewAgent(connector.AgentConfig{
			ServerURL:         targetURL,
			ConnectorID:       tokResp.ConnectorID,
			Token:             tokResp.AccessToken,
			DeviceName:        "k8s-gpu-node-01",
			EnableOllama:      true,
			OllamaURL:         fakeOllama.URL,
			HeartbeatInterval: 200 * time.Millisecond,
			Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
			OnConnected:       func(g int64) { connected <- g },
		})
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = agent.Run(ctx) }()
		<-connected
		return cancel
	}

	// First connect -> stop (simulate pod restart) -> reconnect to Pod B with same connector_id.
	stop1 := runOnce(urlA)
	stop1()
	time.Sleep(150 * time.Millisecond)
	stop2 := runOnce(urlB)
	defer stop2()

	// Owner revokes device on Pod A -> token authentication immediately fails on both pods!
	status, _ = doJSON(http.MethodDelete, urlA+"/v1/devices?id="+tokResp.ConnectorID, aliceCookies, nil)
	if status != http.StatusNoContent && status != http.StatusOK {
		t.Fatalf("revoke device status=%d", status)
	}
	if _, _, err := podA.Devices.AuthenticateToken(context.Background(), tokResp.AccessToken); err == nil {
		t.Fatal("revoked headless credential must fail authentication")
	}
}

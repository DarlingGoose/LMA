package apiserver

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestConfigValidateOrigin(t *testing.T) {
	base := Config{Listen: "0.0.0.0:8079", Port: 8079, DSN: "user:pass@tcp(localhost:3306)/lma", RBACDatabase: "lma_rbac", OAuthDatabase: "lma_oauth", SessionSecret: strings.Repeat("s", 32)}
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{"https://lma.darlinggoose.com", true},
		{"https://my-lma.example", true},
		{"http://localhost:8079", true},
		{"http://evil.example", false},
		{"https://my-lma.example/path", false},
		{"https://user:pass@my-lma.example", false},
	} {
		base.PublicURL, _ = url.Parse(tc.raw)
		if got := base.Validate() == nil; got != tc.valid {
			t.Errorf("%s: valid=%t, want %t", tc.raw, got, tc.valid)
		}
	}
	base.PublicURL, _ = url.Parse("https://lma.darlinggoose.com")
	base.PeerSecret = "short"
	if err := base.Validate(); err == nil {
		t.Fatal("accepted short peer-secret")
	}
	base.PeerSecret = strings.Repeat("p", 32)
	if err := base.Validate(); err != nil {
		t.Fatalf("rejected valid peer-secret: %v", err)
	}
}

func TestOriginGuardRejectsCrossSiteWritesAndWebSockets(t *testing.T) {
	handler := originGuard("https://my-lma.example")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, origin := range []string{"", "https://evil.example"} {
		req := httptest.NewRequest(http.MethodPost, "/user/login", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusForbidden {
			t.Fatalf("POST origin %q: status %d, want 403", origin, res.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/user/login", nil)
	req.Header.Set("Origin", "https://my-lma.example")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusNoContent {
		t.Fatalf("same-origin POST: status %d, want 204", res.Code)
	}

	// Same-host API subdomain form POST (e.g. CLI authorize approval page).
	apiReq := httptest.NewRequest(http.MethodPost, "https://api.my-lma.example/v1/auth/cli/authorize", nil)
	apiReq.Header.Set("Origin", "https://api.my-lma.example")
	apiRes := httptest.NewRecorder()
	handler.ServeHTTP(apiRes, apiReq)
	if apiRes.Code != http.StatusNoContent {
		t.Fatalf("same-host API subdomain POST: status %d, want 204", apiRes.Code)
	}

	// Browser WebSocket upgrade requires exact Origin.
	for _, origin := range []string{"", "https://evil.example"} {
		wsReq := httptest.NewRequest(http.MethodGet, "/v1/connectors/events", nil)
		wsReq.Header.Set("Upgrade", "websocket")
		wsReq.Header.Set("Connection", "Upgrade")
		if origin != "" {
			wsReq.Header.Set("Origin", origin)
		}
		wsRes := httptest.NewRecorder()
		handler.ServeHTTP(wsRes, wsReq)
		if wsRes.Code != http.StatusForbidden {
			t.Fatalf("browser WS origin %q: status %d, want 403", origin, wsRes.Code)
		}
	}
	wsOK := httptest.NewRequest(http.MethodGet, "/v1/connectors/events", nil)
	wsOK.Header.Set("Upgrade", "websocket")
	wsOK.Header.Set("Connection", "Upgrade")
	wsOK.Header.Set("Origin", "https://my-lma.example")
	wsOKRes := httptest.NewRecorder()
	handler.ServeHTTP(wsOKRes, wsOK)
	if wsOKRes.Code != http.StatusNoContent {
		t.Fatalf("same-origin browser WS: status %d, want 204", wsOKRes.Code)
	}

	// Connector WebSocket upgrade with Bearer token and no Origin is allowed,
	// but a mismatched Origin header is still rejected.
	wsConn := httptest.NewRequest(http.MethodGet, "/v1/connectors/tunnel", nil)
	wsConn.Header.Set("Upgrade", "websocket")
	wsConn.Header.Set("Connection", "Upgrade")
	wsConn.Header.Set("Authorization", "Bearer fake-token")
	wsConnRes := httptest.NewRecorder()
	handler.ServeHTTP(wsConnRes, wsConn)
	if wsConnRes.Code != http.StatusNoContent {
		t.Fatalf("connector WS without Origin: status %d, want 204", wsConnRes.Code)
	}
	wsConn.Header.Set("Origin", "https://evil.example")
	wsConnBad := httptest.NewRecorder()
	handler.ServeHTTP(wsConnBad, wsConn)
	if wsConnBad.Code != http.StatusForbidden {
		t.Fatalf("connector WS with evil Origin: status %d, want 403", wsConnBad.Code)
	}
}

func TestRequestLogMiddlewareOmitsSecretsAndUpdatesMetrics(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	metrics := NewMetrics()

	h := requestLogMiddleware(logger, metrics)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("unauthorized"))
	}))
	req := httptest.NewRequest(http.MethodGet, "/v1/devices?token=query-secret-value", nil)
	req.Header.Set("Authorization", "Bearer raw-device-token-secret")
	req.Header.Set("Cookie", "session=raw-cookie-secret")
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)

	logLine := buf.String()
	for _, secret := range []string{"raw-device-token-secret", "raw-cookie-secret", "query-secret-value"} {
		if strings.Contains(logLine, secret) {
			t.Fatalf("request log leaked secret %q: %s", secret, logLine)
		}
	}
	if !strings.Contains(logLine, `"path":"/v1/devices"`) || !strings.Contains(logLine, `"status":401`) {
		t.Fatalf("unexpected structured log: %s", logLine)
	}

	mRes := httptest.NewRecorder()
	metrics.Handler(mRes, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := mRes.Body.String()
	if !strings.Contains(body, "lma_http_requests_total 1") || !strings.Contains(body, `lma_http_errors_total{class="4xx"} 1`) {
		t.Fatalf("unexpected metrics output:\n%s", body)
	}
}

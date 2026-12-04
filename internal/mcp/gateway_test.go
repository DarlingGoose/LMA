package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestValidateLoopbackListen(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:8765", "[::1]:8765", "localhost:8765"} {
		if err := ValidateLoopbackListen(ok); err != nil {
			t.Errorf("ValidateLoopbackListen(%q) unexpected error: %v", ok, err)
		}
	}
	for _, bad := range []string{"0.0.0.0:8765", "[::]:8765", "192.168.1.5:8765", "example.com:8765", "127.0.0.1"} {
		if err := ValidateLoopbackListen(bad); err == nil {
			t.Errorf("ValidateLoopbackListen(%q) expected error, got nil", bad)
		}
	}
}

func TestGatewayHTTPHandlerHardening(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer upstream.Close()

	gw, err := NewGateway(GatewayConfig{
		ServerURL:   upstream.URL,
		AccessToken: "upstream-secret-token-1234567890",
	})
	if err != nil {
		t.Fatal(err)
	}
	localToken, err := GenerateLocalToken()
	if err != nil {
		t.Fatal(err)
	}
	h, err := gw.HTTPHandler(localToken)
	if err != nil {
		t.Fatal(err)
	}

	rpcBody := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	// Missing Authorization -> 401
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/mcp", strings.NewReader(rpcBody))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", rec.Code)
	}

	// Wrong Authorization -> 401
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/mcp", strings.NewReader(rpcBody))
	req.Header.Set("Authorization", "Bearer wrong-token-value")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong auth status = %d, want 401", rec.Code)
	}

	// Browser Origin header -> 403
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/mcp", strings.NewReader(rpcBody))
	req.Header.Set("Authorization", "Bearer "+localToken)
	req.Header.Set("Origin", "https://evil.example")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("origin header status = %d, want 403", rec.Code)
	}

	// Non-loopback Host header (DNS rebinding) -> 403
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/mcp", strings.NewReader(rpcBody))
	req.Host = "rebind.evil.example:8765"
	req.Header.Set("Authorization", "Bearer "+localToken)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback host status = %d, want 403", rec.Code)
	}

	// Valid loopback + Bearer + no Origin -> 200
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/mcp", strings.NewReader(rpcBody))
	req.Header.Set("Authorization", "Bearer "+localToken)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"result":{}`) {
		t.Fatalf("valid ping status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestGatewayStdioCancellationAndTokenRedaction(t *testing.T) {
	canceledUpstream := make(chan struct{}, 1)
	upstreamToken := "super-secret-upstream-token-value-9999"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/mcp/servers":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"srv1","connector_id":"conn1","name":"Srv1","transport":"stdio","enabled":true,"healthy":true,"tools":[{"name":"slow","description":"slow tool","input_schema":{"type":"object"},"schema_hash":"h1","allowed":true}]}]}`))
		case "/v1/mcp/servers/srv1/tools/slow/call":
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
				canceledUpstream <- struct{}{}
				return
			case <-time.After(5 * time.Second):
				w.WriteHeader(http.StatusGatewayTimeout)
			}
		default:
			// Echo secret in an error to verify gateway redacts it before returning to local client.
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("failed with " + upstreamToken))
		}
	}))
	defer upstream.Close()

	gw, err := NewGateway(GatewayConfig{
		ServerURL:   upstream.URL,
		AccessToken: upstreamToken,
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- gw.ServeStdio(context.Background(), inR, outW)
		_ = outW.Close()
	}()

	dec := json.NewDecoder(outR)
	writeLine := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = inW.Write(append(b, '\n'))
	}

	// 1. Discover tools.
	writeLine(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	var listResp gatewayRPCResponse
	if err := dec.Decode(&listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if listResp.Error != nil {
		t.Fatalf("tools/list error: %+v", listResp.Error)
	}

	// 2. Start slow call (id=2), then send notifications/cancelled for id=2.
	writeLine(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": "srv1__slow", "arguments": map[string]any{}},
	})
	time.Sleep(100 * time.Millisecond)
	writeLine(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/cancelled",
		"params":  map[string]any{"requestId": 2},
	})

	select {
	case <-canceledUpstream:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream HTTP call was not cancelled on notifications/cancelled")
	}

	var callResp gatewayRPCResponse
	if err := dec.Decode(&callResp); err != nil {
		t.Fatalf("decode cancelled call: %v", err)
	}
	if callResp.Error == nil || callResp.Error.Code != -32800 {
		t.Fatalf("expected cancellation error -32800, got %+v", callResp)
	}

	// 3. Verify token redaction in error mapping.
	errMapped := gw.mapHTTPAPIError(http.StatusInternalServerError, []byte("leaked "+upstreamToken))
	if bytes.Contains([]byte(errMapped.Message), []byte(upstreamToken)) {
		t.Fatalf("upstream token leaked into RPC error: %q", errMapped.Message)
	}

	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatalf("ServeStdio exit error: %v", err)
	}
}

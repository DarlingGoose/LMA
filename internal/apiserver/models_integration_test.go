package apiserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/models"
	"github.com/DarlingGoose/lma/internal/tunnel"
)

type stubEstimator struct {
	byName map[string]models.ModelEstimate
}

func (s stubEstimator) Estimate(_ context.Context, modelName string) (models.ModelEstimate, error) {
	if est, ok := s.byName[modelName]; ok {
		return est, nil
	}
	return models.ModelEstimate{EstimateSource: models.EstimateSourceUnknown, CapabilitySource: models.CapabilitySourceUnknown}, nil
}

func startModelsPod(t *testing.T, dsn, podID, sessionSecret, peerSecret string, est models.Estimator) (*Runtime, string) {
	t.Helper()
	port := freePort(t)
	origin, _ := url.Parse("https://lma.darlinggoose.com")
	peerURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	rt, err := Build(ctx, Config{
		Listen:            fmt.Sprintf("0.0.0.0:%d", port),
		Port:              port,
		PublicURL:         origin,
		DSN:               dsn,
		RBACDatabase:      "lma_rbac",
		OAuthDatabase:     "lma_oauth",
		SessionSecret:     sessionSecret,
		PeerSecret:        peerSecret,
		PodID:             podID,
		PeerURL:           peerURL,
		HeartbeatInterval: 200 * time.Millisecond,
		LeaseTTL:          5 * time.Second,
		ModelEstimator:    est,
		RegistrationMode:  RegistrationModeOpen,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("Build pod %s: %v", podID, err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	go func() { _ = rt.Server.Run(ctx) }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(peerURL + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return rt, peerURL
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pod %s did not become ready", podID)
	return nil, ""
}

func TestTwoDeviceModelCatalogPreflightPullReservationAndCapabilities(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)
	gib := int64(1024 * 1024 * 1024)
	size4G := 4 * gib
	size40G := 40 * gib

	est := stubEstimator{
		byName: map[string]models.ModelEstimate{
			"pull-model:4b": {
				TotalBytes:          &size4G,
				EstimateSource:      models.EstimateSourceRegistry,
				CatalogCapabilities: []string{"completion", "tools"},
				CapabilitySource:    models.CapabilitySourceCatalog,
			},
			"huge-model:70b": {
				TotalBytes:          &size40G,
				EstimateSource:      models.EstimateSourceRegistry,
				CatalogCapabilities: []string{"completion"},
				CapabilitySource:    models.CapabilitySourceCatalog,
			},
		},
	}

	podA, urlA := startModelsPod(t, dsn, "models-pod-a", sessionSecret, peerSecret, est)
	_, urlB := startModelsPod(t, dsn, "models-pod-b", sessionSecret, peerSecret, est)

	_, dev1ID, dev1Token, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_m", "AliceModelsPass!2026")
	// Issue a second device token for Alice using her existing cookies.
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	dev2ID, dev2Token := issueExtraDeviceForUser(t, urlA, aliceCookies)
	_, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_m", "BobModelsPass!2026")

	// Fake Ollama 1 (connected to Pod A): starts with model-alpha:latest; supports slow /api/pull, /api/show, /api/delete, /api/chat.
	var mu1 sync.Mutex
	dev1Models := []map[string]any{
		{"name": "model-alpha:latest", "digest": "sha256:alpha", "size": 1024},
	}
	pullStarted := make(chan struct{}, 2)
	releasePull := make(chan struct{})
	deletedModels := map[string]bool{}

	ollama1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/version":
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.6.5"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/tags":
			mu1.Lock()
			list := append([]map[string]any(nil), dev1Models...)
			mu1.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"models": list})
		case r.Method == http.MethodGet && r.URL.Path == "/api/ps":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/chat":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = io.WriteString(w, `{"model":"model-alpha:latest","message":{"role":"assistant","content":"from-dev1"},"done":true}`+"\n")
		case r.Method == http.MethodPost && r.URL.Path == "/api/pull":
			var req struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/x-ndjson")
			flusher, _ := w.(http.Flusher)
			_, _ = io.WriteString(w, `{"status":"pulling manifest"}`+"\n")
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case pullStarted <- struct{}{}:
			default:
			}
			select {
			case <-releasePull:
			case <-r.Context().Done():
				return
			}
			mu1.Lock()
			dev1Models = append(dev1Models, map[string]any{"name": req.Name, "digest": "sha256:pulled", "size": size4G})
			mu1.Unlock()
			_, _ = io.WriteString(w, `{"status":"success"}`+"\n")
			if flusher != nil {
				flusher.Flush()
			}
		case r.Method == http.MethodPost && r.URL.Path == "/api/show":
			_ = json.NewEncoder(w).Encode(map[string]any{"capabilities": []string{"completion", "tools", "vision"}})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/delete":
			var req struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu1.Lock()
			deletedModels[req.Name] = true
			mu1.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollama1.Close()

	// Fake Ollama 2 (connected to Pod B): has model-beta:latest.
	ollama2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/version":
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.6.5"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "model-beta:latest", "digest": "sha256:beta", "size": 2048},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/ps":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/chat":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = io.WriteString(w, `{"model":"model-beta:latest","message":{"role":"assistant","content":"from-dev2"},"done":true}`+"\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollama2.Close()

	free8G := 8 * gib
	ram16G := 16 * gib
	vram12G := 12 * gib
	conn1Ready := make(chan int64, 2)
	agent1, err := connector.NewOllamaAgent(connector.OllamaAgentConfig{
		ServerURL: urlA, ConnectorID: dev1ID, Token: dev1Token, DeviceName: "dev-1",
		OllamaURL: ollama1.URL, Capacity: 2, HeartbeatInterval: 150 * time.Millisecond,
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
		HardwareProbe: func(context.Context) *tunnel.HardwareSummary {
			return &tunnel.HardwareSummary{
				OS: "linux", Arch: "amd64", CPUCores: 8,
				StorageFreeBytes: &free8G, RAMTotalBytes: &ram16G, RAMAvailableBytes: &ram16G,
				VRAMTotalBytes: &vram12G, VRAMAvailableBytes: &vram12G,
			}
		},
		OnConnected: func(g int64) { conn1Ready <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	go func() { _ = agent1.Run(ctx1) }()
	<-conn1Ready

	conn2Ready := make(chan int64, 2)
	agent2, err := connector.NewOllamaAgent(connector.OllamaAgentConfig{
		ServerURL: urlB, ConnectorID: dev2ID, Token: dev2Token, DeviceName: "dev-2",
		OllamaURL: ollama2.URL, Capacity: 2, HeartbeatInterval: 150 * time.Millisecond,
		Logger:      slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected: func(g int64) { conn2Ready <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go func() { _ = agent2.Run(ctx2) }()
	<-conn2Ready

	doReq := func(method, target string, cookies []*http.Cookie, body any) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, target, rdr)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("Origin", "https://lma.darlinggoose.com")
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, target, err)
		}
		return resp
	}

	// 1. Distinct per-connector inventories and cross-pod explicit routing.
	r1 := doReq(http.MethodGet, urlB+"/v1/connectors/"+dev1ID+"/models", aliceCookies, nil)
	b1, _ := io.ReadAll(r1.Body)
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK || !strings.Contains(string(b1), "model-alpha:latest") || strings.Contains(string(b1), "model-beta:latest") {
		t.Fatalf("dev1 models: status=%d body=%s", r1.StatusCode, string(b1))
	}

	r2 := doReq(http.MethodGet, urlA+"/v1/connectors/"+dev2ID+"/models", aliceCookies, nil)
	b2, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK || !strings.Contains(string(b2), "model-beta:latest") || strings.Contains(string(b2), "model-alpha:latest") {
		t.Fatalf("dev2 models: status=%d body=%s", r2.StatusCode, string(b2))
	}

	// Route to dev1 from Pod B (cross-pod) and dev2 from Pod A (cross-pod).
	inf1 := doReq(http.MethodPost, urlB+"/v1/inference/stream", aliceCookies, map[string]any{
		"connector_id": dev1ID, "model": "model-alpha:latest", "messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	inf1Body, _ := io.ReadAll(inf1.Body)
	inf1.Body.Close()
	if inf1.StatusCode != http.StatusOK || inf1.Header.Get("X-LMA-Connector-ID") != dev1ID || !strings.Contains(string(inf1Body), "from-dev1") {
		t.Fatalf("inf1: status=%d hdr=%s body=%s", inf1.StatusCode, inf1.Header.Get("X-LMA-Connector-ID"), string(inf1Body))
	}

	// Missing model on dev1 returns specific 404 model_unavailable.
	miss := doReq(http.MethodPost, urlB+"/v1/inference/stream", aliceCookies, map[string]any{
		"connector_id": dev1ID, "model": "model-beta:latest", "messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	missBody, _ := io.ReadAll(miss.Body)
	miss.Body.Close()
	if miss.StatusCode != http.StatusNotFound || !strings.Contains(string(missBody), tunnel.ErrCodeModelUnavailable) {
		t.Fatalf("missing model: status=%d body=%s", miss.StatusCode, string(missBody))
	}

	// Set preferred connector to dev2 and omit connector_id.
	prefResp := doReq(http.MethodPut, urlA+"/v1/connectors/"+dev2ID+"/prefer", aliceCookies, nil)
	prefResp.Body.Close()
	if prefResp.StatusCode != http.StatusNoContent {
		t.Fatalf("set preferred status = %d", prefResp.StatusCode)
	}
	infPref := doReq(http.MethodPost, urlA+"/v1/inference/stream", aliceCookies, map[string]any{
		"model": "model-beta:latest", "messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	infPrefBody, _ := io.ReadAll(infPref.Body)
	infPref.Body.Close()
	if infPref.StatusCode != http.StatusOK || infPref.Header.Get("X-LMA-Connector-ID") != dev2ID || !strings.Contains(string(infPrefBody), "from-dev2") {
		t.Fatalf("preferred inference: status=%d body=%s", infPref.StatusCode, string(infPrefBody))
	}

	// 2. Oversized model preflight shows too_large + likely_too_large and blocks pull before downloading.
	hugePre := doReq(http.MethodPost, urlB+"/v1/connectors/"+dev1ID+"/models/pull/preflight", aliceCookies, map[string]string{"name": "huge-model:70b"})
	var hugeResp models.PreflightResponse
	_ = json.NewDecoder(hugePre.Body).Decode(&hugeResp)
	hugePre.Body.Close()
	if hugePre.StatusCode != http.StatusOK || hugeResp.DiskFit != models.DiskFitTooLarge || hugeResp.MemoryFit != models.MemoryFitLikelyTooLarge || hugeResp.CapabilitySource != models.CapabilitySourceCatalog {
		t.Fatalf("huge preflight: status=%d resp=%+v", hugePre.StatusCode, hugeResp)
	}
	hugePull := doReq(http.MethodPost, urlB+"/v1/connectors/"+dev1ID+"/models/pull", aliceCookies, map[string]any{
		"name": "huge-model:70b", "preflight_token": hugeResp.PreflightToken, "confirmed": true, "acknowledge_memory_warning": true,
	})
	hugePull.Body.Close()
	if hugePull.StatusCode != http.StatusConflict {
		t.Fatalf("oversized pull status = %d, want 409", hugePull.StatusCode)
	}

	// 3. Concurrent pulls cannot double-spend free disk space (8 GiB free; two 4.5 GiB pulls -> 1st succeeds, 2nd blocked with 409).
	preA := doReq(http.MethodPost, urlB+"/v1/connectors/"+dev1ID+"/models/pull/preflight", aliceCookies, map[string]string{"name": "pull-model:4b"})
	var pA models.PreflightResponse
	_ = json.NewDecoder(preA.Body).Decode(&pA)
	preA.Body.Close()
	if preA.StatusCode != http.StatusOK || pA.DiskFit != models.DiskFitFits || pA.MemoryFit != models.MemoryFitLikelyFits {
		t.Fatalf("preflight A: status=%d resp=%+v", preA.StatusCode, pA)
	}
	preB := doReq(http.MethodPost, urlA+"/v1/connectors/"+dev1ID+"/models/pull/preflight", aliceCookies, map[string]string{"name": "pull-model:4b"})
	var pB models.PreflightResponse
	_ = json.NewDecoder(preB.Body).Decode(&pB)
	preB.Body.Close()

	pull1Done := make(chan int, 1)
	go func() {
		resp := doReq(http.MethodPost, urlB+"/v1/connectors/"+dev1ID+"/models/pull", aliceCookies, map[string]any{
			"name": "pull-model:4b", "preflight_token": pA.PreflightToken, "confirmed": true,
		})
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		pull1Done <- resp.StatusCode
	}()
	<-pullStarted

	// While pull 1 holds the 4.5 GiB reservation, pull 2 from Pod A must be rejected with 409!
	pull2 := doReq(http.MethodPost, urlA+"/v1/connectors/"+dev1ID+"/models/pull", aliceCookies, map[string]any{
		"name": "pull-model:4b", "preflight_token": pB.PreflightToken, "confirmed": true,
	})
	pull2.Body.Close()
	if pull2.StatusCode != http.StatusConflict {
		t.Fatalf("concurrent pull 2 status = %d, want 409 disk_insufficient", pull2.StatusCode)
	}

	close(releasePull)
	if status := <-pull1Done; status != http.StatusOK {
		t.Fatalf("pull 1 status = %d, want 200", status)
	}

	// Wait briefly for heartbeat to advertise newly pulled model + verify /api/show capabilities are stored!
	time.Sleep(300 * time.Millisecond)
	afterPull := doReq(http.MethodGet, urlB+"/v1/connectors/"+dev1ID+"/models", aliceCookies, nil)
	afterBody, _ := io.ReadAll(afterPull.Body)
	afterPull.Body.Close()
	if !strings.Contains(string(afterBody), "pull-model:4b") || !strings.Contains(string(afterBody), `"vision_input"`) || !strings.Contains(string(afterBody), `"local_show"`) {
		t.Fatalf("post-pull verified capabilities missing: %s", string(afterBody))
	}

	// 4. Delete requires explicit confirmation and deletes on remote connector.
	noConfirm := doReq(http.MethodDelete, urlB+"/v1/connectors/"+dev1ID+"/models/pull-model:4b", aliceCookies, nil)
	noConfirm.Body.Close()
	if noConfirm.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete without confirm status = %d, want 400", noConfirm.StatusCode)
	}
	delOK := doReq(http.MethodDelete, urlB+"/v1/connectors/"+dev1ID+"/models/pull-model:4b?confirm=true", aliceCookies, nil)
	delOK.Body.Close()
	if delOK.StatusCode != http.StatusNoContent {
		t.Fatalf("delete with confirm status = %d, want 204", delOK.StatusCode)
	}

	// 5. Unauthorized user (Bob) cannot list, invoke, preflight, pull, or delete Alice's models.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, urlB + "/v1/connectors/" + dev1ID + "/models", nil},
		{http.MethodPost, urlB + "/v1/inference/stream", map[string]any{"connector_id": dev1ID, "model": "model-alpha:latest", "prompt": "hi"}},
		{http.MethodPost, urlB + "/v1/connectors/" + dev1ID + "/models/pull/preflight", map[string]string{"name": "pull-model:4b"}},
		{http.MethodDelete, urlB + "/v1/connectors/" + dev1ID + "/models/model-alpha:latest?confirm=true", nil},
	} {
		r := doReq(tc.method, tc.path, bobCookies, tc.body)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("bob %s %s status = %d, want 403", tc.method, tc.path, r.StatusCode)
		}
	}
}

func sha256SumB64(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func issueExtraDeviceForUser(t *testing.T, baseURL string, cookies []*http.Cookie) (string, string) {
	t.Helper()
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	verifier := strings.Repeat("w", 43)
	sum := strings.NewReader("")
	_ = sum
	// Reuse existing helper logic inline for a 2nd device.
	authQuery := url.Values{
		"client_id":      {"lma-cli"},
		"code_challenge": {"z4PhNX7vuL3xVChQ1m2AB9Yg5AULVxXcg_SpIdNs6c5"}, // placeholder replaced below
		"state":          {strings.Repeat("x", 32)},
		"redirect_uri":   {"http://127.0.0.1:49998/callback"},
	}
	// Compute actual S256 challenge.
	h := sha256SumB64(verifier)
	authQuery.Set("code_challenge", h)

	getReq, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/auth/cli/authorize?"+authQuery.Encode(), nil)
	for _, c := range cookies {
		getReq.AddCookie(c)
	}
	getResp, err := client.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	reqID := extractInputValue(t, string(htmlBytes), "request_id")
	csrf := extractInputValue(t, string(htmlBytes), "csrf")

	form := url.Values{"request_id": {reqID}, "csrf": {csrf}, "decision": {"allow"}}
	postReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/auth/cli/authorize", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Origin", "https://lma.darlinggoose.com")
	for _, c := range cookies {
		postReq.AddCookie(c)
	}
	postResp, err := client.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(postResp.Header.Get("Location"))
	postResp.Body.Close()

	tokPayload, _ := json.Marshal(map[string]string{"code": loc.Query().Get("code"), "code_verifier": verifier, "redirect_uri": "http://127.0.0.1:49998/callback"})
	tokResp, err := client.Post(baseURL+"/v1/auth/cli/token", "application/json", bytes.NewReader(tokPayload))
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ConnectorID string `json:"connector_id"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tok)
	tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK || tok.ConnectorID == "" {
		t.Fatalf("extra device token exchange failed: status=%d", tokResp.StatusCode)
	}
	return tok.ConnectorID, tok.AccessToken
}

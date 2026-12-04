package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/files"
)

func TestConnectorSharingTwoPodAcceptEnforceIsolationAndRevoke(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("h", 48)
	peerSecret := strings.Repeat("j", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "share-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "share-pod-b", sessionSecret, peerSecret, 60)

	_, aliceConnID, aliceTok, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_share", "AliceSharePass!2026")
	_, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_share", "BobSharePass!2026")
	_, _, _, carolCookies := registerUserAndDevice(t, podA, urlA, "carol_share", "CarolSharePass!2026")

	// Alice has TWO models (llama3:latest, qwen2.5:7b) and a sandboxed file connector.
	base := t.TempDir()
	rootDir := filepath.Join(base, "alice-files")
	_ = os.MkdirAll(rootDir, 0o750)
	_ = os.WriteFile(filepath.Join(rootDir, "private.txt"), []byte("ALICE_PRIVATE_FILE"), 0o600)
	fCfg := files.DefaultConfig()
	fCfg.RootDir = rootDir
	fCfg.AuditLogPath = filepath.Join(base, "audit.jsonl")
	sb, err := files.NewSandbox(fCfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()

	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.6.0"}`))
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest","digest":"sha256:m1","size":1024},{"name":"qwen2.5:7b","digest":"sha256:m2","size":1024}]}`))
		case "/api/ps":
			_, _ = w.Write([]byte(`{"models":[]}`))
		case "/api/chat":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"SHARED_MODEL_REPLY_OK"},"done":true,"eval_count":10,"eval_duration":1000000000}` + "\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeOllama.Close()

	connected := make(chan int64, 2)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       aliceConnID,
		Token:             aliceTok,
		DeviceName:        "alice-shared-rig",
		EnableOllama:      true,
		OllamaURL:         fakeOllama.URL,
		FileSandbox:       sb,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(g int64) { connected <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = agent.Run(ctx) }()
	<-connected
	time.Sleep(250 * time.Millisecond)

	httpClient := &http.Client{Timeout: 15 * time.Second}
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

	// 1. Alice shares ONLY llama3:latest on aliceConnID with Bob (allow_app_use=false, daily_runtime_minutes=15).
	status, body := doJSON(http.MethodPost, urlA+"/v1/shares", aliceCookies, map[string]any{
		"connector_id":          aliceConnID,
		"recipient_username":    "bob_share",
		"model_allowlist":       []string{"llama3:latest"},
		"timezone":              "UTC",
		"daily_runtime_minutes": 15,
		"max_concurrency":       2,
		"recipient_priority":    40,
		"owner_priority":        90,
	})
	if status != http.StatusCreated {
		t.Fatalf("create share status=%d body=%s", status, string(body))
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &created)

	// Before Bob accepts, Bob still cannot use Alice's connector.
	status, _ = doJSON(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/models", bobCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("pending share should not grant access yet, got %d", status)
	}

	// 2. Bob accepts on Pod B.
	status, body = doJSON(http.MethodPost, urlB+"/v1/shares/"+created.ID+"/respond", bobCookies, map[string]string{"decision": "accept"})
	if status != http.StatusOK {
		t.Fatalf("bob accept status=%d body=%s", status, string(body))
	}

	// 3. Bob discovers ONLY llama3:latest (NOT qwen2.5:7b) on Pod B!
	status, body = doJSON(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/models", bobCookies, nil)
	if status != http.StatusOK || !strings.Contains(string(body), "llama3:latest") || strings.Contains(string(body), "qwen2.5:7b") {
		t.Fatalf("bob model discovery leaked or missed model: status=%d body=%s", status, string(body))
	}

	// 4. Bob can chat with llama3:latest on Pod B, but NOT qwen2.5:7b, and NOT Alice's files!
	status, body = doJSON(http.MethodPost, urlB+"/v1/chat/stream", bobCookies, map[string]any{
		"connector_id": aliceConnID,
		"model":        "llama3:latest",
		"content":      "Hello shared model",
	})
	if status != http.StatusOK || !strings.Contains(string(body), "SHARED_MODEL_REPLY_OK") {
		t.Fatalf("bob shared chat failed: status=%d body=%s", status, string(body))
	}
	status, _ = doJSON(http.MethodPost, urlB+"/v1/chat/stream", bobCookies, map[string]any{
		"connector_id": aliceConnID,
		"model":        "qwen2.5:7b",
		"content":      "Unauthorized model",
	})
	if status != http.StatusForbidden {
		t.Fatalf("bob unlisted model expected 403, got %d", status)
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/files", bobCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("bob file access without file grant expected 403, got %d", status)
	}

	// 5. Bob CANNOT re-share Alice's connector to Carol, and Carol cannot discover/use it.
	status, _ = doJSON(http.MethodPost, urlA+"/v1/shares", bobCookies, map[string]any{
		"connector_id":       aliceConnID,
		"recipient_username": "carol_share",
		"model_allowlist":    []string{"llama3:latest"},
	})
	if status != http.StatusForbidden {
		t.Fatalf("bob re-sharing alice connector expected 403, got %d", status)
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/models", carolCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("carol reading alice connector expected 403, got %d", status)
	}

	// Verify viaApp=true is denied when allow_app_use=false.
	var bobID, aliceID string
	_ = podA.DB.QueryRowContext(context.Background(), `SELECT owner_user_id FROM lma_connectors WHERE id=?`, aliceConnID).Scan(&aliceID)
	_ = podA.DB.QueryRowContext(context.Background(), `SELECT recipient_user_id FROM lma_connector_shares WHERE id=?`, created.ID).Scan(&bobID)
	viaAppAllowed, _ := podA.Shares.Store.AllowedShare(context.Background(), bobID, aliceID, aliceConnID, authz.ModelUse, true)
	if viaAppAllowed {
		t.Fatal("expected viaApp=true to be denied when allow_app_use=false")
	}

	// 6. Alice revokes share on Pod A -> Bob is immediately blocked on Pod B!
	status, _ = doJSON(http.MethodDelete, urlA+"/v1/shares/"+created.ID, aliceCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("revoke share status=%d, want 200", status)
	}
	status, _ = doJSON(http.MethodPost, urlB+"/v1/chat/stream", bobCookies, map[string]any{
		"connector_id": aliceConnID,
		"model":        "llama3:latest",
		"content":      "After revocation",
	})
	if status != http.StatusForbidden {
		t.Fatalf("bob chat after revocation expected 403, got %d", status)
	}
}

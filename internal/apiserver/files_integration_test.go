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

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/files"
)

func TestSandboxedFilesTwoPodUploadBrowsePreviewToolReadAndIsolation(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("f", 48)
	peerSecret := strings.Repeat("g", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "files-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "files-pod-b", sessionSecret, peerSecret, 60)

	_, aliceConnID, aliceTok, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_files", "AliceFilesPass!2026")
	_, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_files", "BobFilesPass!2026")

	// Prepare Alice's sandbox directory and out-of-root audit log.
	base := t.TempDir()
	rootDir := filepath.Join(base, "shared-docs")
	if err := os.MkdirAll(rootDir, 0o750); err != nil {
		t.Fatal(err)
	}
	// Plant an out-of-root sentinel + symlink inside root to verify symlink cannot be listed or read.
	sentinel := filepath.Join(base, "outside-secret.txt")
	_ = os.WriteFile(sentinel, []byte("OUTSIDE_SECRET_DO_NOT_LEAK"), 0o600)
	_ = os.Symlink(sentinel, filepath.Join(rootDir, "symlink-escape.txt"))

	cfg := files.DefaultConfig()
	cfg.RootDir = rootDir
	cfg.Label = "Alice Docs"
	cfg.AuditLogPath = filepath.Join(base, "files-audit.jsonl")
	sb, err := files.NewSandbox(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()

	// Fake Ollama that invokes built-in authorized tool lma_files__read on the attached file.
	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.6.0"}`))
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest","digest":"sha256:filetest","size":1024}]}`))
		case "/api/ps":
			_, _ = w.Write([]byte(`{"models":[]}`))
		case "/api/chat":
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			lastRole := ""
			lastContent := ""
			if len(req.Messages) > 0 {
				lastRole = req.Messages[len(req.Messages)-1].Role
				lastContent = req.Messages[len(req.Messages)-1].Content
			}
			w.Header().Set("Content-Type", "application/x-ndjson")
			if lastRole == "user" {
				_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"lma_files__read","arguments":{"file":"docs/notes.md"}}}]},"done":true,"eval_count":5,"eval_duration":500000000}` + "\n"))
				return
			}
			// Echo back the secret phrase read from the attached sandboxed file!
			reply := "Read file successfully: "
			if strings.Contains(lastContent, "SANDBOX_FILE_PHRASE_77") {
				reply += "CONFIRMED_SANDBOX_FILE_PHRASE_77"
			}
			_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"` + reply + `"},"done":true,"eval_count":10,"eval_duration":1000000000}` + "\n"))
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
		DeviceName:        "alice-files-box",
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

	httpClient := &http.Client{Timeout: 15 * time.Second}
	doReq := func(method, target string, cookies []*http.Cookie, body io.Reader, contentType string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, target, body)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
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

	// 1. Alice uploads a nested markdown file via Pod B (routed across pods to Pod A -> CLI).
	status, body := doReq(
		http.MethodPost,
		urlB+"/v1/connectors/"+aliceConnID+"/files/upload?path=docs/notes.md",
		aliceCookies,
		strings.NewReader("# Project Notes\n\nSANDBOX_FILE_PHRASE_77\n"),
		"text/markdown",
	)
	if status != http.StatusCreated || !strings.Contains(string(body), "docs/notes.md") {
		t.Fatalf("upload failed: status=%d body=%s", status, string(body))
	}

	// 2. Listing root on Pod B hides symlink-escape.txt and never exposes host absolute path.
	status, body = doReq(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/files", aliceCookies, nil, "")
	if status != http.StatusOK || strings.Contains(string(body), "symlink-escape.txt") || strings.Contains(string(body), rootDir) {
		t.Fatalf("list leaked symlink or host path: status=%d body=%s", status, string(body))
	}

	// 3. Search by filename finds docs/notes.md; preview returns content.
	status, body = doReq(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/files?search=notes", aliceCookies, nil, "")
	if status != http.StatusOK || !strings.Contains(string(body), "docs/notes.md") {
		t.Fatalf("search failed: status=%d body=%s", status, string(body))
	}
	status, body = doReq(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/files/download?path=docs/notes.md&preview=1", aliceCookies, nil, "")
	if status != http.StatusOK || !strings.Contains(string(body), "SANDBOX_FILE_PHRASE_77") {
		t.Fatalf("preview failed: status=%d body=%s", status, string(body))
	}

	// 4. Traversal & Bob cross-user access both fail closed (403).
	status, _ = doReq(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/files/download?path=../outside-secret.txt", aliceCookies, nil, "")
	if status != http.StatusForbidden {
		t.Fatalf("traversal expected 403, got %d", status)
	}
	status, _ = doReq(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/files", bobCookies, nil, "")
	if status != http.StatusForbidden {
		t.Fatalf("bob cross-user list expected 403, got %d", status)
	}

	// 5. Chat turn attaches docs/notes.md; model calls authorized lma_files__read tool via Pod B!
	chatPayload, _ := json.Marshal(map[string]any{
		"connector_id": aliceConnID,
		"model":        "llama3:latest",
		"content":      "Please read docs/notes.md",
		"attachments": []map[string]any{
			{"file_id": "file-notes", "connector_id": aliceConnID, "name": "docs/notes.md", "content_type": "text/markdown", "size_bytes": 40},
		},
	})
	status, body = doReq(http.MethodPost, urlB+"/v1/chat/stream", aliceCookies, bytes.NewReader(chatPayload), "application/json")
	if status != http.StatusOK || !strings.Contains(string(body), "CONFIRMED_SANDBOX_FILE_PHRASE_77") {
		t.Fatalf("chat lma_files__read failed: status=%d body=%s", status, string(body))
	}

	// 6. Execution is disabled by default (403).
	execPayload, _ := json.Marshal(map[string]any{
		"approval_token": "tok-1",
		"image":          "alpine:3.20",
		"command":        []string{"echo", "hi"},
	})
	status, _ = doReq(http.MethodPost, urlB+"/v1/connectors/"+aliceConnID+"/files/execute", aliceCookies, bytes.NewReader(execPayload), "application/json")
	if status != http.StatusForbidden {
		t.Fatalf("disabled execute expected 403, got %d", status)
	}

	// 7. Local CLI audit log recorded upload, list, read, and denied execute with intact hash chain!
	status, body = doReq(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID+"/files/audit", aliceCookies, nil, "")
	if status != http.StatusOK || !strings.Contains(string(body), "docs/notes.md") || !strings.Contains(string(body), `"operation":"execute"`) {
		t.Fatalf("audit query missing expected entries: status=%d body=%s", status, string(body))
	}
	if count, err := sb.Audit().VerifyIntegrity(); err != nil || count < 4 {
		t.Fatalf("audit integrity failed: count=%d err=%v", count, err)
	}
}

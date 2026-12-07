package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestPrivateCredentialsAndServerProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lma", "credentials.json")
	data, _ := json.Marshal(credentialFile{Profiles: map[string]deviceCredential{"home": {ServerURL: "https://my-lma.example/api", ConnectorID: "device", AccessToken: "secret"}}})
	if err := atomicPrivateFile(path, data); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("credentials mode = %o", info.Mode().Perm())
	}
	creds, err := loadCredentials(path)
	if err != nil || creds.Profiles["home"].AccessToken != "secret" {
		t.Fatalf("loaded credentials: %v, %v", creds, err)
	}
	if _, err := normalizeServer("https://my-lma.example/api"); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeServer("http://127.0.0.1:8079"); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeServer("http://my-lma.example/api"); err == nil {
		t.Fatal("accepted insecure remote server")
	}
}

func TestLoginCLIDeniedAndStateMismatchStoreNoCredential(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)

	var out syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	cmd.SetOut(&out)

	errCh := make(chan error, 1)
	go func() {
		errCh <- loginCLI(cmd, "http://127.0.0.1:18079", "test-denied", true)
	}()

	// Wait for the authorization URL to be printed.
	var authURL *url.URL
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) >= 2 {
			if u, err := url.Parse(strings.TrimSpace(lines[1])); err == nil && u.Query().Get("redirect_uri") != "" {
				authURL = u
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if authURL == nil {
		t.Fatalf("did not receive authorization URL; output=%q", out.String())
	}
	redirectURI := authURL.Query().Get("redirect_uri")
	state := authURL.Query().Get("state")

	// First send a mismatched state — callback must reject with 400 and keep waiting.
	badResp, err := http.Get(redirectURI + "?state=wrong-state&code=" + strings.Repeat("a", 43))
	if err != nil {
		t.Fatalf("callback bad state request: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mismatched state status = %d, want 400", badResp.StatusCode)
	}

	// Next send access_denied with matching state — loginCLI must fail and write no credentials.
	denyResp, err := http.Get(redirectURI + "?state=" + url.QueryEscape(state) + "&error=access_denied")
	if err != nil {
		t.Fatalf("callback deny request: %v", err)
	}
	denyResp.Body.Close()

	if err := <-errCh; err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("loginCLI err = %v, want access_denied", err)
	}
	_, credPath, err := configFiles()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(credPath); !os.IsNotExist(err) {
		t.Fatalf("expected no credentials file after denial, stat err = %v", err)
	}
}

func TestLoginCLISuccessSavesPrivateCredential(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)

	connID := uuid.NewString()
	rawToken := strings.Repeat("t", 43)
	fakeAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/cli/token" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"access_token": rawToken,
			"token_type":   "Bearer",
			"connector_id": connID,
		})
	}))
	defer fakeAPI.Close()

	var out syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	cmd.SetOut(&out)

	errCh := make(chan error, 1)
	go func() {
		errCh <- loginCLI(cmd, fakeAPI.URL, "selfhosted", true)
	}()

	var authURL *url.URL
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) >= 2 {
			if u, err := url.Parse(strings.TrimSpace(lines[1])); err == nil && u.Query().Get("redirect_uri") != "" {
				authURL = u
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if authURL == nil {
		t.Fatalf("did not receive authorization URL; output=%q", out.String())
	}
	redirectURI := authURL.Query().Get("redirect_uri")
	state := authURL.Query().Get("state")

	okResp, err := http.Get(redirectURI + "?state=" + url.QueryEscape(state) + "&code=" + strings.Repeat("c", 43))
	if err != nil {
		t.Fatalf("callback approve request: %v", err)
	}
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("approve callback status = %d, want 200", okResp.StatusCode)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("loginCLI failed: %v", err)
	}

	_, credPath, err := configFiles()
	if err != nil {
		t.Fatal(err)
	}
	creds, err := loadCredentials(credPath)
	if err != nil {
		t.Fatalf("loadCredentials: %v", err)
	}
	got := creds.Profiles["selfhosted"]
	if got.ConnectorID != connID || got.AccessToken != rawToken || got.ServerURL != fakeAPI.URL {
		t.Fatalf("unexpected saved credential: %+v", got)
	}
}

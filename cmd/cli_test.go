package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

func TestServerURLPrecedenceAndOriginBinding(t *testing.T) {
	cfg := profileConfig{
		Version:       1,
		ActiveProfile: "home",
		Profiles: map[string]struct {
			ServerURL string `yaml:"server_url"`
		}{
			"home": {ServerURL: "https://home.example/api"},
		},
	}

	// 1. Flag beats env, profile, and default.
	got, prof, err := resolveServerURL("https://flag.example/api", "https://env.example/api", "home", cfg)
	if err != nil || got != "https://flag.example/api" || prof != "home" {
		t.Fatalf("flag precedence: got (%q, %q, %v)", got, prof, err)
	}
	// 2. Env beats profile and default.
	got, prof, err = resolveServerURL("", "https://env.example/api", "home", cfg)
	if err != nil || got != "https://env.example/api" || prof != "home" {
		t.Fatalf("env precedence: got (%q, %q, %v)", got, prof, err)
	}
	// 3. Profile beats default (and empty profile falls back to active_profile).
	got, prof, err = resolveServerURL("", "", "", cfg)
	if err != nil || got != "https://home.example/api" || prof != "home" {
		t.Fatalf("profile precedence: got (%q, %q, %v)", got, prof, err)
	}
	// 4. Built-in default used only when no override or profile exists.
	emptyCfg := profileConfig{Version: 1}
	got, prof, err = resolveServerURL("", "", "", emptyCfg)
	if err != nil || got != defaultServer || prof != "default" {
		t.Fatalf("default fallback: got (%q, %q, %v)", got, prof, err)
	}

	// Origin binding: refusing to send a token to a different server.
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)
	_, credPath, err := configFiles()
	if err != nil {
		t.Fatal(err)
	}
	rawToken := strings.Repeat("k", 43)
	data, _ := json.Marshal(credentialFile{
		Profiles: map[string]deviceCredential{
			"home": {ServerURL: "https://home.example/api", ConnectorID: uuid.NewString(), AccessToken: rawToken},
		},
	})
	if err := atomicPrivateFile(credPath, data); err != nil {
		t.Fatal(err)
	}
	if _, err := loadBoundCredential(credPath, "home", "https://home.example/api"); err != nil {
		t.Fatalf("matching origin rejected: %v", err)
	}
	if _, err := loadBoundCredential(credPath, "home", "https://evil.example/api"); err == nil {
		t.Fatal("mismatched origin was allowed to load credential")
	}
}

func TestAuthStatusLogoutAndHelpOutputs(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)

	revoked := false
	rawToken := strings.Repeat("z", 43)
	connID := uuid.NewString()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/cli/token" && r.Method == http.MethodDelete && r.Header.Get("Authorization") == "Bearer "+rawToken {
			revoked = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	cfgPath, credPath, err := configFiles()
	if err != nil {
		t.Fatal(err)
	}
	pc := profileConfig{
		Version:       1,
		ActiveProfile: "work",
		Profiles: map[string]struct {
			ServerURL string `yaml:"server_url"`
		}{
			"work": {ServerURL: srv.URL},
		},
	}
	pcBytes, _ := yaml.Marshal(pc)
	if err := atomicPrivateFile(cfgPath, pcBytes); err != nil {
		t.Fatal(err)
	}
	credBytes, _ := json.Marshal(credentialFile{
		Profiles: map[string]deviceCredential{
			"work": {ServerURL: srv.URL, ConnectorID: connID, AccessToken: rawToken, ExpiresAt: "2027-03-04T00:00:00Z"},
		},
	})
	if err := atomicPrivateFile(credPath, credBytes); err != nil {
		t.Fatal(err)
	}

	// auth status shows active profile & device without revealing the token.
	var out, errOut bytes.Buffer
	if err := ExecuteWithIO([]string{"auth", "status"}, &out, &errOut); err != nil {
		t.Fatalf("auth status: %v", err)
	}
	if !strings.Contains(out.String(), "work") || !strings.Contains(out.String(), connID) || strings.Contains(out.String(), rawToken) {
		t.Fatalf("unexpected auth status output: %q", out.String())
	}

	// auth logout revokes remote token and deletes local profile credential.
	out.Reset()
	if err := ExecuteWithIO([]string{"auth", "logout"}, &out, &errOut); err != nil {
		t.Fatalf("auth logout: %v", err)
	}
	if !revoked {
		t.Fatal("auth logout did not revoke remote token")
	}
	creds, err := loadCredentials(credPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := creds.Profiles["work"]; exists {
		t.Fatal("credential still present after logout")
	}

	// Help and version commands work and document subcommands/flags.
	for _, args := range [][]string{
		{"--help"},
		{"auth", "--help"},
		{"ollama", "--help"},
		{"ollama", "connect", "--help"},
		{"ollama", "status", "--help"},
		{"version"},
	} {
		out.Reset()
		errOut.Reset()
		if err := ExecuteWithIO(args, &out, &errOut); err != nil {
			t.Fatalf("lma %v failed: %v", args, err)
		}
		if out.Len() == 0 {
			t.Fatalf("lma %v produced empty output", args)
		}
	}

	// Ensure config.yaml never contains the raw token.
	cfgRaw, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(cfgRaw), rawToken) {
		t.Fatal("config.yaml leaked raw token")
	}
}

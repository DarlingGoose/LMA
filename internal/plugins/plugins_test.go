package plugins

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/mcp"
)

func TestLoadDirContinuesOnBadPluginsAndLogsWarnings(t *testing.T) {
	dir := t.TempDir()

	// 1. Valid command plugin
	if err := os.WriteFile(filepath.Join(dir, "01-echo.yaml"), []byte(`
version: 1
id: echo_plug
name: Echo Plugin
kind: command
enabled: true
tools:
  - name: say
    description: Echo text safely
    command: echo
    args: ["hello", "{{msg}}"]
    read_only: true
    parameters:
      msg:
        type: string
        required: true
`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Valid MCP plugin
	if err := os.WriteFile(filepath.Join(dir, "02-mcp.yaml"), []byte(`
version: 1
id: sample_mcp
name: Sample MCP
kind: mcp
enabled: true
transport: stdio
command: npx
args: ["-y", "@example/mcp"]
`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Disabled plugin (skipped cleanly, not an error)
	if err := os.WriteFile(filepath.Join(dir, "03-disabled.yaml"), []byte(`
version: 1
id: disabled_plug
name: Disabled
kind: command
enabled: false
tools:
  - name: noop
    description: noop
    command: true
`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Broken YAML syntax (should warn and continue)
	if err := os.WriteFile(filepath.Join(dir, "04-broken.yaml"), []byte(":::not valid yaml::: ["), 0o600); err != nil {
		t.Fatal(err)
	}

	// 5. Invalid validation (missing command, should warn and continue)
	if err := os.WriteFile(filepath.Join(dir, "05-invalid.yaml"), []byte(`
version: 1
id: bad_cmd
name: Bad Command
kind: command
enabled: true
tools:
  - name: missing
    description: Missing binary
`), 0o600); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	res := LoadDir(dir, logger)
	if len(res.Plugins) != 2 {
		t.Fatalf("expected 2 loaded plugins, got %d", len(res.Plugins))
	}
	if res.Total != 4 {
		t.Fatalf("expected 4 attempted enabled plugins, got %d", res.Total)
	}
	if len(res.Errors) != 2 {
		t.Fatalf("expected 2 failed plugins, got %d", len(res.Errors))
	}
	if res.Skipped != 1 {
		t.Fatalf("expected 1 disabled plugin, got %d", res.Skipped)
	}
	logs := logBuf.String()
	if !strings.Contains(logs, "WARN") || !strings.Contains(logs, "loaded plugins") {
		t.Fatalf("expected warning and summary logs, got:\n%s", logs)
	}
}

func TestCommandRunnerSafeArgvAndEnumEnforcement(t *testing.T) {
	p := Plugin{
		Version: SchemaVersion,
		ID:      "safe_cli",
		Name:    "Safe CLI",
		Kind:    "command",
		Enabled: true,
		Tools: []CommandToolSpec{
			{
				Name:           "print_arg",
				Description:    "Print an argument literally without shell expansion",
				Command:        "printf",
				Args:           []string{"%s", "{{text}}"},
				TimeoutSeconds: 5,
				ReadOnly:       true,
				Parameters: map[string]ParamSpec{
					"text": {Type: "string", Required: true},
				},
			},
			{
				Name:           "enum_check",
				Description:    "Check enum allowlist",
				Command:        "echo",
				Args:           []string{"{{target}}"},
				TimeoutSeconds: 5,
				Parameters: map[string]ParamSpec{
					"target": {Type: "string", Required: true, Enum: []string{"ollama", "docker"}},
				},
			},
		},
	}

	runner := NewCommandRunner([]Plugin{p}, nil)
	if !runner.Handles("safe_cli") || len(runner.MCPSummaries()) != 1 {
		t.Fatalf("unexpected runner state: handles=%v summaries=%d", runner.Handles("safe_cli"), len(runner.MCPSummaries()))
	}

	// Shell metacharacters must be passed literally, NOT evaluated by a shell!
	injection := "$(echo INJECTED); echo PWNED"
	resp, err := runner.CallMCP(context.Background(), "safe_cli", "print_arg", map[string]any{"text": injection})
	if err != nil {
		t.Fatalf("CallMCP print_arg failed: %v", err)
	}
	got := resp.Result.Content[0]["text"].(string)
	if got != injection {
		t.Fatalf("expected literal argv %q, got %q", injection, got)
	}

	// Enum allowlist must block disallowed values.
	if _, err := runner.CallMCP(context.Background(), "safe_cli", "enum_check", map[string]any{"target": "sshd"}); err == nil {
		t.Fatal("expected disallowed enum value to fail")
	}
	okResp, err := runner.CallMCP(context.Background(), "safe_cli", "enum_check", map[string]any{"target": "ollama"})
	if err != nil || okResp.Result.Content[0]["text"].(string) != "ollama" {
		t.Fatalf("expected allowed enum value to succeed, got resp=%+v err=%v", okResp, err)
	}
}

func TestStoreSecretDetectionAndTagNormalization(t *testing.T) {
	// Real GitHub token must be rejected from store publish.
	leaky := Plugin{
		Version:   SchemaVersion,
		ID:        "gh",
		Name:      "GitHub",
		Kind:      "mcp",
		Enabled:   true,
		Transport: "stdio",
		Command:   "npx",
		Env:       map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "ghp_1234567890abcdefghij1234567890"},
	}
	if err := CheckNoEmbeddedSecrets(leaky); err == nil {
		t.Fatal("expected embedded GitHub token to be rejected")
	}

	// Placeholder must be accepted.
	safe := leaky
	safe.Env = map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "REPLACE_WITH_YOUR_TOKEN"}
	if err := CheckNoEmbeddedSecrets(safe); err != nil {
		t.Fatalf("expected placeholder env value to pass, got %v", err)
	}

	// Tags normalize cleanly.
	tags := NormalizeTags([]string{" Dev ", "read_only", "DEV", "invalid tag!"})
	if len(tags) != 2 || tags[0] != "dev" || tags[1] != "read-only" {
		t.Fatalf("unexpected normalized tags: %+v", tags)
	}

	// Every official built-in preset must validate cleanly and have no real secrets.
	presets := BuiltinPresets()
	if len(presets) < 10 {
		t.Fatalf("expected at least 10 official presets, got %d", len(presets))
	}
	for _, p := range presets {
		if err := p.Validate(); err != nil {
			t.Fatalf("preset %q failed Validate(): %v", p.ID, err)
		}
		if err := ValidateStoreSlug(p.ID); err != nil {
			t.Fatalf("preset %q failed ValidateStoreSlug(): %v", p.ID, err)
		}
		if err := CheckNoEmbeddedSecrets(p); err != nil {
			t.Fatalf("preset %q failed CheckNoEmbeddedSecrets(): %v", p.ID, err)
		}
	}
}

func TestCommandPluginOAuthEnvInjectionAndRedaction(t *testing.T) {
	p := Plugin{
		Version: 1,
		ID:      "oauth-cli",
		Name:    "OAuth CLI",
		Kind:    "command",
		Enabled: true,
		Auth: &mcp.AuthConfig{
			Type:            "oauth2",
			CredentialScope: "caller",
			Provider:        "github",
			Inject:          "env",
			EnvVar:          "LMA_TEST_OAUTH_TOK",
		},
		Tools: []CommandToolSpec{
			{
				Name:        "check_env",
				Description: "verify oauth env var is injected",
				Command:     "printenv",
				Args:        []string{"LMA_TEST_OAUTH_TOK"},
				ReadOnly:    true,
			},
		},
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("validate oauth command plugin: %v", err)
	}
	runner := NewCommandRunner([]Plugin{p}, nil)
	sums := runner.MCPSummaries()
	if len(sums) != 1 || sums[0].Auth == nil || sums[0].Auth.CredentialScope != "caller" || sums[0].Auth.Provider != "github" {
		t.Fatalf("expected OAuth metadata in command plugin summary, got %+v", sums)
	}

	resp, err := runner.CallMCPWithAuth(context.Background(), "oauth-cli", "check_env", nil, &mcp.CallAuth{
		AccessToken: "gho_ephemeral_caller_secret_4321",
		TokenType:   "Bearer",
	})
	if err != nil {
		t.Fatalf("CallMCPWithAuth failed: %v", err)
	}
	text, _ := resp.Result.Content[0]["text"].(string)
	if strings.Contains(text, "gho_ephemeral_caller_secret_4321") {
		t.Fatalf("ephemeral OAuth token leaked in command output: %q", text)
	}
	if !strings.Contains(text, "[REDACTED]") {
		t.Fatalf("expected redacted token marker confirming env var was injected, got %q", text)
	}
}

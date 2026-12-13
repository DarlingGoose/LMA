package mcp

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
	"gopkg.in/yaml.v3"
)

const (
	TransportStdio          = "stdio"
	TransportStreamableHTTP = "streamable_http"

	DefaultCallTimeout    = 30 * time.Second
	MaxCallTimeout        = 5 * time.Minute
	DefaultMaxOutputBytes = 256 * 1024 // 256 KiB
	HardMaxOutputBytes    = 1 << 20    // 1 MiB
)

var validServerID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
var validCredentialKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// Config is the CLI-side local MCP server configuration file.
// Commands, arguments, URLs, and environment variables live ONLY on the local
// machine and are never accepted from or serialized to the remote API.
type Config struct {
	Servers []ServerConfig `yaml:"servers"`
}

// AuthConfig configures OAuth2 authentication for an MCP server or plugin.
type AuthConfig struct {
	Type            string   `yaml:"type" json:"type"`                                             // "none" | "oauth2"
	CredentialScope string   `yaml:"credential_scope,omitempty" json:"credential_scope,omitempty"` // "owner" | "caller"
	CredentialKey   string   `yaml:"credential_key,omitempty" json:"credential_key,omitempty"`     // exact stored integration key; defaults to provider/server ID
	Provider        string   `yaml:"provider,omitempty" json:"provider,omitempty"`
	Inject          string   `yaml:"inject,omitempty" json:"inject,omitempty"` // "bearer_header" | "env"
	EnvVar          string   `yaml:"env_var,omitempty" json:"env_var,omitempty"`
	ClientID        string   `yaml:"client_id,omitempty" json:"client_id,omitempty"`
	ClientSecret    string   `yaml:"client_secret,omitempty" json:"client_secret,omitempty"`
	AuthURL         string   `yaml:"auth_url,omitempty" json:"auth_url,omitempty"`
	TokenURL        string   `yaml:"token_url,omitempty" json:"token_url,omitempty"`
	ResourceURL     string   `yaml:"resource_url,omitempty" json:"resource_url,omitempty"`
	Scopes          []string `yaml:"scopes,omitempty" json:"scopes,omitempty"`
}

func (a *AuthConfig) Validate(transport string) error {
	if a == nil {
		return nil
	}
	t := strings.ToLower(strings.TrimSpace(a.Type))
	if t == "" || t == "none" {
		a.Type = "none"
		return nil
	}
	if t != "oauth2" {
		return fmt.Errorf("unsupported auth type %q (supported: none, oauth2)", a.Type)
	}
	a.Type = "oauth2"
	cs := strings.ToLower(strings.TrimSpace(a.CredentialScope))
	if cs == "" {
		cs = "owner"
	}
	if cs != "owner" && cs != "caller" {
		return fmt.Errorf("invalid auth credential_scope %q (must be owner or caller)", a.CredentialScope)
	}
	a.CredentialScope = cs
	if a.CredentialKey != "" && !validCredentialKey.MatchString(a.CredentialKey) {
		return fmt.Errorf("invalid auth credential_key %q", a.CredentialKey)
	}

	inj := strings.ToLower(strings.TrimSpace(a.Inject))
	if inj == "" {
		if transport == TransportStreamableHTTP {
			inj = "bearer_header"
		} else {
			inj = "env"
		}
	}
	if inj != "bearer_header" && inj != "env" {
		return fmt.Errorf("invalid auth inject %q (must be bearer_header or env)", a.Inject)
	}
	if inj == "env" && strings.TrimSpace(a.EnvVar) == "" {
		return errors.New("auth.env_var is required when auth.inject is env")
	}
	a.Inject = inj
	return nil
}

// ToMetadata returns the safe, non-secret wire representation of AuthConfig.
func (a *AuthConfig) ToMetadata(defaultProvider, defaultResourceURL string) *tunnel.MCPAuthMetadata {
	if a == nil || strings.ToLower(strings.TrimSpace(a.Type)) != "oauth2" {
		return nil
	}
	prov := strings.TrimSpace(a.Provider)
	if prov == "" {
		prov = defaultProvider
	}
	resURL := strings.TrimSpace(a.ResourceURL)
	if resURL == "" {
		resURL = defaultResourceURL
	}
	return &tunnel.MCPAuthMetadata{
		Type:            "oauth2",
		CredentialScope: a.CredentialScope,
		CredentialKey:   a.CredentialKey,
		Provider:        prov,
		Inject:          a.Inject,
		AuthURL:         strings.TrimSpace(a.AuthURL),
		TokenURL:        strings.TrimSpace(a.TokenURL),
		ResourceURL:     resURL,
		ClientID:        strings.TrimSpace(a.ClientID),
		Scopes:          append([]string(nil), a.Scopes...),
	}
}

// ServerConfig defines one locally approved MCP server.
type ServerConfig struct {
	ID                  string            `yaml:"id"`
	Name                string            `yaml:"name"`
	Transport           string            `yaml:"transport"` // "stdio" or "streamable_http"
	Command             string            `yaml:"command,omitempty"`
	Args                []string          `yaml:"args,omitempty"`
	Env                 map[string]string `yaml:"env,omitempty"`
	Headers             map[string]string `yaml:"headers,omitempty"`
	Auth                *AuthConfig       `yaml:"auth,omitempty"`
	URL                 string            `yaml:"url,omitempty"`
	AllowRemoteHTTP     bool              `yaml:"allow_remote_http,omitempty"`
	OwnerScope          string            `yaml:"owner_scope,omitempty"` // default: "user"
	Enabled             *bool             `yaml:"enabled,omitempty"`     // default: true if omitted
	AllowTools          []string          `yaml:"allow_tools,omitempty"`
	DenyTools           []string          `yaml:"deny_tools,omitempty"`
	RequireConfirmation []string          `yaml:"require_confirmation,omitempty"` // tool names or "*"
	Timeout             time.Duration     `yaml:"timeout,omitempty"`
	MaxOutputBytes      int               `yaml:"max_output_bytes,omitempty"`
}

// IsEnabled reports whether the server is explicitly enabled (defaults to true
// when Enabled is nil so minimal configs work while explicit enabled: false disables it).
func (s ServerConfig) IsEnabled() bool {
	if s.Enabled == nil {
		return true
	}
	return *s.Enabled
}

// EffectiveTimeout returns the bounded per-call timeout for this server.
func (s ServerConfig) EffectiveTimeout() time.Duration {
	if s.Timeout <= 0 {
		return DefaultCallTimeout
	}
	if s.Timeout > MaxCallTimeout {
		return MaxCallTimeout
	}
	return s.Timeout
}

// EffectiveMaxOutputBytes returns the bounded tool output size limit.
func (s ServerConfig) EffectiveMaxOutputBytes() int {
	if s.MaxOutputBytes <= 0 {
		return DefaultMaxOutputBytes
	}
	if s.MaxOutputBytes > HardMaxOutputBytes {
		return HardMaxOutputBytes
	}
	return s.MaxOutputBytes
}

// SecretValues returns non-empty configured environment, header, and OAuth
// secret values so the redactor guarantees local server secrets never leak in
// logs, errors, or tool traces.
func (s ServerConfig) SecretValues() []string {
	var out []string
	for _, v := range s.Env {
		if len(v) >= 4 {
			out = append(out, v)
		}
	}
	for _, v := range s.Headers {
		if len(v) >= 4 {
			out = append(out, v)
		}
	}
	if s.Auth != nil && len(s.Auth.ClientSecret) >= 4 {
		out = append(out, s.Auth.ClientSecret)
	}
	return out
}

// AuthMetadata returns non-secret OAuth2 metadata for capability advertising.
func (s ServerConfig) AuthMetadata() *tunnel.MCPAuthMetadata {
	if s.Auth == nil {
		return nil
	}
	return s.Auth.ToMetadata(s.ID, s.URL)
}

// ToolAllowed reports whether toolName is permitted by this server's local
// allowlist/denylist. Denylist always wins.
func (s ServerConfig) ToolAllowed(toolName string) bool {
	for _, d := range s.DenyTools {
		if d == "*" || d == toolName {
			return false
		}
	}
	if len(s.AllowTools) == 0 {
		return true
	}
	for _, a := range s.AllowTools {
		if a == "*" || a == toolName {
			return true
		}
	}
	return false
}

// ToolRequiresConfirmation reports whether local CLI configuration requires
// user confirmation before invoking toolName.
func (s ServerConfig) ToolRequiresConfirmation(toolName string) bool {
	for _, c := range s.RequireConfirmation {
		if c == "*" || c == toolName {
			return true
		}
	}
	return false
}

// LoadConfig reads and validates a local YAML MCP configuration file.
func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read MCP config %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse MCP config %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate normalizes defaults and verifies all configured MCP servers.
func (c *Config) Validate() error {
	seen := map[string]bool{}
	for i := range c.Servers {
		s := &c.Servers[i]
		s.ID = strings.TrimSpace(s.ID)
		s.Name = SanitizeText(s.Name, MaxServerNameBytes)
		if s.ID == "" && s.Name != "" {
			s.ID = slugifyID(s.Name)
		}
		if s.Name == "" {
			s.Name = s.ID
		}
		if !validServerID.MatchString(s.ID) {
			return fmt.Errorf("mcp server %d has invalid id %q (must match %s)", i, s.ID, validServerID.String())
		}
		if seen[s.ID] {
			return fmt.Errorf("duplicate mcp server id %q", s.ID)
		}
		seen[s.ID] = true

		if strings.TrimSpace(s.OwnerScope) == "" {
			s.OwnerScope = "user"
		}
		if s.OwnerScope != "user" && !strings.HasPrefix(s.OwnerScope, "workspace:") {
			return fmt.Errorf("mcp server %q has invalid owner_scope %q (must be \"user\" or \"workspace:<id>\")", s.ID, s.OwnerScope)
		}

		tr := strings.ToLower(strings.TrimSpace(s.Transport))
		if tr == "" {
			if s.Command != "" {
				tr = TransportStdio
			} else if s.URL != "" {
				tr = TransportStreamableHTTP
			}
		}
		s.Transport = tr

		switch tr {
		case TransportStdio:
			if strings.TrimSpace(s.Command) == "" {
				return fmt.Errorf("mcp stdio server %q requires a local command", s.ID)
			}
			if s.URL != "" {
				return fmt.Errorf("mcp stdio server %q must not also specify url", s.ID)
			}
		case TransportStreamableHTTP:
			if strings.TrimSpace(s.URL) == "" {
				return fmt.Errorf("mcp streamable_http server %q requires a url", s.ID)
			}
			if s.Command != "" || len(s.Args) > 0 {
				return fmt.Errorf("mcp streamable_http server %q must not specify command/args", s.ID)
			}
			if err := ValidateLoopbackMCPURL(s.URL, s.AllowRemoteHTTP); err != nil {
				return fmt.Errorf("mcp server %q: %w", s.ID, err)
			}
		default:
			return fmt.Errorf("mcp server %q has unsupported transport %q (supported: stdio, streamable_http)", s.ID, s.Transport)
		}
		if err := s.Auth.Validate(s.Transport); err != nil {
			return fmt.Errorf("mcp server %q: %w", s.ID, err)
		}
	}
	return nil
}

// ValidateLoopbackMCPURL enforces loopback-only endpoints for HTTP MCP servers
// unless allowRemote is explicitly set in local CLI config.
func ValidateLoopbackMCPURL(raw string, allowRemote bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("url must be an http(s) URL without embedded credentials or fragment")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("url must use http or https")
	}
	host := u.Hostname()
	isLoopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if !allowRemote && !isLoopback {
		return errors.New("http MCP endpoint must be loopback (localhost/127.0.0.1/::1) unless allow_remote_http is enabled")
	}
	return nil
}

func slugifyID(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-_.")
}

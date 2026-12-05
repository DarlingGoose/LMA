package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"gopkg.in/yaml.v3"
)

const (
	SchemaVersion             = 1
	DefaultTimeoutSeconds     = 15
	MaxTimeoutSeconds         = 60
	MaxCommandOutputBytes     = 32 << 10
	MaxSkillInstructionsBytes = 64 << 10
)

var (
	rePluginID   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	reToolName   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	reArgToken   = regexp.MustCompile(`\{\{([a-zA-Z0-9_]+)\}\}`)
	reservedIDs  = map[string]bool{
		"lma_builtin": true,
		"lma_files":   true,
		"lma_chat":    true,
		"lma_memory":  true,
		"lma_web":     true,
	}
)

type ParamSpec struct {
	Type        string   `yaml:"type" json:"type"` // string | integer | boolean
	Description string   `yaml:"description,omitempty" json:"description,omitempty"`
	Required    bool     `yaml:"required,omitempty" json:"required,omitempty"`
	Default     string   `yaml:"default,omitempty" json:"default,omitempty"`
	Enum        []string `yaml:"enum,omitempty" json:"enum,omitempty"`
	MaxLength   int      `yaml:"max_length,omitempty" json:"max_length,omitempty"`
}

type CommandToolSpec struct {
	Name                string               `yaml:"name" json:"name"`
	Description         string               `yaml:"description" json:"description"`
	Command             string               `yaml:"command" json:"command"`
	Args                []string             `yaml:"args,omitempty" json:"args,omitempty"`
	Workdir             string               `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Env                 map[string]string    `yaml:"env,omitempty" json:"env,omitempty"`
	TimeoutSeconds      int                  `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
	ReadOnly            bool                 `yaml:"read_only,omitempty" json:"read_only,omitempty"`
	RequireConfirmation bool                 `yaml:"require_confirmation,omitempty" json:"require_confirmation,omitempty"`
	Parameters          map[string]ParamSpec `yaml:"parameters,omitempty" json:"parameters,omitempty"`
}

type DependencySpec struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	InstallHint string `yaml:"install_hint,omitempty" json:"install_hint,omitempty"`
}

type MissingDependency struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InstallHint string `json:"install_hint,omitempty"`
}

type Plugin struct {
	Version     int    `yaml:"version" json:"version"`
	ID          string `yaml:"id" json:"id"`
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	Kind        string `yaml:"kind" json:"kind"` // mcp | command | skill
	Enabled     bool   `yaml:"enabled" json:"enabled"`

	// Required system binaries checked before installing the plugin.
	Dependencies []DependencySpec `yaml:"dependencies,omitempty" json:"dependencies,omitempty"`

	// For kind: mcp
	Transport string            `yaml:"transport,omitempty" json:"transport,omitempty"` // stdio | streamable_http
	Command   string            `yaml:"command,omitempty" json:"command,omitempty"`
	Args      []string          `yaml:"args,omitempty" json:"args,omitempty"`
	URL       string            `yaml:"url,omitempty" json:"url,omitempty"`
	Env       map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	Headers   map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	Auth      *mcp.AuthConfig   `yaml:"auth,omitempty" json:"auth,omitempty"`
	Workdir   string            `yaml:"workdir,omitempty" json:"workdir,omitempty"`

	// For kind: command
	Tools []CommandToolSpec `yaml:"tools,omitempty" json:"tools,omitempty"`

	// For kind: skill (and optional guidance attached to mcp/command plugins)
	Instructions string   `yaml:"instructions,omitempty" json:"instructions,omitempty"`
	AllowedTools []string `yaml:"allowed_tools,omitempty" json:"allowed_tools,omitempty"`

	// Optional test prompts shown in the Plugin Store UI so users can click
	// "Try in Chat" immediately after installing a plugin.
	ExamplePrompts []string `yaml:"example_prompts,omitempty" json:"example_prompts,omitempty"`

	SourcePath string `yaml:"-" json:"source_path,omitempty"`
}

// CheckDependencies verifies that all explicitly declared plugin dependencies
// (plus any binaries referenced by stdio MCP or command tools) are installed on
// the current machine via PATH lookup.
func CheckDependencies(p Plugin) []MissingDependency {
	seen := make(map[string]bool)
	required := make([]DependencySpec, 0, len(p.Dependencies)+len(p.Tools)+1)

	addDep := func(d DependencySpec) {
		name := strings.TrimSpace(d.Name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		d.Name = name
		required = append(required, d)
	}

	for _, dep := range p.Dependencies {
		addDep(dep)
	}
	if p.Kind == "mcp" && strings.TrimSpace(p.Command) != "" && (p.Transport == "" || p.Transport == "stdio") {
		addDep(DependencySpec{Name: p.Command})
	}
	if p.Kind == "command" {
		for _, t := range p.Tools {
			if strings.TrimSpace(t.Command) != "" {
				addDep(DependencySpec{Name: t.Command})
			}
		}
	}

	missing := make([]MissingDependency, 0)
	for _, dep := range required {
		if _, err := exec.LookPath(dep.Name); err != nil {
			missing = append(missing, MissingDependency{
				Name:        dep.Name,
				Description: dep.Description,
				InstallHint: dep.InstallHint,
			})
		}
	}
	return missing
}

// FormatMissingDependenciesError formats a clear, actionable install-blocking error.
func FormatMissingDependenciesError(missing []MissingDependency) error {
	if len(missing) == 0 {
		return nil
	}
	parts := make([]string, 0, len(missing))
	for _, m := range missing {
		entry := m.Name
		if m.InstallHint != "" {
			entry += " (install: " + m.InstallHint + ")"
		} else if m.Description != "" {
			entry += " (" + m.Description + ")"
		}
		parts = append(parts, entry)
	}
	return fmt.Errorf("missing required system dependencies: %s", strings.Join(parts, "; "))
}

// DefaultPluginsDir returns ${XDG_CONFIG_HOME:-~/.config}/lma/plugins on Linux
// and OS user-config equivalents on macOS/Windows.
func DefaultPluginsDir() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "lma", "plugins"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", herr
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "lma", "plugins"), nil
}

func (p Plugin) Validate() error {
	if p.Version != 0 && p.Version != SchemaVersion {
		return fmt.Errorf("unsupported plugin version %d (expected %d)", p.Version, SchemaVersion)
	}
	id := strings.TrimSpace(p.ID)
	if !rePluginID.MatchString(id) {
		return fmt.Errorf("invalid plugin id %q", p.ID)
	}
	if reservedIDs[strings.ToLower(id)] {
		return fmt.Errorf("plugin id %q is reserved", id)
	}
	kind := strings.ToLower(strings.TrimSpace(p.Kind))
	switch kind {
	case "mcp":
		tr := strings.ToLower(strings.TrimSpace(p.Transport))
		if tr == "" {
			if strings.TrimSpace(p.URL) != "" {
				tr = "streamable_http"
			} else {
				tr = "stdio"
			}
		}
		switch tr {
		case "stdio":
			if strings.TrimSpace(p.Command) == "" {
				return errors.New("mcp stdio plugin requires command")
			}
		case "streamable_http":
			if strings.TrimSpace(p.URL) == "" {
				return errors.New("mcp streamable_http plugin requires url")
			}
		default:
			return fmt.Errorf("unsupported mcp transport %q", p.Transport)
		}
		if err := p.Auth.Validate(tr); err != nil {
			return err
		}
	case "command":
		if len(p.Tools) == 0 {
			return errors.New("command plugin must define at least one tool")
		}
		seenTool := make(map[string]bool, len(p.Tools))
		for _, t := range p.Tools {
			tn := strings.TrimSpace(t.Name)
			if !reToolName.MatchString(tn) {
				return fmt.Errorf("invalid tool name %q", t.Name)
			}
			if seenTool[strings.ToLower(tn)] {
				return fmt.Errorf("duplicate tool name %q", t.Name)
			}
			seenTool[strings.ToLower(tn)] = true
			if strings.TrimSpace(t.Command) == "" {
				return fmt.Errorf("tool %q requires command", tn)
			}
			if t.TimeoutSeconds < 0 || t.TimeoutSeconds > MaxTimeoutSeconds {
				return fmt.Errorf("tool %q timeout_seconds must be between 1 and %d", tn, MaxTimeoutSeconds)
			}
			for pname, pspec := range t.Parameters {
				pt := strings.ToLower(strings.TrimSpace(pspec.Type))
				if pt == "" {
					pt = "string"
				}
				if pt != "string" && pt != "integer" && pt != "boolean" {
					return fmt.Errorf("tool %q parameter %q has invalid type %q", tn, pname, pspec.Type)
				}
			}
		}
		if err := p.Auth.Validate("command"); err != nil {
			return err
		}
	case "skill":
		inst := strings.TrimSpace(p.Instructions)
		if inst == "" {
			return errors.New("skill plugin requires non-empty instructions")
		}
		if len(inst) > MaxSkillInstructionsBytes {
			return fmt.Errorf("skill instructions exceed %d bytes", MaxSkillInstructionsBytes)
		}
	default:
		return fmt.Errorf("invalid plugin kind %q (must be mcp, command, or skill)", p.Kind)
	}
	return nil
}

func (p Plugin) DisplayName() string {
	if strings.TrimSpace(p.Name) != "" {
		return strings.TrimSpace(p.Name)
	}
	return p.ID
}

// ToMCPServerConfig converts a kind: mcp plugin into an mcp.ServerConfig.
func (p Plugin) ToMCPServerConfig() mcp.ServerConfig {
	tr := strings.ToLower(strings.TrimSpace(p.Transport))
	if tr == "" {
		if strings.TrimSpace(p.URL) != "" {
			tr = "streamable_http"
		} else {
			tr = "stdio"
		}
	}
	enabled := p.Enabled
	return mcp.ServerConfig{
		ID:        p.ID,
		Name:      p.DisplayName(),
		Transport: tr,
		Command:   p.Command,
		Args:      append([]string(nil), p.Args...),
		URL:       p.URL,
		Env:       p.Env,
		Headers:   p.Headers,
		Auth:      p.Auth,
		Enabled:   &enabled,
	}
}

type LoadError struct {
	Path string
	Err  error
}

type LoadResult struct {
	Plugins []Plugin
	Skipped int
	Errors  []LoadError
	Total   int
}

func (r LoadResult) MCPConfigs() []mcp.ServerConfig {
	var out []mcp.ServerConfig
	for _, p := range r.Plugins {
		if strings.EqualFold(p.Kind, "mcp") {
			out = append(out, p.ToMCPServerConfig())
		}
	}
	return out
}

func (r LoadResult) CommandPlugins() []Plugin {
	var out []Plugin
	for _, p := range r.Plugins {
		if strings.EqualFold(p.Kind, "command") {
			out = append(out, p)
		}
	}
	return out
}

func LoadFile(path string) (Plugin, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Plugin{}, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var p Plugin
	if err := dec.Decode(&p); err != nil {
		return Plugin{}, err
	}
	if p.Version == 0 {
		p.Version = SchemaVersion
	}
	p.SourcePath = path
	return p, nil
}

func SaveFile(path string, p Plugin) error {
	if p.Version == 0 {
		p.Version = SchemaVersion
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := yaml.Marshal(p)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// LoadDir loads all *.yaml / *.yml plugins from dir. Any malformed or invalid
// plugin logs a warning and is skipped so remaining plugins continue loading.
func LoadDir(dir string, logger *slog.Logger) LoadResult {
	var res LoadResult
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && logger != nil {
			logger.Warn("could not read plugins directory", "dir", dir, "error", err)
		}
		return res
	}

	var files []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		lower := strings.ToLower(ent.Name())
		if strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") {
			files = append(files, filepath.Join(dir, ent.Name()))
		}
	}
	sort.Strings(files)

	seenIDs := make(map[string]string)
	for _, path := range files {
		p, err := LoadFile(path)
		if err != nil {
			res.Total++
			res.Errors = append(res.Errors, LoadError{Path: path, Err: err})
			if logger != nil {
				logger.Warn("plugin failed to parse; skipping", "file", filepath.Base(path), "error", err)
			}
			continue
		}
		if !p.Enabled {
			res.Skipped++
			continue
		}
		res.Total++
		if err := p.Validate(); err != nil {
			res.Errors = append(res.Errors, LoadError{Path: path, Err: err})
			if logger != nil {
				logger.Warn("plugin failed validation; skipping", "file", filepath.Base(path), "id", p.ID, "error", err)
			}
			continue
		}
		lk := strings.ToLower(p.ID)
		if prev, dup := seenIDs[lk]; dup {
			dupErr := fmt.Errorf("duplicate plugin id %q (already loaded from %s)", p.ID, filepath.Base(prev))
			res.Errors = append(res.Errors, LoadError{Path: path, Err: dupErr})
			if logger != nil {
				logger.Warn("duplicate plugin id; skipping", "file", filepath.Base(path), "id", p.ID, "existing", filepath.Base(prev))
			}
			continue
		}
		seenIDs[lk] = path
		res.Plugins = append(res.Plugins, p)
	}

	if logger != nil && (res.Total > 0 || res.Skipped > 0) {
		logger.Info("loaded plugins",
			"loaded", len(res.Plugins),
			"attempted", res.Total,
			"failed", len(res.Errors),
			"disabled", res.Skipped,
		)
	}
	return res
}

// RemoteManageRequest is sent over StreamPluginManage (0x09) when the connector owner
// opts into remote plugin management (`lma connect --allow-remote-plugin-install`).
type RemoteManageRequest struct {
	Action         string `json:"action"` // install | enable | disable | uninstall
	ID             string `json:"id"`
	YAMLManifest   string `json:"yaml_manifest,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
}

type RemoteManageResponse struct {
	OK        bool                            `json:"ok"`
	Error     string                          `json:"error,omitempty"`
	PluginID  string                          `json:"plugin_id,omitempty"`
	Action    string                          `json:"action,omitempty"`
	Installed []tunnel.InstalledPluginSummary `json:"installed,omitempty"`
}

// ListInstalledSummaries inspects dir and returns all valid plugin files (enabled & disabled).
func ListInstalledSummaries(dir string) []tunnel.InstalledPluginSummary {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []tunnel.InstalledPluginSummary
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		lower := strings.ToLower(ent.Name())
		if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
			continue
		}
		p, err := LoadFile(filepath.Join(dir, ent.Name()))
		if err != nil || p.Validate() != nil {
			continue
		}
		out = append(out, tunnel.InstalledPluginSummary{
			ID:      p.ID,
			Name:    p.DisplayName(),
			Kind:    p.Kind,
			Enabled: p.Enabled,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// CommandRunner executes allowlisted `kind: command` plugins safely via direct
// exec.CommandContext (never sh -c) and exposes them as MCP servers/tools.
type CommandRunner struct {
	mu            sync.RWMutex
	plugins       map[string]Plugin
	order         []string
	logger        *slog.Logger
	tokenProvider func(ctx context.Context, pluginID, provider string) (mcp.CallAuth, error)
}

// SetTokenProvider registers a local OAuth2 token resolver (e.g. backed by
// `lma data`) for offline/local command plugins configured with auth.type == "oauth2".
func (r *CommandRunner) SetTokenProvider(fn func(ctx context.Context, pluginID, provider string) (mcp.CallAuth, error)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.tokenProvider = fn
	r.mu.Unlock()
}

func NewCommandRunner(list []Plugin, logger *slog.Logger) *CommandRunner {
	r := &CommandRunner{
		plugins: make(map[string]Plugin, len(list)),
		order:   make([]string, 0, len(list)),
		logger:  logger,
	}
	r.Reload(list)
	return r
}

// Reload hot-swaps the active set of command plugins in place.
func (r *CommandRunner) Reload(list []Plugin) {
	if r == nil {
		return
	}
	next := make(map[string]Plugin, len(list))
	order := make([]string, 0, len(list))
	for _, p := range list {
		if !strings.EqualFold(p.Kind, "command") || !p.Enabled {
			continue
		}
		next[p.ID] = p
		order = append(order, p.ID)
	}
	r.mu.Lock()
	r.plugins = next
	r.order = order
	r.mu.Unlock()
}

func (r *CommandRunner) Count() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.order)
}

func (r *CommandRunner) Handles(serverID string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.plugins[serverID]
	return ok
}

func (r *CommandRunner) MCPSummaries() []tunnel.MCPServerSummary {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.order) == 0 {
		return nil
	}
	out := make([]tunnel.MCPServerSummary, 0, len(r.order))
	for _, id := range r.order {
		p := r.plugins[id]
		tools := make([]tunnel.MCPToolSummary, 0, len(p.Tools))
		for _, t := range p.Tools {
			props := make(map[string]any, len(t.Parameters))
			var req []string
			for pname, pspec := range t.Parameters {
				pt := strings.ToLower(strings.TrimSpace(pspec.Type))
				if pt == "" {
					pt = "string"
				}
				prop := map[string]any{"type": pt}
				if pspec.Description != "" {
					prop["description"] = pspec.Description
				}
				if len(pspec.Enum) > 0 {
					prop["enum"] = pspec.Enum
				}
				props[pname] = prop
				if pspec.Required && pspec.Default == "" {
					req = append(req, pname)
				}
			}
			sort.Strings(req)
			schemaObj := map[string]any{
				"type":       "object",
				"properties": props,
			}
			if len(req) > 0 {
				schemaObj["required"] = req
			}
			schemaRaw, _ := json.Marshal(schemaObj)
			tools = append(tools, tunnel.MCPToolSummary{
				Name:                t.Name,
				Description:         t.Description,
				InputSchema:         schemaRaw,
				ReadOnlyHint:        t.ReadOnly,
				RequireConfirmation: t.RequireConfirmation,
			})
		}
		out = append(out, tunnel.MCPServerSummary{
			ID:              p.ID,
			Name:            p.DisplayName(),
			Transport:       "plugin-command",
			CatalogRevision: 1,
			Healthy:         true,
			Auth:            p.Auth.ToMetadata(p.ID, p.URL),
			Tools:           tools,
		})
	}
	return out
}

func (r *CommandRunner) CallMCP(ctx context.Context, serverID, toolName string, args map[string]any) (mcp.CallResponse, error) {
	return r.CallMCPWithAuth(ctx, serverID, toolName, args, nil)
}

func (r *CommandRunner) CallMCPWithAuth(ctx context.Context, serverID, toolName string, args map[string]any, auth *mcp.CallAuth) (mcp.CallResponse, error) {
	r.mu.RLock()
	p, ok := r.plugins[serverID]
	tp := r.tokenProvider
	r.mu.RUnlock()
	if !ok {
		return mcp.CallResponse{}, fmt.Errorf("unknown command plugin %q", serverID)
	}
	var tool *CommandToolSpec
	for i := range p.Tools {
		if p.Tools[i].Name == toolName {
			tool = &p.Tools[i]
			break
		}
	}
	if tool == nil {
		return mcp.CallResponse{}, fmt.Errorf("unknown tool %q in plugin %q", toolName, serverID)
	}

	resolvedParams := make(map[string]string, len(tool.Parameters))
	for pname, pspec := range tool.Parameters {
		val, err := validateParamValue(pname, pspec, args[pname])
		if err != nil {
			return mcp.CallResponse{}, err
		}
		resolvedParams[pname] = val
	}

	// Substitute {{param}} directly into argv slots (no shell interpretation!).
	finalArgs := make([]string, 0, len(tool.Args))
	for _, rawArg := range tool.Args {
		var subErr error
		expanded := reArgToken.ReplaceAllStringFunc(rawArg, func(tok string) string {
			m := reArgToken.FindStringSubmatch(tok)
			if len(m) < 2 {
				return tok
			}
			v, exists := resolvedParams[m[1]]
			if !exists {
				subErr = fmt.Errorf("undeclared parameter %q in args template", m[1])
				return ""
			}
			return v
		})
		if subErr != nil {
			return mcp.CallResponse{}, subErr
		}
		finalArgs = append(finalArgs, expanded)
	}

	timeoutSec := tool.TimeoutSeconds
	if timeoutSec <= 0 {
		timeoutSec = DefaultTimeoutSeconds
	}
	if timeoutSec > MaxTimeoutSeconds {
		timeoutSec = MaxTimeoutSeconds
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, tool.Command, finalArgs...)
	if strings.TrimSpace(tool.Workdir) != "" {
		cmd.Dir = tool.Workdir
	}
	// Resolve local OAuth token via TokenProvider if auth.type == "oauth2" and
	// no ephemeral per-call token was provided.
	effectiveAuth := auth
	if effectiveAuth == nil && p.Auth != nil && p.Auth.Type == "oauth2" && tp != nil {
		prov := strings.TrimSpace(p.Auth.Provider)
		if prov == "" {
			prov = p.ID
		}
		if resolved, terr := tp(runCtx, p.ID, prov); terr == nil && strings.TrimSpace(resolved.AccessToken) != "" {
			effectiveAuth = &resolved
		}
	}
	var ephemeralSecrets []string
	if len(tool.Env) > 0 || (p.Auth != nil && p.Auth.Type == "oauth2" && p.Auth.Inject == "env" && effectiveAuth != nil && strings.TrimSpace(effectiveAuth.AccessToken) != "") {
		env := os.Environ()
		for k, v := range tool.Env {
			env = append(env, k+"="+v)
		}
		if p.Auth != nil && p.Auth.Type == "oauth2" && p.Auth.Inject == "env" && effectiveAuth != nil && strings.TrimSpace(effectiveAuth.AccessToken) != "" {
			env = append(env, p.Auth.EnvVar+"="+effectiveAuth.AccessToken)
			if len(effectiveAuth.AccessToken) >= 4 {
				ephemeralSecrets = append(ephemeralSecrets, effectiveAuth.AccessToken)
			}
		}
		cmd.Env = env
	}

	var limited limitedBuffer
	limited.max = MaxCommandOutputBytes
	cmd.Stdout = &limited
	cmd.Stderr = &limited

	start := time.Now()
	runErr := cmd.Run()
	dur := time.Since(start)

	if r.logger != nil {
		r.logger.Info("plugin command executed",
			"plugin", p.ID,
			"tool", tool.Name,
			"duration_ms", dur.Milliseconds(),
			"ok", runErr == nil,
		)
	}

	outText := strings.TrimSpace(limited.buf.String())
	if len(ephemeralSecrets) > 0 {
		outText = mcp.RedactSecrets(outText, ephemeralSecrets)
	}
	if limited.truncated {
		outText += "\n...(output truncated)"
	}
	if runErr != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return mcp.CallResponse{}, fmt.Errorf("command timed out after %ds", timeoutSec)
		}
		if outText != "" {
			return mcp.CallResponse{}, fmt.Errorf("%v: %s", runErr, outText)
		}
		return mcp.CallResponse{}, runErr
	}
	if outText == "" {
		outText = "(command completed with no output)"
	}
	return mcp.CallResponse{
		ServerID:        p.ID,
		ToolName:        tool.Name,
		CatalogRevision: 1,
		Result: mcp.CallToolResult{
			Content: []map[string]any{{"type": "text", "text": outText}},
		},
	}, nil
}

func validateParamValue(name string, spec ParamSpec, raw any) (string, error) {
	pt := strings.ToLower(strings.TrimSpace(spec.Type))
	if pt == "" {
		pt = "string"
	}
	if raw == nil || raw == "" {
		if spec.Default != "" {
			return spec.Default, nil
		}
		if spec.Required {
			return "", fmt.Errorf("parameter %q is required", name)
		}
		return "", nil
	}

	var strVal string
	switch pt {
	case "integer":
		switch v := raw.(type) {
		case float64:
			strVal = strconv.FormatInt(int64(v), 10)
		case int:
			strVal = strconv.Itoa(v)
		case int64:
			strVal = strconv.FormatInt(v, 10)
		case string:
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return "", fmt.Errorf("parameter %q must be an integer", name)
			}
			strVal = strconv.FormatInt(n, 10)
		default:
			return "", fmt.Errorf("parameter %q must be an integer", name)
		}
	case "boolean":
		switch v := raw.(type) {
		case bool:
			strVal = strconv.FormatBool(v)
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return "", fmt.Errorf("parameter %q must be a boolean", name)
			}
			strVal = strconv.FormatBool(b)
		default:
			return "", fmt.Errorf("parameter %q must be a boolean", name)
		}
	default:
		strVal = fmt.Sprint(raw)
	}

	if strings.ContainsRune(strVal, 0) {
		return "", fmt.Errorf("parameter %q contains invalid NUL byte", name)
	}
	for _, r := range strVal {
		if r < 0x20 && r != '\t' && r != '\n' {
			return "", fmt.Errorf("parameter %q contains control characters", name)
		}
	}
	maxLen := spec.MaxLength
	if maxLen <= 0 {
		maxLen = 512
	}
	if len(strVal) > maxLen {
		return "", fmt.Errorf("parameter %q exceeds max length %d", name, maxLen)
	}
	if len(spec.Enum) > 0 {
		matched := false
		for _, allowed := range spec.Enum {
			if strVal == allowed {
				matched = true
				break
			}
		}
		if !matched {
			return "", fmt.Errorf("parameter %q must be one of %v", name, spec.Enum)
		}
	}
	return strVal, nil
}

type limitedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len() >= l.max {
		l.truncated = true
		return len(p), nil
	}
	rem := l.max - l.buf.Len()
	if len(p) > rem {
		l.buf.Write(p[:rem])
		l.truncated = true
		return len(p), nil
	}
	return l.buf.Write(p)
}

// BuiltinPresets returns curated starter plugin manifests that users can install
// into ~/.config/lma/plugins/ with `lma plugin install <preset>`.
func BuiltinPresets() []Plugin {
	return []Plugin{
		{
			Version:     SchemaVersion,
			ID:          "sysinfo",
			Name:        "Local System Info",
			Description: "Read-only disk usage, uptime, and memory checks on this connector machine.",
			Kind:        "command",
			Enabled:     true,
			Tools: []CommandToolSpec{
				{
					Name:           "disk_usage",
					Description:    "Show filesystem disk usage (df -h).",
					Command:        "df",
					Args:           []string{"-h"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "uptime",
					Description:    "Show machine uptime and load average.",
					Command:        "uptime",
					TimeoutSeconds: 5,
					ReadOnly:       true,
				},
				{
					Name:           "memory_usage",
					Description:    "Show RAM and swap usage (free -h).",
					Command:        "free",
					Args:           []string{"-h"},
					TimeoutSeconds: 5,
					ReadOnly:       true,
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "gpu-monitor",
			Name:        "NVIDIA GPU Monitor",
			Description: "Read-only GPU utilization, VRAM usage, temperature, and running GPU processes via nvidia-smi.",
			Kind:        "command",
			Enabled:     true,
			Dependencies: []DependencySpec{
				{Name: "nvidia-smi", Description: "NVIDIA System Management Interface (GPU driver)"},
			},
			ExamplePrompts: []string{
				"Check my NVIDIA GPU utilization, VRAM usage, and temperature right now.",
				"Show a compact summary of all GPUs and their free VRAM.",
			},
			Tools: []CommandToolSpec{
				{
					Name:           "gpu_status",
					Description:    "Show NVIDIA GPU summary, VRAM usage, temperature, and processes.",
					Command:        "nvidia-smi",
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "gpu_vram",
					Description:    "Show concise per-GPU name, utilization, and VRAM usage.",
					Command:        "nvidia-smi",
					Args:           []string{"--query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu", "--format=csv,noheader"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "neofetch",
			Name:        "System Fetch (Neofetch / Fastfetch)",
			Description: "Read-only OS, kernel, CPU, GPU, and memory hardware summary via neofetch or fastfetch.",
			Kind:        "command",
			Enabled:     true,
			ExamplePrompts: []string{
				"Run fastfetch or neofetch and summarize my machine specs.",
				"What OS, kernel, CPU, and GPU is this connector running?",
			},
			Tools: []CommandToolSpec{
				{
					Name:           "neofetch",
					Description:    "Show plain-text OS, kernel, CPU, GPU, and RAM info via neofetch --stdout.",
					Command:        "neofetch",
					Args:           []string{"--stdout"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "fastfetch",
					Description:    "Show plain-text OS, kernel, CPU, GPU, and RAM info via fastfetch --logo none --pipe.",
					Command:        "fastfetch",
					Args:           []string{"--logo", "none", "--pipe"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "amd-gpu-monitor",
			Name:        "AMD ROCm GPU Monitor",
			Description: "Read-only AMD GPU utilization, VRAM usage, temperature, and compute processes via rocm-smi.",
			Kind:        "command",
			Enabled:     true,
			ExamplePrompts: []string{
				"Check my AMD GPU utilization, VRAM usage, and temperature.",
				"List running compute processes on my AMD GPU.",
			},
			Tools: []CommandToolSpec{
				{
					Name:           "amd_gpu_status",
					Description:    "Show AMD ROCm GPU summary (temperature, power, clocks, utilization).",
					Command:        "rocm-smi",
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "amd_gpu_vram",
					Description:    "Show AMD GPU utilization, VRAM usage, and temperature.",
					Command:        "rocm-smi",
					Args:           []string{"--showuse", "--showmemuse", "--showtemp"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "amd_gpu_processes",
					Description:    "Show running ROCm GPU processes and VRAM allocations.",
					Command:        "rocm-smi",
					Args:           []string{"--showpids"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "amd_smi_metrics",
					Description:    "Show AMD GPU utilization, memory, temperature, and power via amd-smi (ROCm 6+).",
					Command:        "amd-smi",
					Args:           []string{"metric", "-u", "-m", "-t", "-p"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "marp-slides",
			Name:        "Marp Slide Deck Exporter",
			Description: "Convert Marp Markdown slide decks into PowerPoint (.pptx), PDF, or standalone HTML using Marp CLI.",
			Kind:        "command",
			Enabled:     true,
			ExamplePrompts: []string{
				"Convert my deck.md file into a PowerPoint .pptx presentation using Marp.",
				"Export quarterly-review.md to PDF slides.",
			},
			Tools: []CommandToolSpec{
				{
					Name:           "marp_export",
					Description:    "Render a Marp Markdown slide deck to PowerPoint (.pptx), PDF, or HTML via `marp` CLI.",
					Command:        "marp",
					Args:           []string{"--no-stdin", "{{input}}", "--{{format}}", "-o", "{{output}}"},
					TimeoutSeconds: 60,
					Parameters: map[string]ParamSpec{
						"input":  {Type: "string", Description: "Path to the input Marp Markdown file (e.g. ./deck.md)", Required: true},
						"format": {Type: "string", Description: "Output format: pptx, pdf, or html", Required: true, Enum: []string{"pptx", "pdf", "html"}},
						"output": {Type: "string", Description: "Output file path (e.g. ./deck.pptx)", Required: true},
					},
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "kubectl-readonly",
			Name:        "Kubernetes Read-Only (kubectl)",
			Description: "Strictly read-only Kubernetes cluster inspection (nodes, pods, deployments, events, and bounded pod logs — never secrets or mutations).",
			Kind:        "command",
			Enabled:     true,
			Dependencies: []DependencySpec{
				{Name: "kubectl", Description: "Kubernetes CLI", InstallHint: "https://kubernetes.io/docs/tasks/tools/"},
			},
			ExamplePrompts: []string{
				"Check the health of my Kubernetes nodes and list pods in the default namespace.",
				"Show recent Kubernetes events in the default namespace and flag any warnings.",
			},
			Tools: []CommandToolSpec{
				{
					Name:           "k8s_nodes",
					Description:    "List Kubernetes cluster nodes and their readiness status.",
					Command:        "kubectl",
					Args:           []string{"get", "nodes", "-o", "wide"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "k8s_pods",
					Description:    "List pods in a Kubernetes namespace.",
					Command:        "kubectl",
					Args:           []string{"get", "pods", "-n", "{{namespace}}", "-o", "wide"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"namespace": {Type: "string", Description: "Kubernetes namespace", Default: "default", MaxLength: 63},
					},
				},
				{
					Name:           "k8s_deployments",
					Description:    "List deployments in a Kubernetes namespace.",
					Command:        "kubectl",
					Args:           []string{"get", "deployments", "-n", "{{namespace}}"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"namespace": {Type: "string", Description: "Kubernetes namespace", Default: "default", MaxLength: 63},
					},
				},
				{
					Name:           "k8s_events",
					Description:    "List recent Kubernetes events in a namespace sorted by timestamp.",
					Command:        "kubectl",
					Args:           []string{"get", "events", "-n", "{{namespace}}", "--sort-by=.lastTimestamp"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"namespace": {Type: "string", Description: "Kubernetes namespace", Default: "default", MaxLength: 63},
					},
				},
				{
					Name:           "k8s_pod_logs",
					Description:    "Fetch recent bounded logs from a pod in a Kubernetes namespace.",
					Command:        "kubectl",
					Args:           []string{"logs", "{{pod}}", "-n", "{{namespace}}", "--tail={{lines}}"},
					TimeoutSeconds: 15,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"pod":       {Type: "string", Description: "Pod name", Required: true, MaxLength: 128},
						"namespace": {Type: "string", Description: "Kubernetes namespace", Default: "default", MaxLength: 63},
						"lines":     {Type: "integer", Description: "Number of tail log lines", Default: "50"},
					},
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "docker-readonly",
			Name:        "Docker Read-Only",
			Description: "Inspect running Docker containers, resource stats, and recent container logs.",
			Kind:        "command",
			Enabled:     true,
			Dependencies: []DependencySpec{
				{Name: "docker", Description: "Docker CLI", InstallHint: "https://docs.docker.com/engine/install/"},
			},
			Tools: []CommandToolSpec{
				{
					Name:           "list_containers",
					Description:    "List running Docker containers (docker ps).",
					Command:        "docker",
					Args:           []string{"ps", "--format", "table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "container_stats",
					Description:    "Show one-shot CPU and memory stats for running containers.",
					Command:        "docker",
					Args:           []string{"stats", "--no-stream", "--format", "table {{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "container_logs",
					Description:    "Read the last N log lines from a specific Docker container.",
					Command:        "docker",
					Args:           []string{"logs", "--tail", "{{lines}}", "{{container}}"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"container": {Type: "string", Description: "Container name or ID", Required: true, MaxLength: 128},
						"lines":     {Type: "integer", Description: "Number of recent log lines", Default: "50"},
					},
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "network-diag",
			Name:        "Network Diagnostics",
			Description: "Read-only ping, DNS lookup, and listening port diagnostics.",
			Kind:        "command",
			Enabled:     true,
			Tools: []CommandToolSpec{
				{
					Name:           "ping_host",
					Description:    "Send 4 ICMP echo requests to a host.",
					Command:        "ping",
					Args:           []string{"-c", "4", "{{host}}"},
					TimeoutSeconds: 15,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"host": {Type: "string", Description: "Hostname or IP to ping", Required: true, MaxLength: 128},
					},
				},
				{
					Name:           "dns_lookup",
					Description:    "Resolve DNS records for a hostname via dig +short.",
					Command:        "dig",
					Args:           []string{"+short", "{{host}}"},
					TimeoutSeconds: 10,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"host": {Type: "string", Description: "Domain name to resolve", Required: true, MaxLength: 128},
					},
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "git-readonly",
			Name:        "Git Read-Only",
			Description: "Inspect git status, recent commits, and diff stats for a configured repository path (edit workdir before enabling).",
			Kind:        "command",
			Enabled:     false,
			Tools: []CommandToolSpec{
				{
					Name:           "git_status",
					Description:    "Show short working tree status.",
					Command:        "git",
					Args:           []string{"status", "-sb"},
					Workdir:        "/REPLACE_WITH_YOUR_REPO_PATH",
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
				{
					Name:           "git_log",
					Description:    "Show recent oneline commits.",
					Command:        "git",
					Args:           []string{"log", "--oneline", "-n", "{{limit}}"},
					Workdir:        "/REPLACE_WITH_YOUR_REPO_PATH",
					TimeoutSeconds: 10,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"limit": {Type: "integer", Description: "Number of commits to show", Default: "15"},
					},
				},
				{
					Name:           "git_diff_stat",
					Description:    "Show diff summary statistics.",
					Command:        "git",
					Args:           []string{"diff", "--stat"},
					Workdir:        "/REPLACE_WITH_YOUR_REPO_PATH",
					TimeoutSeconds: 10,
					ReadOnly:       true,
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "context7",
			Name:        "Context7 Live Docs MCP",
			Description: "Fetch up-to-date library and framework documentation directly in coding chats (via npx @upstash/context7-mcp).",
			Kind:        "mcp",
			Enabled:     true,
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@upstash/context7-mcp@latest"},
		},
		{
			Version:     SchemaVersion,
			ID:          "sequential-thinking",
			Name:        "Sequential Thinking MCP",
			Description: "Structured step-by-step reasoning and planning scratchpad MCP server for complex tasks.",
			Kind:        "mcp",
			Enabled:     true,
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-sequential-thinking"},
		},
		{
			Version:     SchemaVersion,
			ID:          "fetch-mcp",
			Name:        "MCP Web Fetch",
			Description: "Official MCP web-to-Markdown page retrieval server via uvx mcp-server-fetch.",
			Kind:        "mcp",
			Enabled:     true,
			Transport:   "stdio",
			Command:     "uvx",
			Args:        []string{"mcp-server-fetch"},
		},
		{
			Version:     SchemaVersion,
			ID:          "playwright",
			Name:        "Playwright Browser MCP",
			Description: "Browser automation MCP server via npx @playwright/mcp.",
			Kind:        "mcp",
			Enabled:     true,
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@playwright/mcp@latest"},
		},
		{
			Version:     SchemaVersion,
			ID:          "github",
			Name:        "GitHub MCP",
			Description: "Official GitHub MCP server (set GITHUB_PERSONAL_ACCESS_TOKEN in env before enabling).",
			Kind:        "mcp",
			Enabled:     false,
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-github"},
			Env:         map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "REPLACE_WITH_YOUR_TOKEN"},
		},
		{
			Version:     SchemaVersion,
			ID:          "postgres-readonly",
			Name:        "PostgreSQL Read-Only MCP",
			Description: "Read-only schema inspection and SQL queries against a PostgreSQL database (set connection URI before enabling).",
			Kind:        "mcp",
			Enabled:     false,
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-postgres", "postgresql://user:REPLACE_WITH_PASSWORD@localhost:5432/mydb"},
		},
		{
			Version:     SchemaVersion,
			ID:          "sqlite-mcp",
			Name:        "SQLite MCP",
			Description: "Query and inspect a local SQLite database via uvx mcp-server-sqlite (set database path before enabling).",
			Kind:        "mcp",
			Enabled:     false,
			Transport:   "stdio",
			Command:     "uvx",
			Args:        []string{"mcp-server-sqlite", "--db-path", "/REPLACE_WITH_PATH_TO_DB.sqlite"},
		},
		{
			Version:     SchemaVersion,
			ID:          "code-reviewer",
			Name:        "Code Reviewer Skill",
			Description: "Structured, high-signal code review focusing on correctness, security, edge cases, and minimal diffs.",
			Kind:        "skill",
			Enabled:     true,
			Instructions: `# Code Reviewer Skill

When reviewing code, diffs, or pull requests:

1. **Prioritize real bugs over style**: Focus on correctness, concurrency races, nil/null dereferences, injection/auth flaws, resource leaks, and broken error paths.
2. **Structure your review clearly**:
   - **Blocking Issues**: Must fix before merge (include exact file/symbol, failure scenario, and concrete fix).
   - **Suggestions**: Meaningful readability, performance, or maintainability improvements.
   - **Verified / Looks Good**: Briefly call out what was checked and looks solid.
3. **Keep fixes minimal and idiomatic**: Match the surrounding codebase conventions. Never suggest unrelated refactors.
4. **Be specific**: Cite exact lines, variables, or inputs that trigger the issue.`,
			ExamplePrompts: []string{
				"Review this Go handler for race conditions, input validation bugs, and error handling gaps.",
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "slide-designer",
			Name:        "Slide Deck Designer Skill",
			Description: "Create crisp, executive-ready 16:9 Markdown slide decks compatible with LMA's interactive Slide Deck viewer.",
			Kind:        "skill",
			Enabled:     true,
			Instructions: `# Slide Deck Designer Skill

When asked to build a presentation or slide deck:

1. Always wrap the full presentation inside a single fenced code block using ` + "```slides" + ` (so LMA renders it in the interactive 16:9 viewer and side panel).
2. Separate slides with ` + "`---`" + ` on its own line.
3. Keep each slide scannable:
   - 1 clear headline (` + "`#`" + ` or ` + "`##`" + `)
   - 3–5 concise bullets (max ~12 words per bullet) OR a clean Markdown table / code snippet
   - Never dump walls of paragraphs on a slide.
4. Use speaker notes (` + "`<!-- notes: ... -->`" + `) for talking points that shouldn't clutter the slide.
5. Follow a clear arc: Title → Context/Problem → Key Insights (2–4 slides) → Architecture/Demo → Takeaways & Next Steps.`,
			ExamplePrompts: []string{
				"Create a 6-slide presentation explaining how Local Model Anywhere connects local GPUs to a web UI.",
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "sql-analyst",
			Name:        "SQL Analyst Skill",
			Description: "Write safe, readable, read-only SQL queries and explain query results clearly.",
			Kind:        "skill",
			Enabled:     true,
			Instructions: `# SQL Analyst Skill

When helping with databases or SQL queries:

1. **Default to read-only**: Never emit ` + "`DROP`" + `, ` + "`TRUNCATE`" + `, ` + "`DELETE`" + `, or ` + "`UPDATE`" + ` unless explicitly requested and confirmed.
2. **Inspect schema first**: If database tools are available, check table names and column types before writing queries.
3. **Write clean, bounded queries**: Use explicit column lists, CTEs for clarity, and ` + "`LIMIT`" + ` on exploratory queries.
4. **Summarize results**: Present tabular outputs clearly and call out anomalies, nulls, or caveats in the data.`,
			ExamplePrompts: []string{
				"Help me write a SQL query to find our top 10 most active users over the last 30 days.",
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "incident-triage",
			Name:        "Incident Triage & Debugging Skill",
			Description: "Systematic root-cause analysis for Kubernetes, Docker, backend services, and production outages.",
			Kind:        "skill",
			Enabled:     true,
			Instructions: `# Incident Triage Skill

When troubleshooting an outage, crash, or failing service:

1. **Gather facts before guessing**: Check symptoms, recent deployments/changes, logs, pod/container status, and resource pressure (CPU/RAM/disk).
2. **Form ranked hypotheses**: List the top 2–3 most likely root causes with what evidence would confirm or rule out each one.
3. **Prefer read-only diagnostics first**: Run status/log/describe checks before suggesting restarts or mutations.
4. **Give a crisp action plan**: Separate **Immediate Mitigation** (restore service fast) from **Permanent Fix** (prevent recurrence).`,
			ExamplePrompts: []string{
				"My Kubernetes pod is stuck in CrashLoopBackOff after a deploy — walk me through triaging it.",
			},
		},
	}
}

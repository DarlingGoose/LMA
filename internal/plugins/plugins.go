package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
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
	rePluginID  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	reToolName  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	reArgToken  = regexp.MustCompile(`\{\{([a-zA-Z0-9_]+)\}\}`)
	reservedIDs = map[string]bool{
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
	Minimum     *float64 `yaml:"minimum,omitempty" json:"minimum,omitempty"`
	Maximum     *float64 `yaml:"maximum,omitempty" json:"maximum,omitempty"`
}

type HTTPResponseSpec struct {
	Path           string            `yaml:"path,omitempty" json:"path,omitempty"`
	CursorPath     string            `yaml:"cursor_path,omitempty" json:"cursor_path,omitempty"`
	Fields         map[string]string `yaml:"fields,omitempty" json:"fields,omitempty"`
	Limit          int               `yaml:"limit,omitempty" json:"limit,omitempty"`
	EmptyIfMissing bool              `yaml:"empty_if_missing,omitempty" json:"empty_if_missing,omitempty"`
}

type HTTPVolumeGuard struct {
	ReadTool      string   `yaml:"read_tool" json:"read_tool"`
	SetTool       string   `yaml:"set_tool" json:"set_tool"`
	ValuePath     string   `yaml:"value_path" json:"value_path"`
	SetParameter  string   `yaml:"set_parameter" json:"set_parameter"`
	Maximum       float64  `yaml:"maximum" json:"maximum"`
	WhenParameter string   `yaml:"when_parameter,omitempty" json:"when_parameter,omitempty"`
	WhenValue     string   `yaml:"when_value,omitempty" json:"when_value,omitempty"`
	WhenValues    []string `yaml:"when_values,omitempty" json:"when_values,omitempty"`
}

type HTTPSafeguards struct {
	VolumeGuard *HTTPVolumeGuard `yaml:"volume_guard,omitempty" json:"volume_guard,omitempty"`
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
	TrustedReadOnlyPost bool                 `yaml:"trusted_read_only_post,omitempty" json:"trusted_read_only_post,omitempty"`
	RequireConfirmation bool                 `yaml:"require_confirmation,omitempty" json:"require_confirmation,omitempty"`
	Dangerous           bool                 `yaml:"dangerous,omitempty" json:"dangerous,omitempty"`
	ExecutionTarget     string               `yaml:"execution_target,omitempty" json:"execution_target,omitempty"` // "host" (default) | "sandbox"
	SandboxImage        string               `yaml:"sandbox_image,omitempty" json:"sandbox_image,omitempty"`
	SandboxNetwork      bool                 `yaml:"sandbox_network,omitempty" json:"sandbox_network,omitempty"`
	AllowDynamicArgs    bool                 `yaml:"allow_dynamic_args,omitempty" json:"allow_dynamic_args,omitempty"`
	AllowPatterns       []string             `yaml:"allow_patterns,omitempty" json:"allow_patterns,omitempty"`
	DenyPatterns        []string             `yaml:"deny_patterns,omitempty" json:"deny_patterns,omitempty"`
	Parameters          map[string]ParamSpec `yaml:"parameters,omitempty" json:"parameters,omitempty"`
	Method              string               `yaml:"method,omitempty" json:"method,omitempty"`
	BaseURL             string               `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	Path                string               `yaml:"path,omitempty" json:"path,omitempty"`
	Query               map[string]string    `yaml:"query,omitempty" json:"query,omitempty"`
	Body                map[string]any       `yaml:"body,omitempty" json:"body,omitempty"`
	Response            *HTTPResponseSpec    `yaml:"response,omitempty" json:"response,omitempty"`
	Safeguards          *HTTPSafeguards      `yaml:"safeguards,omitempty" json:"safeguards,omitempty"`
	InternalOnly        bool                 `yaml:"internal_only,omitempty" json:"internal_only,omitempty"`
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
	Version                  int                   `yaml:"version" json:"version"`
	ID                       string                `yaml:"id" json:"id"`
	Name                     string                `yaml:"name" json:"name"`
	Description              string                `yaml:"description,omitempty" json:"description,omitempty"`
	Kind                     string                `yaml:"kind" json:"kind"` // mcp | command | http | skill | component
	Enabled                  bool                  `yaml:"enabled" json:"enabled"`
	ComponentContractVersion int                   `yaml:"component_contract_version,omitempty" json:"component_contract_version,omitempty"`
	PackageVersion           string                `yaml:"package_version,omitempty" json:"package_version,omitempty"`
	PluginDependencies       []PackageDependency   `yaml:"plugin_dependencies,omitempty" json:"plugin_dependencies,omitempty"`
	Components               []ComponentDefinition `yaml:"components,omitempty" json:"components,omitempty"`
	MaxOutputBytes           int                   `yaml:"max_output_bytes,omitempty" json:"max_output_bytes,omitempty"`
	// Required system binaries checked before installing the plugin.
	Dependencies []DependencySpec `yaml:"dependencies,omitempty" json:"dependencies,omitempty"`

	// For kind: mcp
	Transport string            `yaml:"transport,omitempty" json:"transport,omitempty"` // stdio | streamable_http
	Command   string            `yaml:"command,omitempty" json:"command,omitempty"`
	Args      []string          `yaml:"args,omitempty" json:"args,omitempty"`
	URL       string            `yaml:"url,omitempty" json:"url,omitempty"`
	Env       map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	Headers   map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	BaseURL   string            `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	// AllowRemoteHTTP opts a streamable_http MCP plugin into a non-loopback URL.
	// Remote endpoints are rejected unless this is explicitly set, matching the
	// same opt-in required for mcp.yaml servers.
	AllowRemoteHTTP bool            `yaml:"allow_remote_http,omitempty" json:"allow_remote_http,omitempty"`
	Auth            *mcp.AuthConfig `yaml:"auth,omitempty" json:"auth,omitempty"`
	Workdir         string          `yaml:"workdir,omitempty" json:"workdir,omitempty"`

	// For kind: command
	Tools   []CommandToolSpec  `yaml:"tools,omitempty" json:"tools,omitempty"`
	Widgets []WidgetDefinition `yaml:"widgets,omitempty" json:"widgets,omitempty"`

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
	if p.MaxOutputBytes < 0 ||
		p.MaxOutputBytes > mcp.HardMaxOutputBytes {
		return fmt.Errorf(
			"max_output_bytes must be between 0 and %d",
			mcp.HardMaxOutputBytes,
		)
	}

	if p.MaxOutputBytes != 0 && p.Kind != "mcp" {
		return fmt.Errorf(
			"max_output_bytes is only supported for MCP plugins",
		)
	}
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
			if err := mcp.ValidateLoopbackMCPURL(p.URL, p.AllowRemoteHTTP); err != nil {
				return fmt.Errorf("mcp streamable_http plugin %q: %w", id, err)
			}
		default:
			return fmt.Errorf("unsupported mcp transport %q", p.Transport)
		}
		if err := p.Auth.Validate(tr); err != nil {
			return err
		}
		seenDeclared := make(map[string]bool, len(p.Tools))
		for _, t := range p.Tools {
			tn := strings.TrimSpace(t.Name)
			if !reToolName.MatchString(tn) {
				return fmt.Errorf("invalid mcp tool name %q", t.Name)
			}
			if seenDeclared[tn] {
				return fmt.Errorf("duplicate mcp tool name %q", tn)
			}
			seenDeclared[tn] = true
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
				if err := validateParamSpec(pspec); err != nil {
					return fmt.Errorf("tool %q parameter %q: %w", tn, pname, err)
				}
			}
		}
		if err := p.Auth.Validate("command"); err != nil {
			return err
		}
	case "http":
		if err := p.Auth.Validate("http"); err != nil {
			return err
		}
		if err := validateHTTPPlugin(p); err != nil {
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
	case "component":
		if p.ComponentContractVersion != 1 || len(p.Components) == 0 || len(p.Tools) != 0 || len(p.Widgets) != 0 {
			return errors.New("component plugin requires component contract v1 and metadata-only components")
		}
	default:
		return fmt.Errorf("invalid plugin kind %q (must be mcp, command, http, skill, or component)", p.Kind)
	}
	if err := validateComponentContract(p); err != nil {
		return err
	}
	return validatePluginWidgets(p)
}

func (p Plugin) DisplayName() string {
	if strings.TrimSpace(p.Name) != "" {
		return strings.TrimSpace(p.Name)
	}
	return p.ID
}

// toolInputSchema renders a JSON input schema for a declared tool.
func toolInputSchema(t CommandToolSpec) json.RawMessage {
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
		if pspec.Minimum != nil && (pt == "integer" || pt == "number") {
			prop["minimum"] = *pspec.Minimum
		}
		if pspec.Maximum != nil && (pt == "integer" || pt == "number") {
			prop["maximum"] = *pspec.Maximum
		}
		props[pname] = prop
		if pspec.Required && pspec.Default == "" {
			req = append(req, pname)
		}
	}
	if t.AllowDynamicArgs {
		if _, exists := props["args"]; !exists {
			desc := fmt.Sprintf("Arguments passed directly to `%s` as an argv array (no shell interpretation).", t.Command)
			if len(t.AllowPatterns) > 0 {
				desc += " Allowed patterns: " + strings.Join(t.AllowPatterns, ", ") + "."
			}
			if len(t.DenyPatterns) > 0 {
				desc += " Blocked patterns: " + strings.Join(t.DenyPatterns, ", ") + "."
			}
			props["args"] = map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": desc,
			}
			req = append(req, "args")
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
	return schemaRaw
}

// declaredMCPTools exposes manifest-declared tools so a caller-scoped remote MCP
// server can advertise its catalog before any user has signed in.
func (p Plugin) declaredMCPTools() []mcp.DeclaredTool {
	if len(p.Tools) == 0 {
		return nil
	}
	out := make([]mcp.DeclaredTool, 0, len(p.Tools))
	for _, t := range p.Tools {
		out = append(out, mcp.DeclaredTool{
			Name:                t.Name,
			Description:         t.Description,
			InputSchema:         toolInputSchema(t),
			ReadOnlyHint:        t.ReadOnly && !t.Dangerous,
			DestructiveHint:     t.Dangerous,
			RequireConfirmation: t.RequireConfirmation || t.Dangerous,
			InternalOnly:        t.InternalOnly,
		})
	}
	return out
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
		ID:              p.ID,
		Name:            p.DisplayName(),
		Transport:       tr,
		Command:         p.Command,
		Args:            append([]string(nil), p.Args...),
		URL:             p.URL,
		AllowRemoteHTTP: p.AllowRemoteHTTP,
		Env:             p.Env,
		Headers:         p.Headers,
		Auth:            p.Auth,
		DeclaredTools:   p.declaredMCPTools(),
		MaxOutputBytes:  p.MaxOutputBytes,
		Enabled:         &enabled,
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
		if strings.EqualFold(p.Kind, "command") || strings.EqualFold(p.Kind, "http") {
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

// RemoteManageRequest is sent over StreamPluginManage (0x09) for owner-only
// remote plugin & config management.
type RemoteManageRequest struct {
	Action             string                  `json:"action"` // install | enable | disable | uninstall | get_plugin | save_plugin | get_config | save_config
	ID                 string                  `json:"id"`
	ConfigKind         string                  `json:"config_kind,omitempty"` // web | files | opencode
	YAMLManifest       string                  `json:"yaml_manifest,omitempty"`
	ExpectedSHA256     string                  `json:"expected_sha256,omitempty"`
	WidgetPackages     map[string]string       `json:"widget_packages,omitempty"`
	ApprovedLockSHA256 string                  `json:"approved_lock_sha256,omitempty"`
	Origin             string                  `json:"origin,omitempty"`
	Trust              string                  `json:"trust,omitempty"`
	ComponentBundles   []RemoteComponentBundle `json:"component_bundles,omitempty"`
}

type RemoteComponentBundle struct {
	YAMLManifest   string            `json:"yaml_manifest"`
	ManifestSHA256 string            `json:"manifest_sha256"`
	WidgetPackages map[string]string `json:"widget_packages,omitempty"`
	Origin         string            `json:"origin"`
	Trust          string            `json:"trust"`
}

type RemoteManageResponse struct {
	OK               bool                            `json:"ok"`
	Error            string                          `json:"error,omitempty"`
	PluginID         string                          `json:"plugin_id,omitempty"`
	ConfigKind       string                          `json:"config_kind,omitempty"`
	ConfigName       string                          `json:"config_name,omitempty"`
	YAMLManifest     string                          `json:"yaml_manifest,omitempty"`
	Action           string                          `json:"action,omitempty"`
	Installed        []tunnel.InstalledPluginSummary `json:"installed,omitempty"`
	ComponentPreview *ComponentInstallPreview        `json:"component_preview,omitempty"`
	ComponentLock    *ComponentLock                  `json:"component_lock,omitempty"`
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
		widgetMutations := make(map[string]bool)
		widgetConfirmations := make(map[string]bool)
		for _, widget := range p.Widgets {
			for _, action := range widget.Actions {
				widgetMutations[action.Tool] = true
				if action.Confirm {
					widgetConfirmations[action.Tool] = true
				}
			}
		}
		tools := make([]tunnel.InstalledPluginToolSummary, 0, len(p.Tools))
		for _, tool := range p.Tools {
			tools = append(tools, tunnel.InstalledPluginToolSummary{
				Name:                tool.Name,
				Description:         tool.Description,
				ReadOnly:            tool.ReadOnly && !tool.Dangerous,
				RequireConfirmation: tool.RequireConfirmation || tool.Dangerous || widgetConfirmations[tool.Name] || (!tool.ReadOnly && (p.Kind == "http" || widgetMutations[tool.Name])),
			})
		}
		out = append(out, tunnel.InstalledPluginSummary{
			ID:          p.ID,
			Name:        p.DisplayName(),
			Description: p.Description,
			Kind:        p.Kind,
			Enabled:     p.Enabled,
			Tools:       tools,
			WidgetCount: len(p.Widgets),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// CommandRunner executes allowlisted `kind: command` plugins safely via direct
// exec.CommandContext (never sh -c) and exposes them as MCP servers/tools.
type CommandRunner struct {
	mu             sync.RWMutex
	plugins        map[string]Plugin
	order          []string
	logger         *slog.Logger
	tokenProvider  func(ctx context.Context, pluginID, provider string) (mcp.CallAuth, error)
	staticProvider func(ctx context.Context, pluginID, key, kind, origin string) (mcp.CallAuth, error)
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

func (r *CommandRunner) SetStaticCredentialProvider(fn func(ctx context.Context, pluginID, key, kind, origin string) (mcp.CallAuth, error)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.staticProvider = fn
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
		if !(strings.EqualFold(p.Kind, "command") || strings.EqualFold(p.Kind, "http")) || !p.Enabled {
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

// WidgetSummaries publishes only validated, enabled widget definitions.
func (r *CommandRunner) WidgetSummaries() []tunnel.WidgetManifestSummary {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []tunnel.WidgetManifestSummary
	totalBytes := 0
	for _, id := range r.order {
		p := r.plugins[id]
		for _, w := range p.Widgets {
			b, err := json.Marshal(w)
			if err == nil && totalBytes+len(b) <= 256<<10 {
				out = append(out, tunnel.WidgetManifestSummary{PluginID: p.ID, Definition: b})
				totalBytes += len(b)
			}
		}
	}
	return out
}

// MCPWidgetSummaries advertises a declared MCP widget only when its live tool
// catalog still matches the manifest's source and action contract.
func MCPWidgetSummaries(list []Plugin, catalog *tunnel.MCPCapability) []tunnel.WidgetManifestSummary {
	summaries, _ := MCPWidgetSummariesWithDiagnostics(list, catalog)
	return summaries
}

// WidgetAdvertisementDiagnostic explains why a declared widget was not sent to
// the API. It contains no tool arguments, credentials, or resource URLs.
type WidgetAdvertisementDiagnostic struct {
	PluginID string
	WidgetID string
	Property string
	Reason   string
}

func MCPWidgetSummariesWithDiagnostics(list []Plugin, catalog *tunnel.MCPCapability) ([]tunnel.WidgetManifestSummary, []WidgetAdvertisementDiagnostic) {
	var diagnostics []WidgetAdvertisementDiagnostic
	if catalog == nil {
		for _, plugin := range list {
			if !plugin.Enabled || !strings.EqualFold(plugin.Kind, "mcp") {
				continue
			}
			for _, widget := range plugin.Widgets {
				diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{plugin.ID, widget.ID, "mcp.catalog", "live MCP catalog unavailable"})
			}
		}
		return nil, diagnostics
	}
	live := make(map[string]tunnel.MCPServerSummary, len(catalog.Servers))
	for _, server := range catalog.Servers {
		if server.Healthy {
			live[server.ID] = server
		}
	}
	var out []tunnel.WidgetManifestSummary
	totalBytes := 0
	for _, p := range list {
		if !p.Enabled || !strings.EqualFold(p.Kind, "mcp") {
			continue
		}
		if err := p.Validate(); err != nil {
			for _, widget := range p.Widgets {
				diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{p.ID, widget.ID, "manifest", err.Error()})
			}
			continue
		}
		server, ok := live[p.ID]
		if !ok {
			for _, widget := range p.Widgets {
				diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{p.ID, widget.ID, "mcp.server", "live MCP server unavailable or unhealthy"})
			}
			continue
		}
		tools := make(map[string]tunnel.MCPToolSummary, len(server.Tools))
		for _, tool := range server.Tools {
			tools[tool.Name] = tool
		}
		for _, widget := range p.Widgets {
			for _, source := range widget.Sources {
				tool, ok := tools[source.Tool]
				if !ok {
					diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{p.ID, widget.ID, "sources." + source.ID + ".tool", "MCP tool " + source.Tool + " is missing"})
				} else if !tool.ReadOnlyHint || tool.DestructiveHint {
					diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{p.ID, widget.ID, "sources." + source.ID + ".tool", "MCP tool " + source.Tool + " must have readOnlyHint and no destructiveHint"})
				}
			}
			for _, action := range widget.Actions {
				tool, ok := tools[action.Tool]
				if !ok {
					diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{p.ID, widget.ID, "actions." + action.ID + ".tool", "MCP tool " + action.Tool + " is missing"})
				} else if !mcpWidgetActionCompatible(action, tool) {
					diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{p.ID, widget.ID, "actions." + action.ID + ".confirm", "MCP confirmation or read-only hints differ from the widget action"})
				}
			}
			rejected := false
			for _, diagnostic := range diagnostics {
				if diagnostic.PluginID == p.ID && diagnostic.WidgetID == widget.ID {
					rejected = true
					break
				}
			}
			if rejected {
				continue
			}
			encoded, err := json.Marshal(widget)
			if err != nil {
				diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{p.ID, widget.ID, "definition", "widget definition cannot be serialized"})
			} else if totalBytes+len(encoded) > 256<<10 {
				diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{p.ID, widget.ID, "definition", "connector widget catalog exceeds 256 KiB"})
			} else {
				out = append(out, tunnel.WidgetManifestSummary{PluginID: p.ID, Definition: encoded})
				totalBytes += len(encoded)
			}
		}
	}
	return out, diagnostics
}

func mcpWidgetActionCompatible(action WidgetAction, tool tunnel.MCPToolSummary) bool {
	if tool.RequireConfirmation != action.Confirm {
		return false
	}
	if action.Confirm {
		return true
	}
	if action.BackgroundProgress {
		return !tool.DestructiveHint
	}
	return tool.ReadOnlyHint && !tool.DestructiveHint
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
		widgetMutations := map[string]bool{}
		widgetConfirmations := map[string]bool{}
		for _, widget := range p.Widgets {
			for _, action := range widget.Actions {
				widgetMutations[action.Tool] = true
				if action.Confirm {
					widgetConfirmations[action.Tool] = true
				}
			}
		}
		tools := make([]tunnel.MCPToolSummary, 0, len(p.Tools))
		for _, t := range p.Tools {
			tools = append(tools, tunnel.MCPToolSummary{
				Name:                t.Name,
				Description:         t.Description,
				InputSchema:         toolInputSchema(t),
				ReadOnlyHint:        t.ReadOnly && !t.Dangerous,
				DestructiveHint:     t.Dangerous,
				InternalOnly:        t.InternalOnly,
				RequireConfirmation: t.RequireConfirmation || t.Dangerous || widgetConfirmations[t.Name] || (!t.ReadOnly && (p.Kind == "http" || widgetMutations[t.Name])),
			})
		}
		transport := "plugin-command"
		if p.Kind == "http" {
			transport = "plugin-http"
		}
		out = append(out, tunnel.MCPServerSummary{
			ID:              p.ID,
			Name:            p.DisplayName(),
			Transport:       transport,
			CatalogRevision: 1,
			Healthy:         true,
			Auth: p.Auth.ToMetadata(p.ID, func() string {
				if p.Kind == "http" {
					return p.BaseURL
				}
				return p.URL
			}()),
			Tools: tools,
		})
	}
	return out
}

// RenderCommandToolArgs validates typed parameters, substitutes {{param}} slots
// without shell interpolation, and enforces dynamic-arg / allow / deny patterns.
func RenderCommandToolArgs(tool CommandToolSpec, args map[string]any) ([]string, error) {
	resolvedParams := make(map[string]string, len(tool.Parameters))
	for pname, pspec := range tool.Parameters {
		val, err := validateParamValue(pname, pspec, args[pname])
		if err != nil {
			return nil, err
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
			return nil, subErr
		}
		finalArgs = append(finalArgs, expanded)
	}
	if tool.AllowDynamicArgs {
		dynArgs, derr := extractDynamicArgs(args["args"])
		if derr != nil {
			return nil, derr
		}
		if verr := ValidateDynamicArgs(tool, dynArgs); verr != nil {
			return nil, verr
		}
		finalArgs = append(finalArgs, dynArgs...)
	} else if len(tool.DenyPatterns) > 0 || len(tool.AllowPatterns) > 0 {
		// Also enforce allow_patterns / deny_patterns on parameterized commands (e.g. {{script}}).
		if verr := ValidateCommandPatterns(tool, finalArgs); verr != nil {
			return nil, verr
		}
	}
	return finalArgs, nil
}

func (r *CommandRunner) CallMCP(ctx context.Context, serverID, toolName string, args map[string]any) (mcp.CallResponse, error) {
	return r.CallMCPWithAuth(ctx, serverID, toolName, args, nil)
}

func (r *CommandRunner) CallMCPWithAuth(ctx context.Context, serverID, toolName string, args map[string]any, auth *mcp.CallAuth) (mcp.CallResponse, error) {
	r.mu.RLock()
	p, ok := r.plugins[serverID]
	tp := r.tokenProvider
	sp := r.staticProvider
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
	requireConfirmation := tool.RequireConfirmation || tool.Dangerous

	for _, widget := range p.Widgets {
		for _, action := range widget.Actions {
			if action.Tool == tool.Name {
				requireConfirmation = requireConfirmation ||
					action.Confirm ||
					!tool.ReadOnly
			}
		}
	}

	if p.Kind == "http" && !tool.ReadOnly {
		requireConfirmation = true
	}

	if err := mcp.ValidateToolExecution(
		tool.InternalOnly,
		mcp.IsSensitiveCall(ctx),
		tool.ReadOnly,
		tool.Dangerous,
		requireConfirmation,
	); err != nil {
		return mcp.CallResponse{}, err
	}
	effectiveAuth := auth
	if p.Auth != nil && p.Auth.Type != "none" && p.Auth.Type != "local_ref" {
		if effectiveAuth == nil && p.Auth.Type == "oauth2" && tp != nil {
			key := strings.TrimSpace(p.Auth.CredentialKey)
			if key == "" {
				key = strings.TrimSpace(p.Auth.Provider)
			}
			if key == "" {
				key = p.ID
			}
			resolved, terr := tp(ctx, p.ID, key)
			if terr == nil && strings.TrimSpace(resolved.AccessToken) != "" {
				effectiveAuth = &resolved
			}
		}
		if effectiveAuth == nil && p.Auth.Type != "oauth2" && sp != nil {
			origin := ""
			if p.Kind == "http" {
				origin = p.BaseURL
			}
			resolved, terr := sp(ctx, p.ID, p.Auth.CredentialKey, p.Auth.Type, origin)
			if terr == nil && strings.TrimSpace(resolved.AccessToken) != "" {
				effectiveAuth = &resolved
			}
		}
		if effectiveAuth == nil || strings.TrimSpace(effectiveAuth.AccessToken) == "" {
			return mcp.CallResponse{}, errors.New("credential required for plugin")
		}
	}
	if p.Kind == "http" {
		return callHTTPPluginInternal(ctx, p, *tool, args, false, effectiveAuth)
	}

	finalArgs, err := RenderCommandToolArgs(*tool, args)
	if err != nil {
		return mcp.CallResponse{}, err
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

	var cmd *exec.Cmd
	if strings.EqualFold(strings.TrimSpace(tool.ExecutionTarget), "sandbox") {
		img := strings.TrimSpace(tool.SandboxImage)
		if img == "" {
			img = "alpine:3.20"
		}
		dockerArgs := []string{
			"run", "--rm",
			"--cap-drop=ALL",
			"--security-opt=no-new-privileges",
			"--pids-limit=128",
			"--memory=512m",
			"--cpus=1",
			"--read-only",
			"--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=128m",
			"--user", "65534:65534",
			"-e", "HOME=/tmp",
			"-w", "/tmp",
		}
		if !tool.SandboxNetwork {
			dockerArgs = append(dockerArgs, "--network=none")
		}
		dockerArgs = append(dockerArgs, img, tool.Command)
		dockerArgs = append(dockerArgs, finalArgs...)
		cmd = exec.CommandContext(runCtx, "docker", dockerArgs...)
	} else {
		cmd = exec.CommandContext(runCtx, tool.Command, finalArgs...)
		if strings.TrimSpace(tool.Workdir) != "" {
			cmd.Dir = tool.Workdir
		}
	}
	var ephemeralSecrets []string
	if len(tool.Env) > 0 || (p.Auth != nil && p.Auth.Type != "none" && p.Auth.Inject == "env") {
		env := os.Environ()
		for k, v := range tool.Env {
			env = append(env, k+"="+v)
		}
		if p.Auth != nil && p.Auth.Type != "none" && p.Auth.Inject == "env" {
			value := ""
			if p.Auth.Type == "local_ref" {
				value = os.Getenv(p.Auth.LocalRef)
			} else if effectiveAuth != nil {
				value = effectiveAuth.AccessToken
			}
			if len(value) < 4 {
				return mcp.CallResponse{}, errors.New("credential required for command plugin")
			}
			env = append(env, p.Auth.EnvVar+"="+value)
			if len(value) >= 4 {
				ephemeralSecrets = append(ephemeralSecrets, value)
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
		if tool.InternalOnly {
			return mcp.CallResponse{},
				errors.New("internal command execution failed")
		}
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
	result := mcp.CallToolResult{
		Content: []map[string]any{
			{"type": "text", "text": outText},
		},
	}

	if tool.InternalOnly {
		if limited.truncated {
			return mcp.CallResponse{},
				errors.New("internal command output exceeded limit")
		}

		var structured map[string]any

		if err := json.Unmarshal(
			[]byte(outText),
			&structured,
		); err != nil || structured == nil {
			return mcp.CallResponse{},
				errors.New("internal command returned invalid structured output")
		}

		result = mcp.CallToolResult{
			StructuredContent: structured,
		}
	}

	return mcp.CallResponse{
		ServerID:        p.ID,
		ToolName:        tool.Name,
		CatalogRevision: 1,
		Truncated:       limited.truncated,
		Result:          result,
	}, nil
}

func validateParamSpec(spec ParamSpec) error {
	pt := strings.ToLower(strings.TrimSpace(spec.Type))
	if pt == "" {
		pt = "string"
	}
	if pt != "string" && pt != "integer" && pt != "number" && pt != "boolean" {
		return fmt.Errorf("invalid type %q", spec.Type)
	}
	if spec.Minimum != nil || spec.Maximum != nil {
		if pt != "integer" && pt != "number" {
			return errors.New("minimum and maximum require a numeric type")
		}
		if spec.Minimum != nil && (math.IsNaN(*spec.Minimum) || math.IsInf(*spec.Minimum, 0)) {
			return errors.New("minimum must be finite")
		}
		if spec.Maximum != nil && (math.IsNaN(*spec.Maximum) || math.IsInf(*spec.Maximum, 0)) {
			return errors.New("maximum must be finite")
		}
		if spec.Minimum != nil && spec.Maximum != nil && *spec.Minimum > *spec.Maximum {
			return errors.New("minimum exceeds maximum")
		}
	}
	return nil
}

func validateParamValue(name string, spec ParamSpec, raw any) (string, error) {
	pt := strings.ToLower(strings.TrimSpace(spec.Type))
	if pt == "" {
		pt = "string"
	}
	if raw == nil || raw == "" {
		if spec.Default != "" {
			raw = spec.Default
		} else if spec.Required {
			return "", fmt.Errorf("parameter %q is required", name)
		} else {
			return "", nil
		}
	}

	var strVal string
	switch pt {
	case "integer":
		switch v := raw.(type) {
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < math.MinInt64 || v >= 9223372036854775808 {
				return "", fmt.Errorf("parameter %q must be an integer", name)
			}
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
	case "number":
		switch v := raw.(type) {
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return "", fmt.Errorf("parameter %q must be a finite number", name)
			}
			strVal = strconv.FormatFloat(v, 'f', -1, 64)
		case int:
			strVal = strconv.Itoa(v)
		case string:
			n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return "", fmt.Errorf("parameter %q must be a number", name)
			}
			strVal = strconv.FormatFloat(n, 'f', -1, 64)
		default:
			return "", fmt.Errorf("parameter %q must be a number", name)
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
	if spec.Minimum != nil && (pt == "number" || pt == "integer") {
		n, err := strconv.ParseFloat(strVal, 64)
		if err != nil || n < *spec.Minimum {
			return "", fmt.Errorf("parameter %q must be at least %g", name, *spec.Minimum)
		}
	}
	if spec.Maximum != nil && (pt == "number" || pt == "integer") {
		n, err := strconv.ParseFloat(strVal, 64)
		if err != nil || n > *spec.Maximum {
			return "", fmt.Errorf("parameter %q must be at most %g", name, *spec.Maximum)
		}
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
// matchWildcard matches a case-insensitive glob pattern with '*' wildcards
// against target (no regex compilation, linear-time matching).
func matchWildcard(pattern, target string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	t := strings.ToLower(strings.TrimSpace(target))
	if p == "" {
		return false
	}
	if p == "*" {
		return true
	}
	pi, ti, starIdx, matchIdx := 0, 0, -1, 0
	for ti < len(t) {
		if pi < len(p) && p[pi] == t[ti] {
			pi++
			ti++
		} else if pi < len(p) && p[pi] == '*' {
			starIdx = pi
			matchIdx = ti
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			ti = matchIdx
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

func extractDynamicArgs(raw any) ([]string, error) {
	if raw == nil {
		return nil, errors.New("args is required")
	}
	switch v := raw.(type) {
	case []string:
		return v, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				s = fmt.Sprint(item)
			}
			out = append(out, s)
		}
		return out, nil
	case string:
		fields := strings.Fields(v)
		if len(fields) == 0 {
			return nil, errors.New("args must not be empty")
		}
		return fields, nil
	default:
		return nil, errors.New("args must be an array of strings")
	}
}

// ValidateCommandPatterns enforces deny_patterns (checked first — always wins)
// and optional allow_patterns against any resolved argv slice.
func ValidateCommandPatterns(tool CommandToolSpec, args []string) error {
	joined := strings.Join(args, " ")

	for _, pat := range tool.DenyPatterns {
		p := strings.TrimSpace(pat)
		if p == "" {
			continue
		}
		if matchWildcard(p, joined) {
			return fmt.Errorf("command blocked by plugin deny_patterns (%q)", pat)
		}
		if !strings.Contains(p, " ") {
			for _, a := range args {
				if matchWildcard(p, a) {
					return fmt.Errorf("argument %q blocked by plugin deny_patterns (%q)", a, pat)
				}
			}
		}
	}

	if len(tool.AllowPatterns) > 0 {
		matched := false
		for _, pat := range tool.AllowPatterns {
			if matchWildcard(pat, joined) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("command %q is not matched by plugin allow_patterns", joined)
		}
	}
	return nil
}

// ValidateDynamicArgs enforces argv safety, deny_patterns (checked first — always wins),
// and optional allow_patterns on any command plugin tool with allow_dynamic_args: true.
func ValidateDynamicArgs(tool CommandToolSpec, args []string) error {
	if len(args) == 0 {
		return errors.New("at least one argument is required")
	}
	if len(args) > 64 {
		return errors.New("too many arguments (max 64)")
	}
	for _, a := range args {
		if len(a) > 1024 {
			return errors.New("argument exceeds maximum length (1024 chars)")
		}
		if strings.ContainsAny(a, "\x00\r\n") {
			return errors.New("argument contains disallowed control characters")
		}
	}
	return ValidateCommandPatterns(tool, args)
}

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
			ID:          "ollama-catalog",
			Name:        "Ollama Local Model Catalog",
			Description: "Search local models on ollama.com/search?c=local and extract clean model names, capabilities, sizes, downloads, and pullable tags from the HTML.",
			Kind:        "command",
			Enabled:     true,
			Dependencies: []DependencySpec{
				{Name: "python3", Description: "Python 3 standard library for fetching and parsing Ollama catalog HTML"},
			},
			ExamplePrompts: []string{
				"Search Ollama for the newest local coding models with tool support.",
				"List available tags and download sizes for qwen4 on Ollama.",
			},
			Tools: []CommandToolSpec{
				{
					Name:        "search_local_models",
					Description: "Search https://ollama.com/search?c=local and return clean extracted model names, capabilities, parameter sizes, downloads, and descriptions.",
					Command:     "python3",
					Args: []string{
						"-c",
						`import sys, re, html, urllib.request, urllib.parse
q, cap, sort, size, lim = (sys.argv[1:6] + ["", "", "", "", "10"])[:5]
params = [("c", "local")]
if q.strip(): params.append(("q", q.strip()))
if cap.strip() in ("tools", "thinking", "vision", "embedding", "decision"): params.append(("c", cap.strip()))
if sort.strip() in ("popular", "newest", "name", "context"): params.append(("o", sort.strip()))
if size.strip() in ("8", "16", "32", "64", "over64"): params.append(("s", size.strip()))
try: max_n = max(1, min(25, int(lim or "10")))
except ValueError: max_n = 10
url = "https://ollama.com/search?" + urllib.parse.urlencode(params)
req = urllib.request.Request(url, headers={"User-Agent": "LMA-OllamaCatalog/1.0"})
body = urllib.request.urlopen(req, timeout=15).read().decode("utf-8", "replace")
strip = lambda s: re.sub(r"\s+", " ", html.unescape(re.sub(r"<[^>]+>", " ", s))).strip()
items = re.findall(r'<li[^>]*>\s*<a[^>]*href="(/library/[^"]+)"[^>]*>(.*?)</a>\s*</li>', body, re.S)
if not items:
    print("No local Ollama models found for:", url); sys.exit(0)
print(f"Ollama local models ({url}):\n")
for i, (href, inner) in enumerate(items[:max_n], 1):
    h2 = re.search(r"<h2[^>]*>(.*?)</h2>", inner, re.S)
    name = strip(h2.group(1)) if h2 else href.removeprefix("/library/")
    caps = list(dict.fromkeys(strip(x) for x in re.findall(r"bg-indigo-50[^>]*>([^<]+)</span>", inner)))
    sizes = list(dict.fromkeys(strip(x) for x in re.findall(r"bg-\[#ddf4ff\][^>]*>([^<]+)</span>", inner)))
    dl = re.search(r'title="([0-9,]+\s+downloads)"[^>]*>.*?<span[^>]*>([^<]+)</span>', inner, re.S)
    tags = re.search(r">(\d+\s+tags?)</span>", inner)
    upd = re.search(r'title="(Updated [^"]+)"', inner)
    desc = re.search(r'<p[^>]*class="[^"]*line-clamp[^"]*"[^>]*>(.*?)</p>', inner, re.S)
    meta = []
    if sizes: meta.append("sizes: " + ", ".join(sizes))
    if caps: meta.append("capabilities: " + ", ".join(caps))
    if dl: meta.append(strip(dl.group(2)) + " pulls")
    if tags: meta.append(strip(tags.group(1)))
    if upd: meta.append(upd.group(1))
    print(f"{i}. {name}" + (f" ({' | '.join(meta)})" if meta else ""))
    if desc: print("   " + strip(desc.group(1)))
    print("   https://ollama.com" + href)
`,
						"{{query}}",
						"{{capability}}",
						"{{sort}}",
						"{{size}}",
						"{{limit}}",
					},
					TimeoutSeconds: 20,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"query":      {Type: "string", Description: "Optional search keywords (e.g. qwen4, llama, coding)", Default: ""},
						"capability": {Type: "string", Description: "Optional capability filter", Default: "", Enum: []string{"", "tools", "thinking", "vision", "embedding", "decision"}},
						"sort":       {Type: "string", Description: "Sort order", Default: "popular", Enum: []string{"popular", "newest", "name", "context"}},
						"size":       {Type: "string", Description: "Optional max download size in GB", Default: "", Enum: []string{"", "8", "16", "32", "64", "over64"}},
						"limit":      {Type: "integer", Description: "Maximum models to return (1-25)", Default: "10"},
					},
				},
				{
					Name:        "model_tags",
					Description: "List pullable tags, download sizes, and context windows for a specific model on https://ollama.com/library/<model>/tags.",
					Command:     "python3",
					Args: []string{
						"-c",
						`import sys, re, html, urllib.request
model = (sys.argv[1] if len(sys.argv) > 1 else "").strip().removeprefix("/library/").split(":")[0]
try: max_n = max(1, min(30, int(sys.argv[2] if len(sys.argv) > 2 else "15")))
except ValueError: max_n = 15
if not re.match(r"^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,127}$", model) or ".." in model:
    print("Invalid model name:", model); sys.exit(1)
url = f"https://ollama.com/library/{model}/tags"
req = urllib.request.Request(url, headers={"User-Agent": "LMA-OllamaCatalog/1.0"})
body = urllib.request.urlopen(req, timeout=15).read().decode("utf-8", "replace")
strip = lambda s: re.sub(r"\s+", " ", html.unescape(re.sub(r"<[^>]+>", " ", s))).strip()
blocks = body.split("hidden md:flex")[1:]
if not blocks:
    print("No tags found at", url); sys.exit(0)
print(f"Tags for {model} ({url}):\n")
seen = set()
n = 0
for blk in blocks:
    blk = blk.split("</section>")[0].split('<div class="group px-4 py-3"')[0]
    m = re.search(r'<a[^>]*href="/library/([^"]+)"[^>]*>([^<]+)</a>', blk, re.S)
    if not m: continue
    tag = strip(m.group(2))
    if not tag or tag in seen: continue
    seen.add(tag)
    cols = [strip(c) for c in re.findall(r'<(?:p|div)[^>]*class="[^"]*col-span-2[^"]*"[^>]*>(.*?)</(?:p|div)>', blk, re.S)]
    parts = []
    if len(cols) > 0 and cols[0]: parts.append("size=" + cols[0])
    if len(cols) > 1 and cols[1]: parts.append("context=" + cols[1])
    if len(cols) > 2 and cols[2]: parts.append("input=" + cols[2])
    n += 1
    print(f"{n}. {tag}" + (f" ({', '.join(parts)})" if parts else ""))
    if n >= max_n: break
`,
						"{{model}}",
						"{{limit}}",
					},
					TimeoutSeconds: 20,
					ReadOnly:       true,
					Parameters: map[string]ParamSpec{
						"model": {Type: "string", Description: "Exact Ollama model slug (e.g. qwen4, qwen3.8, llama3.2)", Required: true},
						"limit": {Type: "integer", Description: "Maximum tags to return (1-30)", Default: "15"},
					},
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
			ID:          "shell-sandbox",
			Name:        "Sandboxed Shell (Docker)",
			Description: "Run bash commands inside a fresh, hardened ephemeral Docker container (no host files, no network, read-only rootfs, non-root user) with per-call approval.",
			Kind:        "command",
			Enabled:     true,
			Dependencies: []DependencySpec{
				{Name: "docker", Description: "Docker Engine for isolated sandbox containers", InstallHint: "https://docs.docker.com/engine/install/"},
			},
			ExamplePrompts: []string{
				"Use shell-sandbox to check the container OS and test a quick awk/jq one-liner.",
				"Use shell-sandbox to generate 5 random UUIDs and sort them.",
			},
			Tools: []CommandToolSpec{
				{
					Name:                "run",
					Description:         "Run a bash script inside an isolated offline Docker container (debian:bookworm-slim, non-root, ephemeral /tmp). Prompts the user for approval before running.",
					Command:             "bash",
					Args:                []string{"-c", "{{script}}"},
					ExecutionTarget:     "sandbox",
					SandboxImage:        "debian:bookworm-slim",
					SandboxNetwork:      false,
					RequireConfirmation: true,
					TimeoutSeconds:      30,
					Parameters: map[string]ParamSpec{
						"script": {
							Type:        "string",
							Description: "Bash command or script to execute inside the isolated container.",
							Required:    true,
							MaxLength:   4096,
						},
					},
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "host-shell",
			Name:        "Local Host Shell (Dangerous)",
			Description: "DANGEROUS: Run shell commands directly on your local machine with mandatory per-call approval and a built-in safety denylist. Owner-only (never shared to workspace members).",
			Kind:        "command",
			Enabled:     true,
			ExamplePrompts: []string{
				"Use host-shell to check disk usage (`df -h`) and uptime on my machine.",
				"Use host-shell to list running systemd services related to ollama.",
			},
			Tools: []CommandToolSpec{
				{
					Name:                "run",
					Description:         "DANGEROUS: Execute a shell command directly on the connector's local host OS. Always requires explicit per-call user approval and blocks catastrophic commands via deny_patterns.",
					Command:             "sh",
					Args:                []string{"-c", "{{script}}"},
					ExecutionTarget:     "host",
					Dangerous:           true,
					RequireConfirmation: true,
					TimeoutSeconds:      30,
					DenyPatterns: []string{
						"*rm -rf /*",
						"*rm -rf ~*",
						"*rm -fr /*",
						"*mkfs*",
						"*dd if=*",
						"*shutdown*",
						"*reboot*",
						"*poweroff*",
						"*chmod -R 777 /*",
						"*:(){ :|:& };:*",
					},
					Parameters: map[string]ParamSpec{
						"script": {
							Type:        "string",
							Description: "Shell command to execute on the local host (user will be prompted to inspect and approve before it runs).",
							Required:    true,
							MaxLength:   4096,
						},
					},
				},
			},
		},
		{
			Version:     SchemaVersion,
			ID:          "kubectl-cli",
			Name:        "Kubernetes CLI (kubectl with Approval & Denylist)",
			Description: "Run kubectl subcommands with per-call user approval, wildcard allow_patterns, and a built-in denylist blocking destructive verbs (delete, drain, cordon, edit, --force).",
			Kind:        "command",
			Enabled:     true,
			Dependencies: []DependencySpec{
				{Name: "kubectl", Description: "Kubernetes CLI", InstallHint: "https://kubernetes.io/docs/tasks/tools/"},
			},
			ExamplePrompts: []string{
				"Use kubectl-cli to list all pods and their status across every namespace.",
				"Use kubectl-cli to check the rollout status of deployments in the default namespace.",
				"Use kubectl-cli to inspect recent cluster warning events.",
			},
			Tools: []CommandToolSpec{
				{
					Name:                "run",
					Description:         "Run a kubectl command (passed as an argv array, e.g. ['get', 'pods', '-A']). Always prompts the user for approval before running and blocks destructive verbs via deny_patterns.",
					Command:             "kubectl",
					AllowDynamicArgs:    true,
					RequireConfirmation: true,
					TimeoutSeconds:      25,
					AllowPatterns:       []string{"*"},
					DenyPatterns: []string{
						"delete*",
						"drain*",
						"cordon*",
						"taint*",
						"edit*",
						"proxy*",
						"port-forward*",
						"cp*",
						"*--force*",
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
			ID:          "plugin-widget-builder",
			Name:        "Plugin and Widget Builder Skill",
			Description: "Design and write Local Model Anywhere plugin manifests and widgets, including tool contracts, declarative layouts, and packaged custom views.",
			Kind:        "skill",
			Enabled:     true,
			Instructions: `# Plugin and Widget Builder

Use this skill when the user asks to create, extend, or debug an LMA plugin or widget. Produce the requested files or a complete manifest the user can save, not just a design sketch.

1. Inspect the target service, existing manifest, or repository examples before choosing a transport. Use ` + "`kind: http`" + ` for fixed HTTP APIs, ` + "`kind: command`" + ` for local executables, and ` + "`kind: mcp`" + ` for an MCP server. A widget belongs in the same version 1 manifest as its tools. If LMA's ` + "`lma_builtin__docs_search`" + ` is available, consult ` + "`docs/WIDGET_MANIFESTS.md`" + ` and the relevant transport guide; otherwise use the installed repository docs and examples. Do not invent manifest fields or tool behavior.
2. Define each tool's inputs and read-only status accurately. A widget source must call a read-only tool in the same plugin. Use manual or polling refresh, with polling intervals from 2 to 3600 seconds. Bind source arguments to ` + "`$params.*`" + ` only. Map action arguments to declared parameters; mutating actions require ` + "`confirm: true`" + `. Keep credentials in connector-local environment or supported auth configuration, never in a manifest or sample response.
3. Prefer a declarative ` + "`root`" + ` using supported components and simple bindings such as ` + "`$sources.status.value`" + `, ` + "`$params.device`" + `, and ` + "`$event.value`" + `. For a custom view, retain a usable declarative root, bundle a self-contained HTML asset, declare its exact SHA-256 digest and capabilities, and use the ` + "`window.LMAWidget`" + ` bridge for data and actions. Do not assume arbitrary scripts, network access, or browser-side tool calls are allowed.
4. Give widgets stable IDs and positive revisions; increase a revision when changing a published definition. Match bindings to the actual tool JSON shape. Include useful empty, loading, and error states where the renderer or custom view supports them. Keep sample data synthetic and bounded.
5. Validate the result with ` + "`lma plugin validate --dir <directory>`" + ` when a local CLI and files are available. For repository changes, run focused plugin or widget tests as appropriate. Report what was validated, required connector setup, and any unverified external API assumptions. Publish or install only when requested.

Useful starting points: ` + "`configs/plugins/widget-controls.example.yaml`" + `, ` + "`configs/plugins/cider-v1-widget.example.yaml`" + `, ` + "`docs/HTTP_PLUGINS.md`" + `, and ` + "`docs/WIDGET_REFERENCE_GUIDE.md`" + `.`,
			ExamplePrompts: []string{
				"Write an LMA HTTP plugin and a live widget for my local service's status endpoint.",
				"Add a confirmable action and a custom view to this widget manifest.",
			},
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

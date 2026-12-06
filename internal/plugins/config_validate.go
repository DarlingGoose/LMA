package plugins

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/opencode"
	"github.com/DarlingGoose/lma/internal/webmcp"
	"gopkg.in/yaml.v3"
)

// ConfigValidationResult is returned by ValidateRemoteYAML before saving a local plugin or config file.
type ConfigValidationResult struct {
	OK      bool     `json:"ok"`
	Kind    string   `json:"kind"`
	Errors  []string `json:"errors,omitempty"`
	Summary string   `json:"summary,omitempty"`
}

// ValidateRemoteYAML validates YAML syntax and schema for a local plugin or connector config
// (plugin | web | files | opencode) before sending it over the tunnel.
// Note: for local plugin edits, personal env tokens are allowed (unlike public store publishing),
// while YAML syntax, schema, and command/shell safety checks are still strictly enforced.
func ValidateRemoteYAML(kind, expectedID, rawYAML string) ConfigValidationResult {
	kind = strings.ToLower(strings.TrimSpace(kind))
	raw := strings.TrimSpace(rawYAML)
	if raw == "" {
		return ConfigValidationResult{
			OK:     false,
			Kind:   kind,
			Errors: []string{"YAML content cannot be empty"},
		}
	}

	switch kind {
	case "plugin":
		p, err := ParseYAML(raw)
		if err != nil {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{err.Error()}}
		}
		if expectedID != "" && !strings.EqualFold(strings.TrimSpace(p.ID), strings.TrimSpace(expectedID)) {
			return ConfigValidationResult{
				OK:     false,
				Kind:   kind,
				Errors: []string{fmt.Sprintf("plugin id %q must match target plugin %q", p.ID, expectedID)},
			}
		}
		// Run safety checks (shell wrapper / undeclared placeholders / transport / skill length)
		var errs []string
		rep := VerifyManifest(p.ID, p.Description, raw)
		for _, chk := range rep.Checks {
			if !chk.Passed && chk.Name != "Secret scan" && chk.Name != "Slug format" && chk.Name != "Description" {
				errs = append(errs, chk.Name+": "+chk.Message)
			}
		}
		if len(errs) > 0 {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: errs}
		}
		return ConfigValidationResult{
			OK:      true,
			Kind:    kind,
			Summary: fmt.Sprintf("Valid %s plugin (%s)", p.Kind, p.DisplayName()),
		}

	case "web":
		var cfg webmcp.Config
		dec := yaml.NewDecoder(bytes.NewReader([]byte(raw)))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{"invalid web.yaml: " + err.Error()}}
		}
		mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
		if mode != "" && mode != "direct" && mode != "flaresolverr" {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{fmt.Sprintf("mode must be 'direct' or 'flaresolverr', got %q", cfg.Mode)}}
		}
		if cfg.Enabled && len(cfg.AllowedDomains) == 0 {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{"allowed_domains must contain at least one domain (or '*' for any public domain) when enabled"}}
		}
		return ConfigValidationResult{
			OK:      true,
			Kind:    kind,
			Summary: fmt.Sprintf("Valid web.yaml (enabled=%v, mode=%s, %d domain rule(s))", cfg.Enabled, cfg.Mode, len(cfg.AllowedDomains)),
		}

	case "files":
		var cfg files.Config
		dec := yaml.NewDecoder(bytes.NewReader([]byte(raw)))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{"invalid files.yaml: " + err.Error()}}
		}
		dirs := cfg.EffectiveDirs()
		if len(dirs) == 0 {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{"files.yaml must specify root_dir or at least one entry in dirs"}}
		}
		execMode := strings.ToLower(strings.TrimSpace(cfg.ExecuteMode))
		if execMode != "" && execMode != "none" && execMode != "docker" && execMode != "kubernetes" {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{fmt.Sprintf("execute_mode must be 'none', 'docker', or 'kubernetes', got %q", cfg.ExecuteMode)}}
		}
		return ConfigValidationResult{
			OK:      true,
			Kind:    kind,
			Summary: fmt.Sprintf("Valid files.yaml (%d mount(s), execute_mode=%s)", len(dirs), execMode),
		}

	case "opencode":
		var cfg opencode.Config
		dec := yaml.NewDecoder(bytes.NewReader([]byte(raw)))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{"invalid opencode.yaml: " + err.Error()}}
		}
		repos := cfg.EffectiveRepos()
		if len(repos) == 0 {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{"opencode.yaml must specify repo_path or at least one entry in repos"}}
		}
		execMode := strings.ToLower(strings.TrimSpace(cfg.ExecuteMode))
		if execMode != "" && execMode != "none" && execMode != "docker" && execMode != "kubernetes" {
			return ConfigValidationResult{OK: false, Kind: kind, Errors: []string{fmt.Sprintf("execute_mode must be 'none', 'docker', or 'kubernetes', got %q", cfg.ExecuteMode)}}
		}
		return ConfigValidationResult{
			OK:      true,
			Kind:    kind,
			Summary: fmt.Sprintf("Valid opencode.yaml (%d repo(s), execute_mode=%s)", len(repos), execMode),
		}

	default:
		return ConfigValidationResult{
			OK:     false,
			Kind:   kind,
			Errors: []string{fmt.Sprintf("unsupported config kind %q (expected plugin, web, files, or opencode)", kind)},
		}
	}
}

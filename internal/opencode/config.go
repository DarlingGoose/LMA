package opencode

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/DarlingGoose/lma/internal/files"
	"gopkg.in/yaml.v3"
)

const ConfigSchemaVersion = 1

type RepoMount struct {
	Label string `yaml:"label" json:"label"`
	Path  string `yaml:"path" json:"path"`
}

type Config struct {
	Version        int                   `yaml:"version" json:"version"`
	Profile        string                `yaml:"profile,omitempty" json:"profile,omitempty"`
	RepoPath       string                `yaml:"repo_path,omitempty" json:"repo_path,omitempty"`
	Repos          []RepoMount           `yaml:"repos,omitempty" json:"repos,omitempty"`
	AuditLogPath   string                `yaml:"audit_log_path,omitempty" json:"audit_log_path,omitempty"`
	ExecuteMode    string                `yaml:"execute_mode" json:"execute_mode"` // none | docker | kubernetes
	AllowNetwork   bool                  `yaml:"allow_network" json:"allow_network"`
	MaxDiffBytes   int64                 `yaml:"max_diff_bytes" json:"max_diff_bytes"`
	MaxFileBytes   int64                 `yaml:"max_file_bytes" json:"max_file_bytes"`
	IgnoredPaths   []string              `yaml:"ignored_paths" json:"ignored_paths"`
	PolicyVersion  int64                 `yaml:"policy_version" json:"policy_version"`
	ExecLimits     files.ExecutionLimits `yaml:"exec_limits" json:"exec_limits"`
}

// EffectiveRepos returns all configured coding workspace repos/areas, supporting
// both the legacy single `repo_path` field and the multi-area `repos:` list.
func (c Config) EffectiveRepos() []RepoMount {
	if len(c.Repos) > 0 {
		out := make([]RepoMount, 0, len(c.Repos))
		seen := make(map[string]bool)
		for _, r := range c.Repos {
			p := strings.TrimSpace(r.Path)
			if p == "" {
				continue
			}
			lbl := strings.TrimSpace(r.Label)
			if lbl == "" {
				lbl = filepath.Base(filepath.Clean(p))
			}
			key := strings.ToLower(lbl)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, RepoMount{Label: lbl, Path: p})
		}
		return out
	}
	if strings.TrimSpace(c.RepoPath) != "" {
		p := strings.TrimSpace(c.RepoPath)
		return []RepoMount{{Label: filepath.Base(filepath.Clean(p)), Path: p}}
	}
	return nil
}

func DefaultConfig() Config {
	return Config{
		Version:       ConfigSchemaVersion,
		ExecuteMode:   "none",
		AllowNetwork:  false,
		MaxDiffBytes:  1 << 20,
		MaxFileBytes:  512 << 10,
		IgnoredPaths:  []string{".git", ".gitmodules", ".env", ".env.local"},
		PolicyVersion: 1,
		ExecLimits: files.ExecutionLimits{
			TimeoutSeconds: 60,
			MemoryMB:       512,
			CPUMillicores:  1000,
			PIDsLimit:      64,
			MaxOutputBytes: 128 << 10,
			AllowNetwork:   false,
		},
	}
}

func DefaultConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "lma", "opencode.yaml"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lma", "opencode.yaml"), nil
}

func (c Config) Validate() error {
	if c.Version != ConfigSchemaVersion {
		return fmt.Errorf("unsupported opencode.yaml schema version %d", c.Version)
	}
	repos := c.EffectiveRepos()
	if len(repos) == 0 {
		return errors.New("repo_path or repos is required; never inferred from current working directory")
	}
	seenLabels := make(map[string]bool, len(repos))
	for _, r := range repos {
		if !filepath.IsAbs(r.Path) {
			return fmt.Errorf("repo path must be an absolute path: %q", r.Path)
		}
		info, err := os.Stat(r.Path)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("repo path must be an existing directory: %q", r.Path)
		}
		lk := strings.ToLower(strings.TrimSpace(r.Label))
		if lk == "" || strings.ContainsAny(lk, `/\`) {
			return fmt.Errorf("invalid repo label %q", r.Label)
		}
		if seenLabels[lk] {
			return fmt.Errorf("duplicate repo label %q", r.Label)
		}
		seenLabels[lk] = true
		if strings.TrimSpace(c.AuditLogPath) != "" {
			canonRepo, _ := filepath.EvalSymlinks(r.Path)
			absAudit, _ := filepath.Abs(c.AuditLogPath)
			if rel, rerr := filepath.Rel(canonRepo, absAudit); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("audit_log_path must be outside repo %q", r.Label)
			}
		}
	}
	switch strings.ToLower(strings.TrimSpace(c.ExecuteMode)) {
	case "none", "docker", "kubernetes":
	default:
		return fmt.Errorf("invalid execute_mode %q", c.ExecuteMode)
	}
	return nil
}

func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, err
	}
	if cfg.Version == 0 {
		cfg.Version = ConfigSchemaVersion
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func SaveConfig(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

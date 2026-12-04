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

type Config struct {
	Version        int                   `yaml:"version" json:"version"`
	Profile        string                `yaml:"profile,omitempty" json:"profile,omitempty"`
	RepoPath       string                `yaml:"repo_path" json:"repo_path"`
	AuditLogPath   string                `yaml:"audit_log_path,omitempty" json:"audit_log_path,omitempty"`
	ExecuteMode    string                `yaml:"execute_mode" json:"execute_mode"` // none | docker | kubernetes
	AllowNetwork   bool                  `yaml:"allow_network" json:"allow_network"`
	MaxDiffBytes   int64                 `yaml:"max_diff_bytes" json:"max_diff_bytes"`
	MaxFileBytes   int64                 `yaml:"max_file_bytes" json:"max_file_bytes"`
	IgnoredPaths   []string              `yaml:"ignored_paths" json:"ignored_paths"`
	PolicyVersion  int64                 `yaml:"policy_version" json:"policy_version"`
	ExecLimits     files.ExecutionLimits `yaml:"exec_limits" json:"exec_limits"`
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
	if strings.TrimSpace(c.RepoPath) == "" {
		return errors.New("repo_path is required; never inferred from current working directory")
	}
	if !filepath.IsAbs(c.RepoPath) {
		return fmt.Errorf("repo_path must be an absolute path: %q", c.RepoPath)
	}
	info, err := os.Stat(c.RepoPath)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("repo_path must be an existing directory: %q", c.RepoPath)
	}
	switch strings.ToLower(strings.TrimSpace(c.ExecuteMode)) {
	case "none", "docker", "kubernetes":
	default:
		return fmt.Errorf("invalid execute_mode %q", c.ExecuteMode)
	}
	if strings.TrimSpace(c.AuditLogPath) != "" {
		canonRepo, _ := filepath.EvalSymlinks(c.RepoPath)
		absAudit, _ := filepath.Abs(c.AuditLogPath)
		if rel, rerr := filepath.Rel(canonRepo, absAudit); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return errors.New("audit_log_path must be outside repo_path")
		}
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

package files

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	ConfigSchemaVersion = 1

	DefaultMaxTotalBytes int64 = 512 << 20 // 512 MiB
	DefaultMaxFileBytes  int64 = 32 << 20  // 32 MiB
	DefaultMaxFileCount  int   = 10000
	DefaultMaxPreview    int64 = 64 << 10 // 64 KiB
)

var DefaultAllowedTypes = []string{
	"text/plain",
	"text/markdown",
	"text/html",
	"text/csv",
	"application/json",
	"image/png",
	"image/jpeg",
	"image/webp",
	"image/svg+xml",
	"application/pdf",
	"audio/wav",
	"audio/mpeg",
	"audio/webm",
	"audio/ogg",
}

type ExecutionLimits struct {
	TimeoutSeconds int   `yaml:"timeout_seconds" json:"timeout_seconds"`
	MemoryMB       int64 `yaml:"memory_mb" json:"memory_mb"`
	CPUMillicores  int64 `yaml:"cpu_millicores" json:"cpu_millicores"`
	PIDsLimit      int64 `yaml:"pids_limit" json:"pids_limit"`
	MaxOutputBytes int64 `yaml:"max_output_bytes" json:"max_output_bytes"`
	AllowNetwork   bool  `yaml:"allow_network" json:"allow_network"`
}

type DirMount struct {
	Label string `yaml:"label" json:"label"`
	Path  string `yaml:"path" json:"path"`
}

type Config struct {
	Version       int             `yaml:"version" json:"version"`
	Profile       string          `yaml:"profile,omitempty" json:"profile,omitempty"`
	Label         string          `yaml:"label,omitempty" json:"label,omitempty"`
	RootDir       string          `yaml:"root_dir,omitempty" json:"root_dir,omitempty"`
	Dirs          []DirMount      `yaml:"dirs,omitempty" json:"dirs,omitempty"`
	AuditLogPath  string          `yaml:"audit_log_path,omitempty" json:"audit_log_path,omitempty"`
	AllowRead     bool            `yaml:"allow_read" json:"allow_read"`
	AllowWrite    bool            `yaml:"allow_write" json:"allow_write"`
	AllowDelete   bool            `yaml:"allow_delete" json:"allow_delete"`
	AllowRename   bool            `yaml:"allow_rename" json:"allow_rename"`
	MaxTotalBytes int64           `yaml:"max_total_bytes" json:"max_total_bytes"`
	MaxFileBytes  int64           `yaml:"max_file_bytes" json:"max_file_bytes"`
	MaxFileCount  int             `yaml:"max_file_count" json:"max_file_count"`
	AllowedTypes  []string        `yaml:"allowed_types" json:"allowed_types"`
	ExecuteMode   string          `yaml:"execute_mode" json:"execute_mode"` // none | docker | kubernetes
	KubeNamespace string          `yaml:"kube_namespace,omitempty" json:"kube_namespace,omitempty"`
	ExecLimits    ExecutionLimits `yaml:"exec_limits" json:"exec_limits"`
}

type FlagOverrides struct {
	Profile       *string
	Label         *string
	RootDir       *string
	Dirs          []DirMount
	AuditLogPath  *string
	AllowRead     *bool
	AllowWrite    *bool
	AllowDelete   *bool
	AllowRename   *bool
	MaxTotalBytes *int64
	MaxFileBytes  *int64
	MaxFileCount  *int
	AllowedTypes  []string
	ExecuteMode   *string
}

func DefaultConfig() Config {
	return Config{
		Version:       ConfigSchemaVersion,
		AllowRead:     true,
		AllowWrite:    true,
		AllowDelete:   true,
		AllowRename:   true,
		MaxTotalBytes: DefaultMaxTotalBytes,
		MaxFileBytes:  DefaultMaxFileBytes,
		MaxFileCount:  DefaultMaxFileCount,
		AllowedTypes:  append([]string(nil), DefaultAllowedTypes...),
		ExecuteMode:   "none",
		KubeNamespace: "lma-sandbox",
		ExecLimits: ExecutionLimits{
			TimeoutSeconds: 30,
			MemoryMB:       256,
			CPUMillicores:  500,
			PIDsLimit:      64,
			MaxOutputBytes: 64 << 10,
			AllowNetwork:   false,
		},
	}
}

// DefaultConfigPath returns ${XDG_CONFIG_HOME:-~/.config}/lma/files.yaml on Linux
// and OS user-config equivalents on macOS/Windows.
func DefaultConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "lma", "files.yaml"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", herr
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "lma", "files.yaml"), nil
}

func DefaultAuditLogPath() (string, error) {
	cfgPath, err := DefaultConfigPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(cfgPath), "files-audit.jsonl"), nil
}

// LoadEffectiveConfig resolves settings using strict precedence:
// flags > LMA_FILES_* environment > selected config file > built-in defaults.
func LoadEffectiveConfig(explicitConfigPath string, flags FlagOverrides, getenv func(string) string) (Config, string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := DefaultConfig()

	cfgPath := strings.TrimSpace(explicitConfigPath)
	explicit := cfgPath != ""
	if !explicit {
		var err error
		cfgPath, err = DefaultConfigPath()
		if err != nil {
			return Config{}, "", err
		}
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if explicit {
				return Config{}, cfgPath, fmt.Errorf("config file not found: %s", cfgPath)
			}
			// Missing default file is permitted ONLY if flags or env provide root_dir.
		} else {
			return Config{}, cfgPath, fmt.Errorf("read config file: %w", err)
		}
	} else {
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		var fileCfg Config
		if err := dec.Decode(&fileCfg); err != nil {
			return Config{}, cfgPath, fmt.Errorf("invalid config yaml (%s): %w", cfgPath, err)
		}
		if fileCfg.Version == 0 {
			fileCfg.Version = ConfigSchemaVersion
		}
		if fileCfg.Version != ConfigSchemaVersion {
			return Config{}, cfgPath, fmt.Errorf("unsupported files.yaml schema version %d (expected %d)", fileCfg.Version, ConfigSchemaVersion)
		}
		mergeNonZero(&cfg, fileCfg)
	}

	applyEnvOverrides(&cfg, getenv)
	applyFlagOverrides(&cfg, flags)

	if strings.TrimSpace(cfg.AuditLogPath) == "" {
		if defAudit, aerr := DefaultAuditLogPath(); aerr == nil {
			cfg.AuditLogPath = defAudit
		}
	}
	if strings.TrimSpace(cfg.Label) == "" && strings.TrimSpace(cfg.RootDir) != "" {
		cfg.Label = filepath.Base(filepath.Clean(cfg.RootDir))
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, cfgPath, err
	}
	return cfg, cfgPath, nil
}

func mergeNonZero(dst *Config, src Config) {
	dst.Version = src.Version
	if src.Profile != "" {
		dst.Profile = src.Profile
	}
	if src.Label != "" {
		dst.Label = src.Label
	}
	if src.RootDir != "" {
		dst.RootDir = src.RootDir
	}
	if len(src.Dirs) > 0 {
		dst.Dirs = append([]DirMount(nil), src.Dirs...)
	}
	if src.AuditLogPath != "" {
		dst.AuditLogPath = src.AuditLogPath
	}
	dst.AllowRead = src.AllowRead
	dst.AllowWrite = src.AllowWrite
	dst.AllowDelete = src.AllowDelete
	dst.AllowRename = src.AllowRename
	if src.MaxTotalBytes > 0 {
		dst.MaxTotalBytes = src.MaxTotalBytes
	}
	if src.MaxFileBytes > 0 {
		dst.MaxFileBytes = src.MaxFileBytes
	}
	if src.MaxFileCount > 0 {
		dst.MaxFileCount = src.MaxFileCount
	}
	if len(src.AllowedTypes) > 0 {
		dst.AllowedTypes = append([]string(nil), src.AllowedTypes...)
	}
	if src.ExecuteMode != "" {
		dst.ExecuteMode = src.ExecuteMode
	}
	if src.KubeNamespace != "" {
		dst.KubeNamespace = src.KubeNamespace
	}
	if src.ExecLimits.TimeoutSeconds > 0 {
		dst.ExecLimits.TimeoutSeconds = src.ExecLimits.TimeoutSeconds
	}
	if src.ExecLimits.MemoryMB > 0 {
		dst.ExecLimits.MemoryMB = src.ExecLimits.MemoryMB
	}
	if src.ExecLimits.CPUMillicores > 0 {
		dst.ExecLimits.CPUMillicores = src.ExecLimits.CPUMillicores
	}
	if src.ExecLimits.PIDsLimit > 0 {
		dst.ExecLimits.PIDsLimit = src.ExecLimits.PIDsLimit
	}
	if src.ExecLimits.MaxOutputBytes > 0 {
		dst.ExecLimits.MaxOutputBytes = src.ExecLimits.MaxOutputBytes
	}
	dst.ExecLimits.AllowNetwork = src.ExecLimits.AllowNetwork
}

func applyEnvOverrides(cfg *Config, getenv func(string) string) {
	if v := strings.TrimSpace(getenv("LMA_FILES_PROFILE")); v != "" {
		cfg.Profile = v
	}
	if v := strings.TrimSpace(getenv("LMA_FILES_LABEL")); v != "" {
		cfg.Label = v
	}
	if v := strings.TrimSpace(getenv("LMA_FILES_DIR")); v != "" {
		cfg.RootDir = v
	}
	if v := strings.TrimSpace(getenv("LMA_FILES_AUDIT_LOG")); v != "" {
		cfg.AuditLogPath = v
	}
	if v := strings.TrimSpace(getenv("LMA_FILES_EXECUTE")); v != "" {
		cfg.ExecuteMode = strings.ToLower(v)
	}
	if v := strings.TrimSpace(getenv("LMA_FILES_MAX_BYTES")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			cfg.MaxTotalBytes = n
		}
	}
	if v := strings.TrimSpace(getenv("LMA_FILES_MAX_FILE_BYTES")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			cfg.MaxFileBytes = n
		}
	}
	if v := strings.TrimSpace(getenv("LMA_FILES_ALLOW_TYPES")); v != "" {
		var list []string
		for _, part := range strings.Split(v, ",") {
			if t := strings.TrimSpace(part); t != "" {
				list = append(list, t)
			}
		}
		if len(list) > 0 {
			cfg.AllowedTypes = list
		}
	}
	if v := strings.TrimSpace(getenv("LMA_FILES_ALLOW_WRITE")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.AllowWrite = b
		}
	}
	if v := strings.TrimSpace(getenv("LMA_FILES_ALLOW_DELETE")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.AllowDelete = b
		}
	}
}

func applyFlagOverrides(cfg *Config, flags FlagOverrides) {
	if flags.Profile != nil && strings.TrimSpace(*flags.Profile) != "" {
		cfg.Profile = strings.TrimSpace(*flags.Profile)
	}
	if flags.Label != nil && strings.TrimSpace(*flags.Label) != "" {
		cfg.Label = strings.TrimSpace(*flags.Label)
	}
	if flags.RootDir != nil && strings.TrimSpace(*flags.RootDir) != "" {
		cfg.RootDir = strings.TrimSpace(*flags.RootDir)
	}
	if len(flags.Dirs) > 0 {
		cfg.Dirs = append([]DirMount(nil), flags.Dirs...)
	}
	if flags.AuditLogPath != nil && strings.TrimSpace(*flags.AuditLogPath) != "" {
		cfg.AuditLogPath = strings.TrimSpace(*flags.AuditLogPath)
	}
	if flags.AllowRead != nil {
		cfg.AllowRead = *flags.AllowRead
	}
	if flags.AllowWrite != nil {
		cfg.AllowWrite = *flags.AllowWrite
	}
	if flags.AllowDelete != nil {
		cfg.AllowDelete = *flags.AllowDelete
	}
	if flags.AllowRename != nil {
		cfg.AllowRename = *flags.AllowRename
	}
	if flags.MaxTotalBytes != nil && *flags.MaxTotalBytes > 0 {
		cfg.MaxTotalBytes = *flags.MaxTotalBytes
	}
	if flags.MaxFileBytes != nil && *flags.MaxFileBytes > 0 {
		cfg.MaxFileBytes = *flags.MaxFileBytes
	}
	if flags.MaxFileCount != nil && *flags.MaxFileCount > 0 {
		cfg.MaxFileCount = *flags.MaxFileCount
	}
	if len(flags.AllowedTypes) > 0 {
		cfg.AllowedTypes = append([]string(nil), flags.AllowedTypes...)
	}
	if flags.ExecuteMode != nil && strings.TrimSpace(*flags.ExecuteMode) != "" {
		cfg.ExecuteMode = strings.ToLower(strings.TrimSpace(*flags.ExecuteMode))
	}
}

// ValidateMountLabel ensures a directory label is a safe single path segment.
func ValidateMountLabel(label string) error {
	l := strings.TrimSpace(label)
	if l == "" || l == "." || l == ".." {
		return fmt.Errorf("invalid directory label %q", label)
	}
	if strings.ContainsAny(l, "/\\\x00") {
		return fmt.Errorf("directory label %q must not contain path separators", label)
	}
	for _, r := range l {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("directory label %q contains control characters", label)
		}
	}
	return nil
}

// ParseDirMountSpec parses either "label=/abs/path" or "/abs/path".
func ParseDirMountSpec(raw string) (DirMount, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DirMount{}, errors.New("empty directory specification")
	}
	var label, p string
	if idx := strings.IndexByte(s, '='); idx > 0 {
		label = strings.TrimSpace(s[:idx])
		p = strings.TrimSpace(s[idx+1:])
	} else {
		p = s
	}
	if p == "" {
		return DirMount{}, fmt.Errorf("missing path in directory specification %q", raw)
	}
	if label == "" {
		label = filepath.Base(filepath.Clean(p))
	}
	if err := ValidateMountLabel(label); err != nil {
		return DirMount{}, err
	}
	return DirMount{Label: label, Path: p}, nil
}

// EffectiveDirs returns the normalized list of mounted directories from Dirs and/or legacy RootDir.
func (c Config) EffectiveDirs() []DirMount {
	var out []DirMount
	seenPath := make(map[string]bool)

	add := func(label, rawPath string) {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			return
		}
		cleanP := filepath.Clean(p)
		if seenPath[cleanP] {
			return
		}
		seenPath[cleanP] = true
		l := strings.TrimSpace(label)
		if l == "" {
			l = filepath.Base(cleanP)
		}
		out = append(out, DirMount{Label: l, Path: cleanP})
	}

	if len(c.Dirs) > 0 {
		for _, d := range c.Dirs {
			add(d.Label, d.Path)
		}
		if strings.TrimSpace(c.RootDir) != "" {
			add(c.Label, c.RootDir)
		}
		return out
	}
	if strings.TrimSpace(c.RootDir) != "" {
		add(c.Label, c.RootDir)
	}
	return out
}

// Validate checks every policy invariant and ensures audit_log_path is outside all mounted directories.
func (c Config) Validate() error {
	if c.Version != ConfigSchemaVersion {
		return fmt.Errorf("unsupported config version %d", c.Version)
	}
	mounts := c.EffectiveDirs()
	if len(mounts) == 0 {
		return errors.New("root_dir or dirs is required; run 'lma files setup' or pass --dir <absolute-path> (current working directory is never exposed implicitly)")
	}

	seenLabels := make(map[string]bool, len(mounts))
	canonRoots := make([]string, 0, len(mounts))
	for _, m := range mounts {
		if err := ValidateMountLabel(m.Label); err != nil {
			return err
		}
		lk := strings.ToLower(m.Label)
		if seenLabels[lk] {
			return fmt.Errorf("duplicate directory label %q", m.Label)
		}
		seenLabels[lk] = true

		if !filepath.IsAbs(m.Path) {
			return fmt.Errorf("directory %q must be an absolute path: %q", m.Label, m.Path)
		}
		info, err := os.Stat(m.Path)
		if err != nil {
			return fmt.Errorf("directory %q inaccessible: %w", m.Label, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("directory %q is not a directory: %q", m.Label, m.Path)
		}
		canonRoot, err := filepath.EvalSymlinks(m.Path)
		if err != nil {
			return fmt.Errorf("resolve directory %q symlinks: %w", m.Label, err)
		}
		canonRoots = append(canonRoots, canonRoot)
	}

	if c.MaxTotalBytes <= 0 {
		return errors.New("max_total_bytes must be positive")
	}
	if c.MaxFileBytes <= 0 || c.MaxFileBytes > c.MaxTotalBytes {
		return errors.New("max_file_bytes must be positive and <= max_total_bytes")
	}
	if c.MaxFileCount <= 0 {
		return errors.New("max_file_count must be positive")
	}
	if len(c.AllowedTypes) == 0 {
		return errors.New("allowed_types must contain at least one MIME type")
	}

	switch strings.ToLower(strings.TrimSpace(c.ExecuteMode)) {
	case "none", "docker", "kubernetes":
	default:
		return fmt.Errorf("invalid execute_mode %q (must be none, docker, or kubernetes)", c.ExecuteMode)
	}

	if strings.TrimSpace(c.AuditLogPath) != "" {
		absAudit, err := filepath.Abs(c.AuditLogPath)
		if err != nil {
			return fmt.Errorf("invalid audit_log_path: %w", err)
		}
		// Resolve parent dir symlinks if parent exists.
		parent := filepath.Dir(absAudit)
		if resolvedParent, rerr := filepath.EvalSymlinks(parent); rerr == nil {
			absAudit = filepath.Join(resolvedParent, filepath.Base(absAudit))
		}
		for _, canonRoot := range canonRoots {
			rel, rerr := filepath.Rel(canonRoot, absAudit)
			if rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return errors.New("audit_log_path must be strictly outside all exposed directories to prevent remote tampering")
			}
		}
	}

	return nil
}

// SaveConfig atomically writes files.yaml with user-only permissions (0600).
func SaveConfig(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".files-yaml-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

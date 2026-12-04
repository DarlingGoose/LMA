package datastore

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const ConfigVersion = 1

type EncryptionConfig struct {
	Enabled bool   `yaml:"enabled" json:"enabled"`
	KeyFile string `yaml:"key_file,omitempty" json:"key_file,omitempty"`
}

// Config is stored in ~/.config/lma/data.yaml (or --config).
// It never stores LMA bearer tokens or server credentials.
type Config struct {
	Version    int              `yaml:"version" json:"version"`
	StorageDir string           `yaml:"storage_dir" json:"storage_dir"`
	Encryption EncryptionConfig `yaml:"encryption,omitempty" json:"encryption,omitempty"`
	BackupDir  string           `yaml:"backup_dir,omitempty" json:"backup_dir,omitempty"`
}

func DefaultConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lma", "data.yaml"), nil
}

func DefaultStorageDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lma", "data"), nil
}

func (c Config) Validate() error {
	if c.Version != ConfigVersion {
		return fmt.Errorf("unsupported data config version %d (expected %d)", c.Version, ConfigVersion)
	}
	if strings.TrimSpace(c.StorageDir) == "" {
		return errors.New("storage_dir is required")
	}
	if !filepath.IsAbs(c.StorageDir) {
		return errors.New("storage_dir must be an absolute path")
	}
	if c.BackupDir != "" && !filepath.IsAbs(c.BackupDir) {
		return errors.New("backup_dir must be an absolute path")
	}
	if c.Encryption.Enabled && c.Encryption.KeyFile != "" && !filepath.IsAbs(c.Encryption.KeyFile) {
		return errors.New("encryption.key_file must be an absolute path")
	}
	return nil
}

func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse data config %s: %w", path, err)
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
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// GenerateKeyFile creates a random 32-byte encryption key saved as hex with
// user-only (0600) permissions. Losing this key makes encrypted local data
// unrecoverable.
func GenerateKeyFile(path string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("key_file must be an absolute path")
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(hex.EncodeToString(key)+"\n"), 0600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	return key, nil
}

// LoadKeyFromConfig loads the 32-byte encryption key from LMA_DATA_ENCRYPTION_KEY
// or encryption.key_file when encryption is enabled.
func LoadKeyFromConfig(cfg Config) ([]byte, error) {
	if !cfg.Encryption.Enabled {
		return nil, nil
	}
	if env := strings.TrimSpace(os.Getenv("LMA_DATA_ENCRYPTION_KEY")); env != "" {
		return decodeKeyMaterial(env)
	}
	if cfg.Encryption.KeyFile == "" {
		return nil, errors.New("encryption is enabled but neither encryption.key_file nor LMA_DATA_ENCRYPTION_KEY is set")
	}
	info, err := os.Stat(cfg.Encryption.KeyFile)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("encryption key file %s must have user-only permissions (0600)", cfg.Encryption.KeyFile)
	}
	raw, err := os.ReadFile(cfg.Encryption.KeyFile)
	if err != nil {
		return nil, err
	}
	return decodeKeyMaterial(strings.TrimSpace(string(raw)))
}

func decodeKeyMaterial(s string) ([]byte, error) {
	if b, err := hex.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if len(s) == 32 {
		return []byte(s), nil
	}
	return nil, errors.New("encryption key must be 32 raw bytes or 64 hex characters")
}

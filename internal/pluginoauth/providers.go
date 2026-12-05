package pluginoauth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var reProviderID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ProviderTemplate describes a well-known OAuth2 provider's default endpoints
// and vendor-specific query parameters (such as Google's access_type=offline).
type ProviderTemplate struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	AuthURL         string            `json:"auth_url"`
	TokenURL        string            `json:"token_url"`
	DefaultScopes   []string          `json:"default_scopes,omitempty"`
	ExtraAuthParams map[string]string `json:"extra_auth_params,omitempty"`
	DocsHint        string            `json:"docs_hint,omitempty"`
}

// BuiltinProviderTemplates returns curated OAuth2 provider templates that
// admins can configure in one step without hunting for endpoints or quirks.
func BuiltinProviderTemplates() []ProviderTemplate {
	return []ProviderTemplate{
		{
			ID:            "google",
			Name:          "Google (Gmail / Calendar / Drive)",
			AuthURL:       "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:      "https://oauth2.googleapis.com/token",
			DefaultScopes: []string{"https://www.googleapis.com/auth/gmail.readonly"},
			ExtraAuthParams: map[string]string{
				"access_type": "offline",
				"prompt":      "consent",
			},
			DocsHint: "Create an OAuth 2.0 Web Application Client in Google Cloud Console and add the callback URL below.",
		},
		{
			ID:            "github",
			Name:          "GitHub",
			AuthURL:       "https://github.com/login/oauth/authorize",
			TokenURL:      "https://github.com/login/oauth/access_token",
			DefaultScopes: []string{"read:user", "repo"},
			DocsHint:      "Create a GitHub OAuth App in Settings → Developer settings → OAuth Apps.",
		},
		{
			ID:            "microsoft",
			Name:          "Microsoft 365 / Entra ID",
			AuthURL:       "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
			TokenURL:      "https://login.microsoftonline.com/common/oauth2/v2.0/token",
			DefaultScopes: []string{"offline_access", "User.Read", "Mail.Read"},
			ExtraAuthParams: map[string]string{
				"prompt": "consent",
			},
			DocsHint: "Register an app in Microsoft Entra ID (Azure Portal) with Web redirect URI.",
		},
		{
			ID:            "linear",
			Name:          "Linear",
			AuthURL:       "https://linear.app/oauth/authorize",
			TokenURL:      "https://api.linear.app/oauth/token",
			DefaultScopes: []string{"read"},
			DocsHint:      "Create an OAuth2 application in Linear Settings → API → Applications.",
		},
		{
			ID:            "notion",
			Name:          "Notion",
			AuthURL:       "https://api.notion.com/v1/oauth/authorize",
			TokenURL:      "https://api.notion.com/v1/oauth/token",
			DefaultScopes: []string{},
			ExtraAuthParams: map[string]string{
				"owner": "user",
			},
			DocsHint: "Create a Public Integration in Notion Developers and add the callback URL.",
		},
		{
			ID:            "slack",
			Name:          "Slack",
			AuthURL:       "https://slack.com/oauth/v2/authorize",
			TokenURL:      "https://slack.com/api/oauth.v2.access",
			DefaultScopes: []string{"channels:read", "search:read"},
			DocsHint:      "Create a Slack App at api.slack.com/apps and add the callback URL under OAuth & Permissions.",
		},
		{
			ID:            "apple",
			Name:          "Apple",
			AuthURL:       "https://appleid.apple.com/auth/authorize",
			TokenURL:      "https://appleid.apple.com/auth/token",
			DefaultScopes: []string{"name", "email"},
			DocsHint:      "Configure a Services ID in Apple Developer Portal with Sign in with Apple.",
		},
	}
}

// ProviderConfig is an admin-configured OAuth2 client credential stored in MySQL
// with its client_secret encrypted at rest (AES-256-GCM).
type ProviderConfig struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	AuthURL         string            `json:"auth_url"`
	TokenURL        string            `json:"token_url"`
	ClientID        string            `json:"client_id"`
	ClientSecret    string            `json:"-"` // never serialized to JSON responses
	DefaultScopes   []string          `json:"default_scopes,omitempty"`
	ExtraAuthParams map[string]string `json:"extra_auth_params,omitempty"`
	Enabled         bool              `json:"enabled"`
	HasClientSecret bool              `json:"has_client_secret"`
	UpdatedBy       string            `json:"updated_by,omitempty"`
	UpdatedAt       time.Time         `json:"updated_at,omitempty"`
}

// ProviderPublicInfo is the safe, non-secret readiness summary visible to all
// signed-in users so the UI can show whether a plugin's required provider is ready.
type ProviderPublicInfo struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Configured    bool     `json:"configured"`
	Enabled       bool     `json:"enabled"`
	DefaultScopes []string `json:"default_scopes,omitempty"`
}

// DeriveProviderKey derives a 32-byte AES-256-GCM key for encrypting admin
// OAuth provider client secrets at rest.
func DeriveProviderKey(secret string) []byte {
	sum := sha256.Sum256([]byte("lma-admin-oauth-provider-v1:" + secret))
	return sum[:]
}

// ProviderStore manages admin-configured OAuth2 providers in MySQL (or memory in tests).
type ProviderStore struct {
	DB            *sql.DB
	EncryptionKey []byte

	mu  sync.RWMutex
	mem map[string]ProviderConfig
}

const providerEncMagic = "LMAPROV1"

func (s *ProviderStore) encryptSecret(plain string) ([]byte, error) {
	if strings.TrimSpace(plain) == "" {
		return nil, nil
	}
	if len(s.EncryptionKey) != 32 {
		return nil, errors.New("oauth provider encryption key not configured")
	}
	block, err := aes.NewCipher(s.EncryptionKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, []byte(plain), nil)
	out := make([]byte, 0, len(providerEncMagic)+len(nonce)+len(ct))
	out = append(out, []byte(providerEncMagic)...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

func (s *ProviderStore) decryptSecret(enc []byte) (string, error) {
	if len(enc) == 0 {
		return "", nil
	}
	if len(s.EncryptionKey) != 32 {
		return "", errors.New("oauth provider encryption key not configured")
	}
	if len(enc) < len(providerEncMagic) || string(enc[:len(providerEncMagic)]) != providerEncMagic {
		return "", errors.New("corrupted encrypted provider secret")
	}
	block, err := aes.NewCipher(s.EncryptionKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	rest := enc[len(providerEncMagic):]
	if len(rest) < gcm.NonceSize() {
		return "", errors.New("corrupted encrypted provider secret")
	}
	plain, err := gcm.Open(nil, rest[:gcm.NonceSize()], rest[gcm.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *ProviderStore) Upsert(ctx context.Context, cfg ProviderConfig) (ProviderConfig, error) {
	cfg.ID = strings.ToLower(strings.TrimSpace(cfg.ID))
	if !reProviderID.MatchString(cfg.ID) {
		return ProviderConfig{}, fmt.Errorf("invalid provider id %q", cfg.ID)
	}
	cfg.Name = strings.TrimSpace(cfg.Name)
	if cfg.Name == "" {
		cfg.Name = cfg.ID
	}
	cfg.AuthURL = strings.TrimSpace(cfg.AuthURL)
	cfg.TokenURL = strings.TrimSpace(cfg.TokenURL)
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	if cfg.AuthURL == "" || cfg.TokenURL == "" || cfg.ClientID == "" {
		return ProviderConfig{}, errors.New("auth_url, token_url, and client_id are required")
	}
	cfg.UpdatedAt = time.Now().UTC()

	// Preserve existing client_secret if omitted on update.
	if strings.TrimSpace(cfg.ClientSecret) == "" {
		if existing, err := s.Get(ctx, cfg.ID); err == nil {
			cfg.ClientSecret = existing.ClientSecret
		}
	}
	cfg.HasClientSecret = strings.TrimSpace(cfg.ClientSecret) != ""

	if s.DB == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.mem == nil {
			s.mem = make(map[string]ProviderConfig)
		}
		s.mem[cfg.ID] = cfg
		return cfg, nil
	}

	encSecret, err := s.encryptSecret(cfg.ClientSecret)
	if err != nil {
		return ProviderConfig{}, err
	}
	scopesJSON, _ := json.Marshal(cfg.DefaultScopes)
	extraJSON, _ := json.Marshal(cfg.ExtraAuthParams)
	enabledInt := 0
	if cfg.Enabled {
		enabledInt = 1
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO lma_oauth_providers
		(id, name, auth_url, token_url, client_id, client_secret_enc, default_scopes_json, extra_auth_params_json, enabled, updated_by, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE
			name=VALUES(name),
			auth_url=VALUES(auth_url),
			token_url=VALUES(token_url),
			client_id=VALUES(client_id),
			client_secret_enc=VALUES(client_secret_enc),
			default_scopes_json=VALUES(default_scopes_json),
			extra_auth_params_json=VALUES(extra_auth_params_json),
			enabled=VALUES(enabled),
			updated_by=VALUES(updated_by),
			updated_at=VALUES(updated_at)`,
		cfg.ID, cfg.Name, cfg.AuthURL, cfg.TokenURL, cfg.ClientID, encSecret,
		string(scopesJSON), string(extraJSON), enabledInt, cfg.UpdatedBy, cfg.UpdatedAt,
	)
	if err != nil {
		return ProviderConfig{}, err
	}
	return cfg, nil
}

func (s *ProviderStore) Get(ctx context.Context, id string) (ProviderConfig, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return ProviderConfig{}, sql.ErrNoRows
	}
	if s.DB == nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		c, ok := s.mem[id]
		if !ok {
			return ProviderConfig{}, sql.ErrNoRows
		}
		return c, nil
	}
	var c ProviderConfig
	var encSecret []byte
	var scopesJSON, extraJSON sql.NullString
	var enabledInt int
	err := s.DB.QueryRowContext(ctx, `SELECT id, name, auth_url, token_url, client_id, client_secret_enc,
		default_scopes_json, extra_auth_params_json, enabled, updated_by, updated_at
		FROM lma_oauth_providers WHERE id=?`, id,
	).Scan(&c.ID, &c.Name, &c.AuthURL, &c.TokenURL, &c.ClientID, &encSecret, &scopesJSON, &extraJSON, &enabledInt, &c.UpdatedBy, &c.UpdatedAt)
	if err != nil {
		return ProviderConfig{}, err
	}
	c.Enabled = enabledInt != 0
	if len(encSecret) > 0 {
		sec, derr := s.decryptSecret(encSecret)
		if derr != nil {
			return ProviderConfig{}, derr
		}
		c.ClientSecret = sec
		c.HasClientSecret = sec != ""
	}
	if scopesJSON.Valid && scopesJSON.String != "" {
		_ = json.Unmarshal([]byte(scopesJSON.String), &c.DefaultScopes)
	}
	if extraJSON.Valid && extraJSON.String != "" {
		_ = json.Unmarshal([]byte(extraJSON.String), &c.ExtraAuthParams)
	}
	return c, nil
}

func (s *ProviderStore) List(ctx context.Context) ([]ProviderConfig, error) {
	if s.DB == nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		out := make([]ProviderConfig, 0, len(s.mem))
		for _, c := range s.mem {
			out = append(out, c)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return out, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, auth_url, token_url, client_id, client_secret_enc,
		default_scopes_json, extra_auth_params_json, enabled, updated_by, updated_at
		FROM lma_oauth_providers ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProviderConfig
	for rows.Next() {
		var c ProviderConfig
		var encSecret []byte
		var scopesJSON, extraJSON sql.NullString
		var enabledInt int
		if err := rows.Scan(&c.ID, &c.Name, &c.AuthURL, &c.TokenURL, &c.ClientID, &encSecret, &scopesJSON, &extraJSON, &enabledInt, &c.UpdatedBy, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.Enabled = enabledInt != 0
		c.HasClientSecret = len(encSecret) > 0
		if scopesJSON.Valid && scopesJSON.String != "" {
			_ = json.Unmarshal([]byte(scopesJSON.String), &c.DefaultScopes)
		}
		if extraJSON.Valid && extraJSON.String != "" {
			_ = json.Unmarshal([]byte(extraJSON.String), &c.ExtraAuthParams)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *ProviderStore) Delete(ctx context.Context, id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if s.DB == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.mem[id]; !ok {
			return sql.ErrNoRows
		}
		delete(s.mem, id)
		return nil
	}
	res, err := s.DB.ExecContext(ctx, `DELETE FROM lma_oauth_providers WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

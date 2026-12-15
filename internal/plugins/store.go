package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

const (
	TrustOfficial  = "official"
	TrustVerified  = "verified"
	TrustCommunity = "community"
)

var (
	ErrStoreNotFound      = errors.New("plugin not found in store")
	ErrSecretInManifest   = errors.New("plugin manifest appears to contain a real secret or API token; replace with a placeholder like REPLACE_WITH_YOUR_TOKEN before publishing")
	reStoreSlug           = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}[a-z0-9]$`)
	reTag                 = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)
	reLikelySecretPattern = regexp.MustCompile(`^(ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,})$`)
)

type StorePlugin struct {
	ID                string                  `json:"id"`
	Slug              string                  `json:"slug"`
	PluginID          string                  `json:"plugin_id,omitempty"`
	Name              string                  `json:"name"`
	Description       string                  `json:"description"`
	Summary           string                  `json:"summary,omitempty"`
	PreviewURL        string                  `json:"preview_url,omitempty"`
	Widgets           []StoreWidgetPreview    `json:"widgets,omitempty"`
	Kind              string                  `json:"kind"` // mcp | command
	Tags              []string                `json:"tags"`
	Capabilities      []string                `json:"capabilities,omitempty"`
	YAMLManifest      string                  `json:"yaml_manifest,omitempty"`
	WidgetPackages    map[string]string       `json:"widget_packages,omitempty"`
	DependencyBundles []StoreDependencyBundle `json:"dependency_bundles,omitempty"`
	ManifestSHA256    string                  `json:"manifest_sha256"`
	AuthorUserID      string                  `json:"author_user_id"`
	AuthorUsername    string                  `json:"author_username"`
	TrustTier         string                  `json:"trust_tier"` // official | verified | community
	InstallCount      int                     `json:"install_count"`
	CreatedAt         time.Time               `json:"created_at"`
	UpdatedAt         time.Time               `json:"updated_at"`
}

type StoreDependencyBundle struct {
	YAMLManifest   string            `json:"yaml_manifest"`
	ManifestSHA256 string            `json:"manifest_sha256"`
	WidgetPackages map[string]string `json:"widget_packages,omitempty"`
}

// ValidateStoreDependencyBundles proves that a published graph is complete and
// each pinned manifest and view asset is valid before it reaches an installer.
func ValidateStoreDependencyBundles(root Plugin, rootManifest string, bundles []StoreDependencyBundle) error {
	if len(bundles) > 16 || (len(bundles) > 0 && root.ComponentContractVersion != 1) {
		return errors.New("dependency bundles require a versioned root and at most 16 entries")
	}
	candidates := make([]PackageCandidate, 0, len(bundles))
	seen := map[string]bool{root.ID: true}
	totalBytes := 0
	for _, item := range bundles {
		totalBytes += len(item.YAMLManifest)
		for key, value := range item.WidgetPackages {
			totalBytes += len(key) + len(value)
		}
		if totalBytes > 3<<20 {
			return errors.New("dependency bundle payload exceeds 3 MiB")
		}
		if len(item.YAMLManifest) > 256<<10 || item.ManifestSHA256 != ManifestSHA256(item.YAMLManifest) {
			return errors.New("dependency manifest digest or size is invalid")
		}
		p, err := ParseYAML(item.YAMLManifest)
		if err != nil {
			return err
		}
		if seen[p.ID] || p.ComponentContractVersion != 1 {
			return errors.New("duplicate or unversioned dependency")
		}
		seen[p.ID] = true
		if err := CheckNoEmbeddedSecrets(p); err != nil {
			return err
		}
		if _, err := ValidateWidgetPackageAssets(p, item.WidgetPackages); err != nil {
			return err
		}
		candidates = append(candidates, PackageCandidate{Plugin: p, Manifest: []byte(item.YAMLManifest), ManifestSHA256: item.ManifestSHA256})
	}
	if root.ComponentContractVersion == 1 {
		_, err := ResolveComponentLock(PackageCandidate{Plugin: root, Manifest: []byte(rootManifest), ManifestSHA256: ManifestSHA256(rootManifest)}, candidates)
		return err
	}
	return nil
}

type StoreListFilter struct {
	Query      string
	Tag        string
	Capability string
	Kind       string
	Trust      string
	Sort       string // popular | new
	Limit      int
}

// PluginCapabilities is a compact, derived index of callable and visual features.
// It is intentionally computed from the validated manifest instead of trusting
// publisher-supplied labels.
func PluginCapabilities(p Plugin) []string {
	set := map[string]bool{}
	if len(p.Tools) > 0 {
		set["tools"] = true
	}
	if len(p.Components) > 0 {
		set["components"] = true
	}
	for _, widget := range p.Widgets {
		set["widgets"] = true
		if len(widget.Sources) > 0 {
			set["sources"] = true
		}
		if len(widget.Actions) > 0 {
			set["actions"] = true
		}
		if widget.View != nil {
			set["custom-view"] = true
		}
	}
	if p.ComponentContractVersion == 1 {
		set["versioned-package"] = true
	}
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

type Store struct {
	DB *sql.DB
}

func MigrateStore(ctx context.Context, db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS lma_plugin_store (
			id CHAR(36) PRIMARY KEY,
			slug VARCHAR(128) NOT NULL UNIQUE,
			name VARCHAR(255) NOT NULL,
			description TEXT NOT NULL,
			kind VARCHAR(32) NOT NULL,
			tags_json TEXT NOT NULL,
			yaml_manifest MEDIUMTEXT NOT NULL,
			manifest_sha256 CHAR(64) NOT NULL,
			author_user_id CHAR(36) NOT NULL,
			author_username VARCHAR(255) NOT NULL,
			trust_tier VARCHAR(32) NOT NULL DEFAULT 'community',
			install_count INT NOT NULL DEFAULT 0,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			INDEX idx_plugin_popular (install_count, created_at),
			INDEX idx_plugin_new (created_at),
			INDEX idx_plugin_kind (kind),
			INDEX idx_plugin_author (author_user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_plugin_installs (
			plugin_id CHAR(36) NOT NULL,
			user_id CHAR(36) NOT NULL,
			installed_at DATETIME(6) NOT NULL,
			PRIMARY KEY (plugin_id, user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_plugin_store_previews (
			plugin_id CHAR(36) PRIMARY KEY,
			summary VARCHAR(240) NOT NULL DEFAULT '',
			image_mime VARCHAR(32) NOT NULL DEFAULT '',
			image_data MEDIUMBLOB,
			widget_fixtures_json TEXT NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_plugin_store_packages (
			plugin_id CHAR(36) NOT NULL,
			asset_key VARCHAR(255) NOT NULL,
			content MEDIUMBLOB NOT NULL,
			PRIMARY KEY (plugin_id, asset_key)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_plugin_store_dependencies (
			plugin_id CHAR(36) NOT NULL,
			dependency_id VARCHAR(128) NOT NULL,
			manifest MEDIUMTEXT NOT NULL,
			manifest_sha256 CHAR(64) NOT NULL,
			widget_packages_json MEDIUMTEXT NOT NULL,
			PRIMARY KEY (plugin_id, dependency_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate plugin store: %w", err)
		}
	}
	if err := MigrateSkills(ctx, db); err != nil {
		return err
	}
	return nil
}

// ParseYAML parses and validates a plugin YAML string.
func ParseYAML(raw string) (Plugin, error) {
	dec := yaml.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.KnownFields(true)
	var p Plugin
	if err := dec.Decode(&p); err != nil {
		return Plugin{}, fmt.Errorf("invalid plugin yaml: %w", err)
	}
	if p.Version == 0 {
		p.Version = SchemaVersion
	}
	if err := p.Validate(); err != nil {
		return Plugin{}, err
	}
	return p, nil
}

// CheckNoEmbeddedSecrets rejects manifests that appear to contain real tokens/keys.
func CheckNoEmbeddedSecrets(p Plugin) error {
	checkEnv := func(env map[string]string) error {
		for _, v := range env {
			trimmed := strings.TrimSpace(v)
			if trimmed == "" {
				continue
			}
			if reLikelySecretPattern.MatchString(trimmed) {
				return ErrSecretInManifest
			}
		}
		return nil
	}
	if err := checkEnv(p.Env); err != nil {
		return err
	}
	if err := checkEnv(p.Headers); err != nil {
		return err
	}
	for _, t := range p.Tools {
		if err := checkEnv(t.Env); err != nil {
			return err
		}
	}
	return nil
}

func NormalizeTags(raw []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, t := range raw {
		clean := strings.ToLower(strings.TrimSpace(t))
		clean = strings.ReplaceAll(clean, "_", "-")
		clean = strings.ReplaceAll(clean, " ", "-")
		if !reTag.MatchString(clean) || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
		if len(out) >= 8 {
			break
		}
	}
	sort.Strings(out)
	return out
}

func ManifestSHA256(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func ValidateStoreSlug(slug string) error {
	s := strings.ToLower(strings.TrimSpace(slug))
	if !reStoreSlug.MatchString(s) {
		return fmt.Errorf("slug %q must be 3-64 lowercase letters, digits, or hyphens", slug)
	}
	return nil
}

// SeedOfficialPresets idempotently populates the store with LMA's official starter presets.
func (s Store) SeedOfficialPresets(ctx context.Context) error {
	if s.DB == nil {
		return nil
	}
	presetTags := map[string][]string{
		"sysinfo":             {"system", "monitoring", "readonly", "command"},
		"ollama-catalog":      {"ollama", "models", "catalog", "search", "readonly", "command"},
		"gpu-monitor":         {"gpu", "nvidia", "hardware", "monitoring", "readonly", "command"},
		"amd-gpu-monitor":     {"gpu", "amd", "rocm", "hardware", "monitoring", "readonly", "command"},
		"marp-slides":         {"slides", "powerpoint", "pptx", "pdf", "marp", "presentations", "command"},
		"neofetch":            {"system", "hardware", "info", "readonly", "command"},
		"shell-sandbox":       {"shell", "bash", "docker", "sandbox", "command"},
		"host-shell":          {"shell", "host", "dangerous", "local", "ops", "command"},
		"kubectl-cli":         {"kubernetes", "k8s", "homelab", "ops", "cli", "command"},
		"kubectl-readonly":    {"kubernetes", "k8s", "homelab", "monitoring", "readonly", "command"},
		"docker-readonly":     {"docker", "homelab", "monitoring", "readonly", "command"},
		"network-diag":        {"network", "homelab", "readonly", "command"},
		"git-readonly":        {"git", "dev", "readonly", "command"},
		"context7":            {"docs", "dev", "readonly", "mcp"},
		"sequential-thinking": {"reasoning", "productivity", "mcp"},
		"fetch-mcp":           {"web", "research", "readonly", "mcp"},
		"playwright":          {"browser", "web", "automation", "mcp"},
		"github":              {"git", "github", "dev", "mcp"},
		"postgres-readonly":   {"database", "sql", "dev", "readonly", "mcp"},
		"sqlite-mcp":          {"database", "sql", "dev", "mcp"},
	}
	for _, p := range BuiltinPresets() {
		rawBytes, err := yaml.Marshal(p)
		if err != nil {
			continue
		}
		rawYAML := string(rawBytes)
		tags := NormalizeTags(presetTags[p.ID])
		tagsJSON, _ := json.Marshal(tags)
		now := time.Now().UTC()
		_, _ = s.DB.ExecContext(ctx, `
			INSERT IGNORE INTO lma_plugin_store
				(id, slug, name, description, kind, tags_json, yaml_manifest, manifest_sha256, author_user_id, author_username, trust_tier, install_count, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
		`, uuid.NewString(), strings.ToLower(p.ID), p.DisplayName(), p.Description, p.Kind, string(tagsJSON), rawYAML, ManifestSHA256(rawYAML), "lma-official", "lma-official", TrustOfficial, now, now)
	}
	return nil
}

func (s Store) Publish(ctx context.Context, slug, name, description string, tags []string, rawYAML, authorID, authorUsername, trustTier string) (StorePlugin, error) {
	if s.DB == nil {
		return StorePlugin{}, errors.New("plugin store database unavailable")
	}
	slug = strings.ToLower(strings.TrimSpace(slug))
	if err := ValidateStoreSlug(slug); err != nil {
		return StorePlugin{}, err
	}
	p, err := ParseYAML(rawYAML)
	if err != nil {
		return StorePlugin{}, err
	}
	if err := CheckNoEmbeddedSecrets(p); err != nil {
		return StorePlugin{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = p.DisplayName()
	}
	description = strings.TrimSpace(description)
	if description == "" {
		description = p.Description
	}
	if description == "" {
		return StorePlugin{}, errors.New("description is required")
	}
	normTags := NormalizeTags(append(tags, strings.ToLower(p.Kind)))
	tagsJSON, _ := json.Marshal(normTags)
	digest := ManifestSHA256(rawYAML)
	now := time.Now().UTC()

	switch trustTier {
	case TrustOfficial, TrustVerified, TrustCommunity:
	default:
		trustTier = TrustCommunity
	}

	// Check if slug already exists: only the original author or official/verified updater may overwrite.
	var existingID, existingAuthor string
	err = s.DB.QueryRowContext(ctx, `SELECT id, author_user_id FROM lma_plugin_store WHERE slug = ?`, slug).Scan(&existingID, &existingAuthor)
	if err == nil {
		if existingAuthor != authorID && trustTier == TrustCommunity {
			return StorePlugin{}, errors.New("a plugin with this slug already exists and belongs to another author")
		}
		_, err = s.DB.ExecContext(ctx, `
			UPDATE lma_plugin_store
			SET name=?, description=?, kind=?, tags_json=?, yaml_manifest=?, manifest_sha256=?, trust_tier=?, updated_at=?
			WHERE id=?
		`, name, description, p.Kind, string(tagsJSON), rawYAML, digest, trustTier, now, existingID)
		if err != nil {
			return StorePlugin{}, err
		}
		return s.GetBySlug(ctx, slug)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return StorePlugin{}, err
	}

	id := uuid.NewString()
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO lma_plugin_store
			(id, slug, name, description, kind, tags_json, yaml_manifest, manifest_sha256, author_user_id, author_username, trust_tier, install_count, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
	`, id, slug, name, description, p.Kind, string(tagsJSON), rawYAML, digest, authorID, authorUsername, trustTier, now, now)
	if err != nil {
		return StorePlugin{}, err
	}
	return s.GetBySlug(ctx, slug)
}

func (s Store) GetBySlug(ctx context.Context, slug string) (StorePlugin, error) {
	if s.DB == nil {
		return StorePlugin{}, ErrStoreNotFound
	}
	var out StorePlugin
	var tagsJSON string
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, slug, name, description, kind, tags_json, yaml_manifest, manifest_sha256, author_user_id, author_username, trust_tier, install_count, created_at, updated_at
		FROM lma_plugin_store
		WHERE slug = ?
	`, strings.ToLower(strings.TrimSpace(slug))).Scan(
		&out.ID, &out.Slug, &out.Name, &out.Description, &out.Kind, &tagsJSON,
		&out.YAMLManifest, &out.ManifestSHA256, &out.AuthorUserID, &out.AuthorUsername,
		&out.TrustTier, &out.InstallCount, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return StorePlugin{}, ErrStoreNotFound
	}
	if err != nil {
		return StorePlugin{}, err
	}
	_ = json.Unmarshal([]byte(tagsJSON), &out.Tags)
	if out.Tags == nil {
		out.Tags = []string{}
	}
	if parsed, err := ParseYAML(out.YAMLManifest); err == nil {
		out.Capabilities = PluginCapabilities(parsed)
	}
	if err := s.attachPreview(ctx, &out); err != nil {
		return StorePlugin{}, err
	}
	if err := s.attachWidgetPackages(ctx, &out); err != nil {
		return StorePlugin{}, err
	}
	if err := s.attachDependencyBundles(ctx, &out); err != nil {
		return StorePlugin{}, err
	}
	return out, nil
}

func (s Store) attachDependencyBundles(ctx context.Context, out *StorePlugin) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT manifest, manifest_sha256, widget_packages_json FROM lma_plugin_store_dependencies WHERE plugin_id = ? ORDER BY dependency_id`, out.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item StoreDependencyBundle
		var packages string
		if err := rows.Scan(&item.YAMLManifest, &item.ManifestSHA256, &packages); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(packages), &item.WidgetPackages); err != nil {
			return err
		}
		out.DependencyBundles = append(out.DependencyBundles, item)
	}
	return rows.Err()
}

func (s Store) SaveDependencyBundles(ctx context.Context, pluginID string, bundles []StoreDependencyBundle) error {
	if len(bundles) > 16 {
		return errors.New("too many dependency bundles")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM lma_plugin_store_dependencies WHERE plugin_id = ?`, pluginID); err != nil {
		return err
	}
	for _, item := range bundles {
		p, err := ParseYAML(item.YAMLManifest)
		if err != nil {
			return err
		}
		packages, err := json.Marshal(item.WidgetPackages)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO lma_plugin_store_dependencies (plugin_id, dependency_id, manifest, manifest_sha256, widget_packages_json) VALUES (?, ?, ?, ?, ?)`, pluginID, p.ID, item.YAMLManifest, item.ManifestSHA256, string(packages)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s Store) attachWidgetPackages(ctx context.Context, out *StorePlugin) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT asset_key, content FROM lma_plugin_store_packages WHERE plugin_id = ?`, out.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var content []byte
		if err := rows.Scan(&key, &content); err != nil {
			return err
		}
		if out.WidgetPackages == nil {
			out.WidgetPackages = make(map[string]string)
		}
		out.WidgetPackages[key] = base64.StdEncoding.EncodeToString(content)
	}
	return rows.Err()
}

func (s Store) SaveWidgetPackages(ctx context.Context, pluginID string, assets map[string][]byte) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM lma_plugin_store_packages WHERE plugin_id = ?`, pluginID); err != nil {
		return err
	}
	for key, data := range assets {
		if _, err := tx.ExecContext(ctx, `INSERT INTO lma_plugin_store_packages (plugin_id, asset_key, content) VALUES (?, ?, ?)`, pluginID, key, data); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s Store) List(ctx context.Context, f StoreListFilter) ([]StorePlugin, []TagCount, error) {
	if s.DB == nil {
		return nil, nil, nil
	}
	orderBy := "install_count DESC, created_at DESC"
	if strings.EqualFold(strings.TrimSpace(f.Sort), "new") {
		orderBy = "created_at DESC"
	}
	limit := f.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, slug, name, description, kind, tags_json, yaml_manifest, manifest_sha256, author_user_id, author_username, trust_tier, install_count, created_at, updated_at
		FROM lma_plugin_store
		ORDER BY `+orderBy+`
		LIMIT ?
	`, limit*2)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	needle := strings.ToLower(strings.TrimSpace(f.Query))
	wantTag := strings.ToLower(strings.TrimSpace(f.Tag))
	wantCapability := strings.ToLower(strings.TrimSpace(f.Capability))
	wantKind := strings.ToLower(strings.TrimSpace(f.Kind))
	wantTrust := strings.ToLower(strings.TrimSpace(f.Trust))

	tagCounts := make(map[string]int)
	var out []StorePlugin
	for rows.Next() {
		var p StorePlugin
		var tagsJSON string
		if err := rows.Scan(
			&p.ID, &p.Slug, &p.Name, &p.Description, &p.Kind, &tagsJSON, &p.YAMLManifest,
			&p.ManifestSHA256, &p.AuthorUserID, &p.AuthorUsername,
			&p.TrustTier, &p.InstallCount, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, nil, err
		}
		_ = json.Unmarshal([]byte(tagsJSON), &p.Tags)
		if p.Tags == nil {
			p.Tags = []string{}
		}
		if parsed, err := ParseYAML(p.YAMLManifest); err == nil {
			p.Capabilities = PluginCapabilities(parsed)
		}
		p.YAMLManifest = ""
		for _, t := range p.Tags {
			tagCounts[t]++
		}
		if wantKind != "" && !strings.EqualFold(p.Kind, wantKind) {
			continue
		}
		if wantTrust != "" && !strings.EqualFold(p.TrustTier, wantTrust) {
			continue
		}
		if wantCapability != "" {
			found := false
			for _, capability := range p.Capabilities {
				if capability == wantCapability {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if wantTag != "" {
			hasTag := false
			for _, t := range p.Tags {
				if strings.EqualFold(t, wantTag) {
					hasTag = true
					break
				}
			}
			if !hasTag {
				continue
			}
		}
		if needle != "" {
			hay := strings.ToLower(p.Slug + " " + p.Name + " " + p.Description + " " + p.AuthorUsername + " " + strings.Join(p.Tags, " ") + " " + strings.Join(p.Capabilities, " "))
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		out = append(out, p)
		if len(out) >= limit {
			break
		}
	}

	tags := make([]TagCount, 0, len(tagCounts))
	for t, c := range tagCounts {
		tags = append(tags, TagCount{Tag: t, Count: c})
	}
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Count != tags[j].Count {
			return tags[i].Count > tags[j].Count
		}
		return tags[i].Tag < tags[j].Tag
	})
	return out, tags, nil
}

// RecordInstall records a unique-user install and increments install_count once per user.
func (s Store) RecordInstall(ctx context.Context, slug, userID string) (StorePlugin, error) {
	p, err := s.GetBySlug(ctx, slug)
	if err != nil {
		return StorePlugin{}, err
	}
	if strings.TrimSpace(userID) == "" {
		return p, nil
	}
	res, err := s.DB.ExecContext(ctx, `
		INSERT IGNORE INTO lma_plugin_installs (plugin_id, user_id, installed_at)
		VALUES (?, ?, ?)
	`, p.ID, userID, time.Now().UTC())
	if err != nil {
		return StorePlugin{}, err
	}
	if affected, _ := res.RowsAffected(); affected > 0 {
		_, _ = s.DB.ExecContext(ctx, `UPDATE lma_plugin_store SET install_count = install_count + 1 WHERE id = ?`, p.ID)
		p.InstallCount++
	}
	return p, nil
}

func (s Store) Delete(ctx context.Context, slug, actorUserID string, isAdmin bool) error {
	p, err := s.GetBySlug(ctx, slug)
	if err != nil {
		return err
	}
	if !isAdmin && p.AuthorUserID != actorUserID {
		return errors.New("only the plugin author or an admin can delete this plugin")
	}
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM lma_plugin_installs WHERE plugin_id = ?`, p.ID)
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM lma_plugin_store_previews WHERE plugin_id = ?`, p.ID)
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM lma_plugin_store_packages WHERE plugin_id = ?`, p.ID)
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM lma_plugin_store_dependencies WHERE plugin_id = ?`, p.ID)
	_, err = s.DB.ExecContext(ctx, `DELETE FROM lma_plugin_store WHERE id = ?`, p.ID)
	return err
}

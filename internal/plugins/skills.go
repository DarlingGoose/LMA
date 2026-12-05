package plugins

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gopkg.in/yaml.v3"
)

var (
	ErrSkillNotFound = errors.New("skill not found")
	reSlugClean      = regexp.MustCompile(`[^a-z0-9-]+`)
)

// UserSkill represents an installed, custom-imported, or connector-synced
// skill available to a user in Chat.
type UserSkill struct {
	ID           string    `json:"id"`
	UserID       string    `json:"user_id"`
	Slug         string    `json:"slug"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Instructions string    `json:"instructions"`
	Source       string    `json:"source"` // store | custom | connector
	ConnectorID  string    `json:"connector_id,omitempty"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// SkillStore manages per-user skills in MySQL.
type SkillStore struct {
	DB *sql.DB
}

func MigrateSkills(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_user_skills (
		id CHAR(36) PRIMARY KEY,
		user_id CHAR(36) NOT NULL,
		slug VARCHAR(128) NOT NULL,
		name VARCHAR(255) NOT NULL,
		description TEXT NOT NULL,
		instructions MEDIUMTEXT NOT NULL,
		source VARCHAR(32) NOT NULL DEFAULT 'custom',
		connector_id VARCHAR(64) NOT NULL DEFAULT '',
		enabled BOOLEAN NOT NULL DEFAULT TRUE,
		created_at DATETIME(6) NOT NULL,
		updated_at DATETIME(6) NOT NULL,
		UNIQUE KEY uniq_user_skill_slug (user_id, slug, connector_id),
		INDEX idx_user_skills_user (user_id, enabled)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("migrate user skills: %w", err)
	}
	return nil
}

// NormalizeSkillSlug turns a skill name or filename into a safe slug.
func NormalizeSkillSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimSuffix(s, ".md")
	s = strings.TrimSuffix(s, ".yaml")
	s = strings.TrimSuffix(s, ".yml")
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, " ", "-")
	s = reSlugClean.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	if len(s) > 64 {
		s = strings.Trim(s[:64], "-")
	}
	return s
}

type skillFrontmatter struct {
	ID           string   `yaml:"id,omitempty"`
	Slug         string   `yaml:"slug,omitempty"`
	Name         string   `yaml:"name,omitempty"`
	Description  string   `yaml:"description,omitempty"`
	AllowedTools []string `yaml:"allowed_tools,omitempty"`
	AllowedDash  []string `yaml:"allowed-tools,omitempty"`
}

// ParseSkillMarkdown parses a standard SKILL.md document (YAML frontmatter
// delimited by --- plus Markdown body) into a validated kind: skill Plugin.
func ParseSkillMarkdown(raw string, fallbackID string) (Plugin, error) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return Plugin{}, errors.New("SKILL.md content is empty")
	}

	var fm skillFrontmatter
	body := trimmed
	if strings.HasPrefix(trimmed, "---\n") {
		rest := trimmed[4:]
		if endIdx := strings.Index(rest, "\n---"); endIdx >= 0 {
			fmRaw := rest[:endIdx]
			after := rest[endIdx+4:]
			if err := yaml.Unmarshal([]byte(fmRaw), &fm); err != nil {
				return Plugin{}, fmt.Errorf("invalid SKILL.md frontmatter: %w", err)
			}
			body = strings.TrimSpace(after)
		}
	}

	if body == "" {
		return Plugin{}, errors.New("SKILL.md body instructions cannot be empty")
	}

	name := strings.TrimSpace(fm.Name)
	if name == "" {
		// Fall back to first Markdown heading if present.
		for _, line := range strings.Split(body, "\n") {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "# ") {
				name = strings.TrimSpace(strings.TrimPrefix(l, "# "))
				break
			}
		}
	}
	slug := NormalizeSkillSlug(fm.Slug)
	if slug == "" {
		slug = NormalizeSkillSlug(fm.ID)
	}
	if slug == "" {
		slug = NormalizeSkillSlug(name)
	}
	if slug == "" {
		slug = NormalizeSkillSlug(fallbackID)
	}
	if slug == "" {
		return Plugin{}, errors.New("SKILL.md requires a name or slug")
	}
	if name == "" {
		name = slug
	}

	desc := strings.TrimSpace(fm.Description)
	if desc == "" {
		// Derive a concise description from the first non-heading paragraph line.
		for _, line := range strings.Split(body, "\n") {
			l := strings.TrimSpace(line)
			if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "```") {
				continue
			}
			desc = l
			if len(desc) > 180 {
				desc = desc[:177] + "..."
			}
			break
		}
	}

	allowed := fm.AllowedTools
	if len(allowed) == 0 && len(fm.AllowedDash) > 0 {
		allowed = fm.AllowedDash
	}

	p := Plugin{
		Version:      SchemaVersion,
		ID:           slug,
		Name:         name,
		Description:  desc,
		Kind:         "skill",
		Enabled:      true,
		Instructions: body,
		AllowedTools: allowed,
	}
	if err := p.Validate(); err != nil {
		return Plugin{}, err
	}
	return p, nil
}

// DefaultSkillsDir returns ~/.config/lma/skills.
func DefaultSkillsDir() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "lma", "skills"), nil
}

// LoadSkillsDir scans a local skills directory for both `<name>/SKILL.md`
// subdirectories and top-level `*.md` skill files.
func LoadSkillsDir(dir string, log *slog.Logger) []Plugin {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Plugin
	seen := make(map[string]bool)

	addFile := func(path, fallbackID string) {
		b, err := os.ReadFile(path)
		if err != nil {
			if log != nil {
				log.Warn("skills: read failed", "path", path, "error", err)
			}
			return
		}
		p, err := ParseSkillMarkdown(string(b), fallbackID)
		if err != nil {
			if log != nil {
				log.Warn("skills: parse failed", "path", path, "error", err)
			}
			return
		}
		key := strings.ToLower(p.ID)
		if seen[key] {
			return
		}
		seen[key] = true
		p.SourcePath = path
		out = append(out, p)
	}

	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		if e.IsDir() {
			for _, candidate := range []string{"SKILL.md", "skill.md"} {
				p := filepath.Join(full, candidate)
				if info, err := os.Stat(p); err == nil && !info.IsDir() {
					addFile(p, name)
					break
				}
			}
			continue
		}
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".md") {
			addFile(full, strings.TrimSuffix(name, filepath.Ext(name)))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// CollectLocalSkills gathers enabled local skills from both `~/.config/lma/skills`
// and any `kind: skill` manifests in `~/.config/lma/plugins` for connector sync.
func CollectLocalSkills(pluginsDir, skillsDir string, log *slog.Logger) []tunnel.LocalSkillSummary {
	seen := make(map[string]bool)
	out := make([]tunnel.LocalSkillSummary, 0)

	add := func(p Plugin) {
		if !p.Enabled || !strings.EqualFold(p.Kind, "skill") {
			return
		}
		slug := NormalizeSkillSlug(p.ID)
		if slug == "" || seen[slug] || strings.TrimSpace(p.Instructions) == "" {
			return
		}
		seen[slug] = true
		out = append(out, tunnel.LocalSkillSummary{
			Slug:         slug,
			Name:         p.DisplayName(),
			Description:  strings.TrimSpace(p.Description),
			Instructions: p.Instructions,
		})
	}

	for _, p := range LoadSkillsDir(skillsDir, log) {
		add(p)
	}
	if strings.TrimSpace(pluginsDir) != "" {
		res := LoadDir(pluginsDir, nil)
		for _, p := range res.Plugins {
			add(p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// ListByUser returns all skills for a user (optionally filtered to enabled only).
func (s SkillStore) ListByUser(ctx context.Context, userID string, onlyEnabled bool) ([]UserSkill, error) {
	if s.DB == nil || strings.TrimSpace(userID) == "" {
		return nil, nil
	}
	q := `SELECT id, user_id, slug, name, description, instructions, source, connector_id, enabled, created_at, updated_at
		FROM lma_user_skills WHERE user_id = ?`
	if onlyEnabled {
		q += ` AND enabled = TRUE`
	}
	q += ` ORDER BY slug ASC, connector_id ASC`
	rows, err := s.DB.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UserSkill
	for rows.Next() {
		var sk UserSkill
		if err := rows.Scan(&sk.ID, &sk.UserID, &sk.Slug, &sk.Name, &sk.Description, &sk.Instructions, &sk.Source, &sk.ConnectorID, &sk.Enabled, &sk.CreatedAt, &sk.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

// GetBySlug returns the first matching skill for a user (preferring server-side over connector-synced).
func (s SkillStore) GetBySlug(ctx context.Context, userID, slug string) (UserSkill, error) {
	if s.DB == nil {
		return UserSkill{}, ErrSkillNotFound
	}
	norm := NormalizeSkillSlug(slug)
	var sk UserSkill
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, user_id, slug, name, description, instructions, source, connector_id, enabled, created_at, updated_at
		FROM lma_user_skills
		WHERE user_id = ? AND slug = ?
		ORDER BY connector_id ASC
		LIMIT 1`, userID, norm).
		Scan(&sk.ID, &sk.UserID, &sk.Slug, &sk.Name, &sk.Description, &sk.Instructions, &sk.Source, &sk.ConnectorID, &sk.Enabled, &sk.CreatedAt, &sk.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserSkill{}, ErrSkillNotFound
	}
	return sk, err
}

// Upsert inserts or updates a user skill.
func (s SkillStore) Upsert(ctx context.Context, sk UserSkill) (UserSkill, error) {
	if s.DB == nil {
		return UserSkill{}, errors.New("skill store unavailable")
	}
	sk.Slug = NormalizeSkillSlug(sk.Slug)
	if sk.Slug == "" {
		return UserSkill{}, errors.New("invalid skill slug")
	}
	if strings.TrimSpace(sk.Name) == "" {
		sk.Name = sk.Slug
	}
	sk.Instructions = strings.TrimSpace(sk.Instructions)
	if sk.Instructions == "" {
		return UserSkill{}, errors.New("skill instructions cannot be empty")
	}
	if len(sk.Instructions) > MaxSkillInstructionsBytes {
		return UserSkill{}, fmt.Errorf("skill instructions exceed %d bytes", MaxSkillInstructionsBytes)
	}
	if sk.Source == "" {
		sk.Source = "custom"
	}
	now := time.Now().UTC()
	if sk.ID == "" {
		sk.ID = uuid.NewString()
	}
	sk.CreatedAt = now
	sk.UpdatedAt = now

	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO lma_user_skills
			(id, user_id, slug, name, description, instructions, source, connector_id, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			name = VALUES(name),
			description = VALUES(description),
			instructions = VALUES(instructions),
			source = VALUES(source),
			enabled = VALUES(enabled),
			updated_at = VALUES(updated_at)`,
		sk.ID, sk.UserID, sk.Slug, sk.Name, sk.Description, sk.Instructions, sk.Source, sk.ConnectorID, sk.Enabled, sk.CreatedAt, sk.UpdatedAt)
	if err != nil {
		return UserSkill{}, err
	}
	return s.GetBySlug(ctx, sk.UserID, sk.Slug)
}

// SetEnabled toggles a user skill on or off.
func (s SkillStore) SetEnabled(ctx context.Context, userID, slug string, enabled bool) (UserSkill, error) {
	if s.DB == nil {
		return UserSkill{}, ErrSkillNotFound
	}
	norm := NormalizeSkillSlug(slug)
	res, err := s.DB.ExecContext(ctx, `UPDATE lma_user_skills SET enabled = ?, updated_at = ? WHERE user_id = ? AND slug = ?`,
		enabled, time.Now().UTC(), userID, norm)
	if err != nil {
		return UserSkill{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return UserSkill{}, ErrSkillNotFound
	}
	return s.GetBySlug(ctx, userID, norm)
}

// Delete removes a user skill by slug.
func (s SkillStore) Delete(ctx context.Context, userID, slug string) error {
	if s.DB == nil {
		return ErrSkillNotFound
	}
	norm := NormalizeSkillSlug(slug)
	res, err := s.DB.ExecContext(ctx, `DELETE FROM lma_user_skills WHERE user_id = ? AND slug = ?`, userID, norm)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrSkillNotFound
	}
	return nil
}

// SyncConnectorSkills replaces the local connector-synced skills for a given
// (userID, connectorID) while preserving any existing enabled/disabled preference.
func (s SkillStore) SyncConnectorSkills(ctx context.Context, userID, connectorID string, skills []tunnel.LocalSkillSummary) error {
	if s.DB == nil || strings.TrimSpace(userID) == "" || strings.TrimSpace(connectorID) == "" {
		return nil
	}
	// Remember current enabled states so user toggles survive connector heartbeats.
	prevEnabled := make(map[string]bool)
	rows, err := s.DB.QueryContext(ctx, `SELECT slug, enabled FROM lma_user_skills WHERE user_id = ? AND connector_id = ?`, userID, connectorID)
	if err == nil {
		for rows.Next() {
			var slug string
			var en bool
			if err := rows.Scan(&slug, &en); err == nil {
				prevEnabled[slug] = en
			}
		}
		rows.Close()
	}

	now := time.Now().UTC()
	keep := make(map[string]bool, len(skills))
	for _, sk := range skills {
		slug := NormalizeSkillSlug(sk.Slug)
		if slug == "" || strings.TrimSpace(sk.Instructions) == "" || len(sk.Instructions) > MaxSkillInstructionsBytes {
			continue
		}
		keep[slug] = true
		enabled := true
		if prev, ok := prevEnabled[slug]; ok {
			enabled = prev
		}
		name := strings.TrimSpace(sk.Name)
		if name == "" {
			name = slug
		}
		_, _ = s.DB.ExecContext(ctx, `
			INSERT INTO lma_user_skills
				(id, user_id, slug, name, description, instructions, source, connector_id, enabled, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 'connector', ?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE
				name = VALUES(name),
				description = VALUES(description),
				instructions = VALUES(instructions),
				updated_at = VALUES(updated_at)`,
			uuid.NewString(), userID, slug, name, strings.TrimSpace(sk.Description), sk.Instructions, connectorID, enabled, now, now)
	}

	// Prune skills that were deleted from the local connector directory.
	for oldSlug := range prevEnabled {
		if !keep[oldSlug] {
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM lma_user_skills WHERE user_id = ? AND connector_id = ? AND slug = ?`, userID, connectorID, oldSlug)
		}
	}
	return nil
}

// --- HTTP Handlers on StoreService for /v1/skills ---

// HandleListSkills serves GET /v1/skills.
func (s StoreService) HandleListSkills(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.resolveActor(r)
	if !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	onlyEnabled := strings.EqualFold(r.URL.Query().Get("enabled"), "true")
	items, err := s.Skills.ListByUser(r.Context(), userID, onlyEnabled)
	if err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if items == nil {
		items = []UserSkill{}
	}
	writePluginJSON(w, http.StatusOK, map[string]any{"skills": items})
}

// HandleCreateSkill serves POST /v1/skills.
// Accepts either raw `skill_md` (SKILL.md format), `yaml_manifest` (kind: skill),
// or explicit JSON fields (`slug`, `name`, `description`, `instructions`).
func (s StoreService) HandleCreateSkill(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.resolveActor(r)
	if !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	var req struct {
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		Description  string `json:"description"`
		Instructions string `json:"instructions"`
		SkillMD      string `json:"skill_md"`
		YAMLManifest string `json:"yaml_manifest"`
		Enabled      *bool  `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&req); err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	var sk UserSkill
	switch {
	case strings.TrimSpace(req.SkillMD) != "":
		p, err := ParseSkillMarkdown(req.SkillMD, req.Slug)
		if err != nil {
			writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		sk = UserSkill{
			UserID:       userID,
			Slug:         p.ID,
			Name:         p.DisplayName(),
			Description:  p.Description,
			Instructions: p.Instructions,
			Source:       "custom",
			Enabled:      enabled,
		}
	case strings.TrimSpace(req.YAMLManifest) != "":
		p, err := ParseYAML(req.YAMLManifest)
		if err != nil {
			writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if !strings.EqualFold(p.Kind, "skill") {
			writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": "manifest must have kind: skill"})
			return
		}
		sk = UserSkill{
			UserID:       userID,
			Slug:         p.ID,
			Name:         p.DisplayName(),
			Description:  p.Description,
			Instructions: p.Instructions,
			Source:       "custom",
			Enabled:      enabled,
		}
	default:
		slug := req.Slug
		if strings.TrimSpace(slug) == "" {
			slug = req.Name
		}
		sk = UserSkill{
			UserID:       userID,
			Slug:         slug,
			Name:         strings.TrimSpace(req.Name),
			Description:  strings.TrimSpace(req.Description),
			Instructions: strings.TrimSpace(req.Instructions),
			Source:       "custom",
			Enabled:      enabled,
		}
	}

	saved, err := s.Skills.Upsert(r.Context(), sk)
	if err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writePluginJSON(w, http.StatusCreated, saved)
}

// HandleUpdateSkill serves PUT /v1/skills/{slug}.
func (s StoreService) HandleUpdateSkill(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.resolveActor(r)
	if !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	slug := strings.TrimSpace(mux.Vars(r)["slug"])
	var req struct {
		Enabled      *bool   `json:"enabled"`
		Name         *string `json:"name"`
		Description  *string `json:"description"`
		Instructions *string `json:"instructions"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&req); err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	existing, err := s.Skills.GetBySlug(r.Context(), userID, slug)
	if errors.Is(err, ErrSkillNotFound) {
		writePluginJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found"})
		return
	}
	if err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		existing.Name = strings.TrimSpace(*req.Name)
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.Instructions != nil && strings.TrimSpace(*req.Instructions) != "" {
		existing.Instructions = strings.TrimSpace(*req.Instructions)
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	saved, err := s.Skills.Upsert(r.Context(), existing)
	if err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writePluginJSON(w, http.StatusOK, saved)
}

// HandleDeleteSkill serves DELETE /v1/skills/{slug}.
func (s StoreService) HandleDeleteSkill(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.resolveActor(r)
	if !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	slug := strings.TrimSpace(mux.Vars(r)["slug"])
	if err := s.Skills.Delete(r.Context(), userID, slug); err != nil {
		if errors.Is(err, ErrSkillNotFound) {
			writePluginJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found"})
			return
		}
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writePluginJSON(w, http.StatusOK, map[string]any{"deleted": true, "slug": slug})
}

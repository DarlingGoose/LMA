package plugins

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"
)

// StoreWidgetPreview contains only validated public manifest data and publisher supplied samples.
type StoreWidgetPreview struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Description  string           `json:"description"`
	Revision     int              `json:"revision"`
	Capabilities []string         `json:"capabilities"`
	Definition   WidgetDefinition `json:"definition"`
	Sample       map[string]any   `json:"sample,omitempty"`
}

type StoreBrowseEntry struct {
	StorePlugin
	EntryType  string              `json:"entry_type"` // plugin | widget
	ParentSlug string              `json:"parent_slug,omitempty"`
	Widget     *StoreWidgetPreview `json:"widget,omitempty"`
}

type StoreBrowseFilter struct {
	StoreListFilter
	View   string
	Offset int
}

func shortSummary(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) <= 180 {
		return value
	}
	return string(runes[:177]) + "..."
}

func validateSampleValue(value any, depth int) error {
	if depth > 8 {
		return errors.New("preview sample exceeds depth limit")
	}
	switch v := value.(type) {
	case nil, bool, float64:
		return nil
	case string:
		if len(v) > 2000 || reRawSecretInBody.MatchString(v) {
			return errors.New("preview sample contains an oversized value or token")
		}
	case []any:
		if len(v) > 100 {
			return errors.New("preview sample array exceeds 100 entries")
		}
		for _, item := range v {
			if err := validateSampleValue(item, depth+1); err != nil {
				return err
			}
		}
	case map[string]any:
		if len(v) > 100 {
			return errors.New("preview sample object exceeds 100 keys")
		}
		for key, item := range v {
			if len(key) > 128 {
				return errors.New("preview sample key too long")
			}
			if err := validateSampleValue(item, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("invalid preview sample value")
	}
	return nil
}

// ValidateStorePreview accepts only small raster images and samples bound to declared sources.
func ValidateStorePreview(p Plugin, summary, encodedImage string, fixtures map[string]map[string]any) (string, []byte, error) {
	if len([]rune(strings.TrimSpace(summary))) > 240 {
		return "", nil, errors.New("summary exceeds 240 characters")
	}
	if len(fixtures) > len(p.Widgets) {
		return "", nil, errors.New("unknown widget preview")
	}
	byID := map[string]WidgetDefinition{}
	for _, widget := range p.Widgets {
		byID[widget.ID] = widget
	}
	for id, sources := range fixtures {
		widget, ok := byID[id]
		if !ok {
			return "", nil, fmt.Errorf("unknown widget preview %q", id)
		}
		if len(sources) > len(widget.Sources) {
			return "", nil, errors.New("unknown source preview")
		}
		allowed := map[string]bool{}
		for _, source := range widget.Sources {
			allowed[source.ID] = true
		}
		for source, value := range sources {
			if !allowed[source] {
				return "", nil, fmt.Errorf("unknown preview source %q", source)
			}
			if err := validateSampleValue(value, 0); err != nil {
				return "", nil, err
			}
		}
	}
	if raw, err := json.Marshal(fixtures); err != nil || len(raw) > 32<<10 {
		return "", nil, errors.New("widget previews exceed 32 KiB")
	}
	if encodedImage == "" {
		return "", nil, nil
	}
	if len(encodedImage) > 360<<10 {
		return "", nil, errors.New("preview image exceeds 256 KiB")
	}
	parts := strings.SplitN(encodedImage, ",", 2)
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "data:image/") || !strings.HasSuffix(parts[0], ";base64") {
		return "", nil, errors.New("preview image must be a PNG, JPEG or GIF data URL")
	}
	mime := strings.TrimSuffix(strings.TrimPrefix(parts[0], "data:"), ";base64")
	if mime != "image/png" && mime != "image/jpeg" && mime != "image/gif" {
		return "", nil, errors.New("unsupported preview image format")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(parts[1])
	if err != nil || len(data) == 0 || len(data) > 256<<10 {
		return "", nil, errors.New("invalid or oversized preview image")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != strings.TrimPrefix(mime, "image/") || config.Width < 1 || config.Height < 1 || config.Width > 1600 || config.Height > 1600 || int64(config.Width)*int64(config.Height) > 2_000_000 {
		return "", nil, errors.New("invalid preview image dimensions or content")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", nil, errors.New("preview image could not be decoded")
	}
	return mime, data, nil
}

func (s Store) SavePreview(ctx context.Context, pluginID, summary, mime string, imageData []byte, fixtures map[string]map[string]any) error {
	if fixtures == nil {
		fixtures = map[string]map[string]any{}
	}
	raw, _ := json.Marshal(fixtures)
	_, err := s.DB.ExecContext(ctx, `INSERT INTO lma_plugin_store_previews (plugin_id, summary, image_mime, image_data, widget_fixtures_json) VALUES (?, ?, ?, ?, ?) ON DUPLICATE KEY UPDATE summary=VALUES(summary), image_mime=VALUES(image_mime), image_data=VALUES(image_data), widget_fixtures_json=VALUES(widget_fixtures_json)`, pluginID, strings.TrimSpace(summary), mime, imageData, string(raw))
	return err
}

func (s Store) PreviewImage(ctx context.Context, slug string) (string, []byte, error) {
	var mime string
	var data []byte
	err := s.DB.QueryRowContext(ctx, `SELECT m.image_mime, m.image_data FROM lma_plugin_store_previews m JOIN lma_plugin_store p ON p.id=m.plugin_id WHERE p.slug=?`, slug).Scan(&mime, &data)
	if errors.Is(err, sql.ErrNoRows) || len(data) == 0 {
		return "", nil, ErrStoreNotFound
	}
	return mime, data, err
}

func (s Store) attachPreview(ctx context.Context, p *StorePlugin) error {
	p.Summary = shortSummary(p.Description)
	var summary, mime, fixturesJSON string
	err := s.DB.QueryRowContext(ctx, `SELECT summary, image_mime, widget_fixtures_json FROM lma_plugin_store_previews WHERE plugin_id=?`, p.ID).Scan(&summary, &mime, &fixturesJSON)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if summary != "" {
		p.Summary = summary
	}
	if mime != "" {
		p.PreviewURL = "/v1/plugins/store/" + p.Slug + "/preview"
	}
	var fixtures map[string]map[string]any
	_ = json.Unmarshal([]byte(fixturesJSON), &fixtures)
	manifest, err := ParseYAML(p.YAMLManifest)
	if err != nil || CheckNoEmbeddedSecrets(manifest) != nil {
		return nil
	}
	p.PluginID = manifest.ID
	for _, widget := range manifest.Widgets {
		caps := []string{"snapshot"}
		for _, source := range widget.Sources {
			if source.Refresh == "polling" {
				caps = append(caps, "live polling")
				break
			}
		}
		if len(widget.Actions) > 0 {
			caps = append(caps, "controls")
		}
		p.Widgets = append(p.Widgets, StoreWidgetPreview{ID: widget.ID, Name: widget.Name, Description: shortSummary(widget.Description), Revision: widget.Revision, Capabilities: caps, Definition: widget, Sample: fixtures[widget.ID]})
	}
	return nil
}

// Browse returns one stable page of package and widget cards. A widget shares its parent's install count and timestamp.
func (s Store) Browse(ctx context.Context, f StoreBrowseFilter) ([]StoreBrowseEntry, bool, error) {
	if s.DB == nil {
		return []StoreBrowseEntry{}, false, nil
	}
	order := "install_count DESC, created_at DESC, slug ASC"
	if f.Sort == "new" {
		order = "created_at DESC, slug ASC"
	}
	limit := f.Limit
	if limit < 1 || limit > 100 {
		limit = 24
	}
	if f.Offset < 0 || f.Offset > 10000 {
		return nil, false, errors.New("invalid browse offset")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT slug FROM lma_plugin_store ORDER BY `+order)
	if err != nil {
		return nil, false, err
	}
	var slugs []string
	for rows.Next() {
		var slug string
		if err = rows.Scan(&slug); err != nil {
			break
		}
		slugs = append(slugs, slug)
	}
	if err == nil {
		err = rows.Err()
	}
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, false, err
	}
	var out []StoreBrowseEntry
	matched := 0
	needle := strings.ToLower(strings.TrimSpace(f.Query))
	for _, slug := range slugs {
		p, err := s.GetBySlug(ctx, slug)
		if err != nil {
			return nil, false, err
		}
		if f.Kind != "" && !strings.EqualFold(p.Kind, f.Kind) || f.Trust != "" && !strings.EqualFold(p.TrustTier, f.Trust) {
			continue
		}
		if f.Tag != "" {
			found := false
			for _, tag := range p.Tags {
				if strings.EqualFold(tag, f.Tag) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if f.Capability != "" {
			found := false
			for _, capability := range p.Capabilities {
				if strings.EqualFold(capability, f.Capability) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		base := p
		base.YAMLManifest = ""
		base.DependencyBundles = nil
		base.Widgets = nil
		candidates := []StoreBrowseEntry{}
		if f.View != "widgets" && (needle == "" || strings.Contains(strings.ToLower(p.Slug+" "+p.Name+" "+p.Description+" "+p.AuthorUsername+" "+strings.Join(p.Tags, " ")+" "+strings.Join(p.Capabilities, " ")), needle)) {
			candidates = append(candidates, StoreBrowseEntry{StorePlugin: base, EntryType: "plugin"})
		}
		if f.View != "plugins" {
			for _, widget := range p.Widgets {
				if needle != "" && !strings.Contains(strings.ToLower(widget.Name+" "+widget.Description+" "+p.Name+" "+p.Slug+" "+p.AuthorUsername+" "+strings.Join(p.Tags, " ")+" "+strings.Join(p.Capabilities, " ")), needle) {
					continue
				}
				item := base
				item.ID = p.ID + "/" + widget.ID
				item.Name = widget.Name
				item.Description = widget.Description
				item.Summary = shortSummary(widget.Description)
				if item.Summary == "" {
					item.Summary = p.Summary
				}
				candidates = append(candidates, StoreBrowseEntry{StorePlugin: item, EntryType: "widget", ParentSlug: p.Slug, Widget: &widget})
			}
		}
		for _, entry := range candidates {
			if matched >= f.Offset && len(out) < limit {
				out = append(out, entry)
			}
			matched++
			if matched > f.Offset+limit {
				return out, true, nil
			}
		}
	}
	return out, false, nil
}

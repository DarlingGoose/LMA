package plugins

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/DarlingGoose/lma/internal/reliability"
	"gopkg.in/yaml.v3"
)

// SDKPackageSpec is an authoring wrapper around existing v1 plugin manifests.
// The plugin and every dependency remain ordinary YAML plugins at runtime.
type SDKPackageSpec struct {
	Version      int      `yaml:"version" json:"version"`
	Plugin       string   `yaml:"plugin" json:"plugin"`
	Dependencies []string `yaml:"dependencies,omitempty" json:"dependencies,omitempty"`
	Fixtures     []string `yaml:"fixtures,omitempty" json:"fixtures,omitempty"`
	Requires     []string `yaml:"requires,omitempty" json:"requires,omitempty"`
}

type SDKFixture struct {
	Name     string         `json:"name"`
	WidgetID string         `json:"widget_id"`
	Sources  map[string]any `json:"sources"`
}

type SDKPackage struct {
	Spec         SDKPackageSpec
	Root         ComponentBundle
	Dependencies []ComponentBundle
	Fixtures     []SDKFixture
}

var sdkCapabilities = map[string]bool{
	"widgets.v1": true, "components.v1": true, "sandbox_views.v1": true,
	"resources.v1": true, "actions.v1": true, "artifacts.v1": true,
}

func readSDKFile(root, name string, limit int64) ([]byte, error) {
	if name == "" || filepath.IsAbs(name) || strings.Contains(name, "\\") {
		return nil, errors.New("package path must be relative")
	}
	clean := filepath.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || clean != name {
		return nil, errors.New("package path escapes package directory")
	}
	path := root
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("package symlinks are not allowed")
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("package file is not regular or exceeds size limit")
	}
	return os.ReadFile(path)
}

func loadSDKBundle(root, path string) (ComponentBundle, error) {
	raw, err := readSDKFile(root, path, 256<<10)
	if err != nil {
		return ComponentBundle{}, err
	}
	p, err := ParseYAML(string(raw))
	if err != nil {
		return ComponentBundle{}, err
	}
	assets := map[string]string{}
	for _, widget := range p.Widgets {
		if widget.View == nil {
			continue
		}
		view := widget.View
		key := view.PackageID + "/" + view.Version + "/" + view.Entry
		data, err := readSDKFile(root, filepath.Join("packages", filepath.FromSlash(key)), 256<<10)
		if err != nil {
			return ComponentBundle{}, fmt.Errorf("widget asset %s: %w", key, err)
		}
		assets[key] = base64.StdEncoding.EncodeToString(data)
	}
	if _, err := ValidateWidgetPackageAssets(p, assets); err != nil {
		return ComponentBundle{}, err
	}
	sum := sha256.Sum256(raw)
	return ComponentBundle{Candidate: PackageCandidate{Plugin: p, Manifest: raw, ManifestSHA256: hex.EncodeToString(sum[:]), Origin: "local-package", Trust: "local"}, WidgetPackages: assets}, nil
}

// LoadSDKPackage validates a modular package entirely offline. Runtime paths
// never consume package.yaml, so legacy single-YAML installs remain unchanged.
func LoadSDKPackage(dir string) (SDKPackage, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return SDKPackage{}, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return SDKPackage{}, errors.New("package root must be a real directory")
	}
	raw, err := readSDKFile(dir, "package.yaml", 64<<10)
	if err != nil {
		return SDKPackage{}, err
	}
	var spec SDKPackageSpec
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&spec); err != nil {
		return SDKPackage{}, fmt.Errorf("package.yaml: %w", err)
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return SDKPackage{}, errors.New("package.yaml must contain one document")
	}
	if spec.Version != 1 || len(spec.Dependencies) > 16 || len(spec.Fixtures) > 16 || len(spec.Requires) > 16 {
		return SDKPackage{}, errors.New("unsupported package version or entry limit")
	}
	seen := map[string]bool{}
	for _, capability := range spec.Requires {
		if !sdkCapabilities[capability] || seen[capability] {
			return SDKPackage{}, fmt.Errorf("unsupported or duplicate capability %q", capability)
		}
		seen[capability] = true
	}
	root, err := loadSDKBundle(dir, spec.Plugin)
	if err != nil {
		return SDKPackage{}, fmt.Errorf("root plugin: %w", err)
	}
	result := SDKPackage{Spec: spec, Root: root}
	paths := map[string]bool{spec.Plugin: true}
	ids := map[string]bool{root.Candidate.Plugin.ID: true}
	for _, path := range spec.Dependencies {
		if paths[path] {
			return SDKPackage{}, errors.New("duplicate package manifest path")
		}
		paths[path] = true
		bundle, err := loadSDKBundle(dir, path)
		if err != nil {
			return SDKPackage{}, fmt.Errorf("dependency %s: %w", path, err)
		}
		if ids[bundle.Candidate.Plugin.ID] {
			return SDKPackage{}, errors.New("duplicate plugin id in package")
		}
		ids[bundle.Candidate.Plugin.ID] = true
		result.Dependencies = append(result.Dependencies, bundle)
	}
	if len(result.Dependencies) > 0 && root.Candidate.Plugin.ComponentContractVersion != 1 {
		return SDKPackage{}, errors.New("modular dependencies require component_contract_version 1")
	}
	fixturePaths := map[string]bool{}
	widgetByID := map[string]WidgetDefinition{}
	for _, widget := range root.Candidate.Plugin.Widgets {
		widgetByID[widget.ID] = widget
	}
	for _, path := range spec.Fixtures {
		if fixturePaths[path] {
			return SDKPackage{}, errors.New("duplicate fixture path")
		}
		fixturePaths[path] = true
		data, err := readSDKFile(dir, path, 32<<10)
		if err != nil {
			return SDKPackage{}, fmt.Errorf("fixture %s: %w", path, err)
		}
		var fixture SDKFixture
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&fixture); err != nil {
			return SDKPackage{}, fmt.Errorf("fixture %s: %w", path, err)
		}
		var trailing any
		if dec.Decode(&trailing) != io.EOF {
			return SDKPackage{}, errors.New("fixture contains multiple values")
		}
		widget, ok := widgetByID[fixture.WidgetID]
		if !ok || fixture.Name == "" || len(fixture.Name) > 128 {
			return SDKPackage{}, fmt.Errorf("fixture %s references unknown widget or invalid name", path)
		}
		if _, _, err := ValidateStorePreview(root.Candidate.Plugin, "", "", map[string]map[string]any{widget.ID: fixture.Sources}); err != nil {
			return SDKPackage{}, fmt.Errorf("fixture %s: %w", path, err)
		}
		for _, source := range widget.Sources {
			value, exists := fixture.Sources[source.ID]
			if !exists || len(source.OutputSchema) == 0 {
				continue
			}
			schema, _ := json.Marshal(source.OutputSchema)
			payload, _ := json.Marshal(value)
			check, err := reliability.ValidateJSONAgainstSchema(schema, payload, reliability.SchemaOptions{MaxPayloadBytes: 32 << 10})
			if err != nil || check.Status != reliability.StatusPassed {
				return SDKPackage{}, fmt.Errorf("fixture %s source %s violates output schema", path, source.ID)
			}
		}
		result.Fixtures = append(result.Fixtures, fixture)
	}
	return result, nil
}

// WidgetFixtures returns publisher-supplied samples keyed by widget ID in the
// shape accepted by the Plugin Store preview API (widget_id -> source_id -> value).
func (p SDKPackage) WidgetFixtures() map[string]map[string]any {
	if len(p.Fixtures) == 0 {
		return nil
	}
	out := make(map[string]map[string]any, len(p.Fixtures))
	for _, fixture := range p.Fixtures {
		if len(fixture.Sources) == 0 {
			continue
		}
		out[fixture.WidgetID] = fixture.Sources
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// PreviewSDKInstall checks exact dependency versions and permissions without writes.
func PreviewSDKInstall(pluginsDir string, pkg SDKPackage) (ComponentInstallPreview, error) {
	if pkg.Root.Candidate.Plugin.ComponentContractVersion != 1 {
		return ComponentInstallPreview{}, nil
	}
	catalog, err := LoadComponentBundles(pluginsDir)
	if err != nil {
		return ComponentInstallPreview{}, err
	}
	catalog = append(catalog, pkg.Dependencies...)
	return PreviewComponentInstall(pluginsDir, pkg.Root, catalog)
}

// InstallSDKPackage uses the existing atomic component installer and lock.
func InstallSDKPackage(pluginsDir string, pkg SDKPackage) (ComponentLock, error) {
	if pkg.Root.Candidate.Plugin.ComponentContractVersion == 1 {
		catalog, err := LoadComponentBundles(pluginsDir)
		if err != nil {
			return ComponentLock{}, err
		}
		return InstallComponentBundle(pluginsDir, pkg.Root, append(catalog, pkg.Dependencies...))
	}
	p := pkg.Root.Candidate.Plugin
	if err := InstallWidgetPackageAssets(pluginsDir, p, pkg.Root.WidgetPackages); err != nil {
		return ComponentLock{}, err
	}
	if err := SaveFile(filepath.Join(pluginsDir, p.ID+".yaml"), p); err != nil {
		return ComponentLock{}, err
	}
	return ComponentLock{}, nil
}

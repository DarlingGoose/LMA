package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const MaxWidgetAssetBytes = 256 << 10

// ReadWidgetAsset resolves a pinned entry beneath the connector's local
// packages directory. The current enabled manifest must still declare it.
func ReadWidgetAsset(pluginsDir, pluginID, widgetID string, revision int, digest string) ([]byte, error) {
	if !rePluginID.MatchString(pluginID) || !reToolName.MatchString(widgetID) || !widgetViewDigest.MatchString(digest) || revision < 1 {
		return nil, errors.New("invalid widget asset reference")
	}
	var raw []byte
	var err error
	for _, ext := range []string{".yaml", ".yml"} {
		raw, err = os.ReadFile(filepath.Join(pluginsDir, pluginID+ext))
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, errors.New("plugin manifest unavailable")
	}
	manifest, err := ParseYAML(string(raw))
	if err != nil || !manifest.Enabled || manifest.ID != pluginID {
		return nil, errors.New("plugin manifest unavailable")
	}
	var view *WidgetView
	for _, widget := range manifest.Widgets {
		if widget.ID == widgetID && widget.Revision == revision {
			view = widget.View
			break
		}
	}
	if view == nil || view.PackageID != pluginID || view.Digest != digest {
		return nil, errors.New("widget package is not declared by current manifest")
	}
	base := filepath.Join(pluginsDir, "packages", pluginID, view.Version)
	entry := filepath.Join(base, view.Entry)
	resolvedBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return nil, errors.New("widget package unavailable")
	}
	resolvedRoot, err := filepath.EvalSymlinks(pluginsDir)
	if err != nil {
		return nil, errors.New("plugin directory unavailable")
	}
	baseRel, err := filepath.Rel(resolvedRoot, resolvedBase)
	if err != nil || baseRel == ".." || strings.HasPrefix(baseRel, ".."+string(filepath.Separator)) {
		return nil, errors.New("widget package escapes plugin directory")
	}
	resolvedEntry, err := filepath.EvalSymlinks(entry)
	if err != nil {
		return nil, errors.New("widget package unavailable")
	}
	rel, err := filepath.Rel(resolvedBase, resolvedEntry)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, errors.New("widget asset escapes package directory")
	}
	info, err := os.Stat(resolvedEntry)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxWidgetAssetBytes {
		return nil, errors.New("widget asset unavailable or too large")
	}
	asset, err := os.ReadFile(resolvedEntry)
	if err != nil || len(asset) > MaxWidgetAssetBytes {
		return nil, errors.New("widget asset unavailable")
	}
	actual := sha256.Sum256(asset)
	if hex.EncodeToString(actual[:]) != digest {
		return nil, fmt.Errorf("widget asset digest mismatch")
	}
	return asset, nil
}

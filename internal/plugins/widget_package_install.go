package plugins

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// WidgetPackageAssets maps <plugin>/<version>/<entry> to base64 encoded bytes.
// All declared entries must be present. Unreferenced files are rejected.
func ValidateWidgetPackageAssets(p Plugin, assets map[string]string) (map[string][]byte, error) {
	declared := make(map[string]string)
	for _, widget := range p.Widgets {
		if widget.View == nil {
			continue
		}
		view := widget.View
		key := view.PackageID + "/" + view.Version + "/" + view.Entry
		if previous, exists := declared[key]; exists && previous != view.Digest {
			return nil, fmt.Errorf("conflicting widget package digest for %s", key)
		}
		declared[key] = view.Digest
	}
	if len(declared) != len(assets) {
		return nil, errors.New("widget package assets must exactly match declared views")
	}
	decoded := make(map[string][]byte, len(declared))
	total := 0
	for key, digest := range declared {
		encoded, exists := assets[key]
		if !exists {
			return nil, fmt.Errorf("missing widget package asset %s", key)
		}
		data, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil || len(data) == 0 || len(data) > MaxWidgetAssetBytes {
			return nil, fmt.Errorf("invalid or oversized widget package asset %s", key)
		}
		total += len(data)
		if total > 1<<20 {
			return nil, errors.New("widget package exceeds 1 MiB total")
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != digest {
			return nil, fmt.Errorf("widget package digest mismatch for %s", key)
		}
		decoded[key] = data
	}
	return decoded, nil
}

// InstallWidgetPackageAssets writes validated, immutable assets before the
// manifest is enabled. Existing content with a different hash is never replaced.
func InstallWidgetPackageAssets(pluginsDir string, p Plugin, assets map[string]string) error {
	decoded, err := ValidateWidgetPackageAssets(p, assets)
	if err != nil {
		return err
	}
	for key, data := range decoded {
		path := filepath.Join(pluginsDir, "packages", filepath.FromSlash(key))
		parent := pluginsDir
		for _, part := range []string{"packages", p.ID, filepath.Base(filepath.Dir(path))} {
			parent = filepath.Join(parent, part)
			info, statErr := os.Lstat(parent)
			if os.IsNotExist(statErr) {
				if err := os.Mkdir(parent, 0o700); err != nil {
					return err
				}
				continue
			}
			if statErr != nil {
				return statErr
			}
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return errors.New("widget package escapes plugin directory")
			}
		}
		if existing, err := os.ReadFile(path); err == nil {
			info, statErr := os.Lstat(path)
			if statErr != nil || !info.Mode().IsRegular() {
				return errors.New("widget package asset is not a regular file")
			}
			if string(existing) != string(data) {
				return fmt.Errorf("widget package asset already exists with different content: %s", key)
			}
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, writeErr := file.Write(data)
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			_ = os.Remove(path)
			if writeErr != nil {
				return writeErr
			}
			return closeErr
		}
	}
	return nil
}

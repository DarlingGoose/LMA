package plugins

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type pluginSnapshot struct {
	Version int               `json:"version"`
	Root    string            `json:"root"`
	Files   map[string]string `json:"files"`
	SHA256  string            `json:"sha256"`
}

func snapshotPath(dir, id string) string { return filepath.Join(dir, "plugin-history", id) }

// SnapshotPluginInstall records a verified local version before an SDK upgrade.
// It returns an empty path for first installs.
func SnapshotPluginInstall(dir, id string) (string, error) {
	if !rePluginID.MatchString(id) {
		return "", errors.New("invalid plugin id")
	}
	rootPath := filepath.Join(dir, id+".yaml")
	if _, err := os.Stat(rootPath); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	files := map[string]string{}
	lock, err := ReadComponentLock(dir, id)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	pluginIDs := []string{id}
	if err == nil {
		pluginIDs = nil
		for _, entry := range lock.Entries {
			if entry.Kind == "plugin" {
				pluginIDs = append(pluginIDs, entry.ID)
			}
		}
		raw, err := os.ReadFile(componentLockPath(dir, id))
		if err != nil {
			return "", err
		}
		files[filepath.Join("component-locks", id+".json")] = base64.StdEncoding.EncodeToString(raw)
	}
	for _, pluginID := range pluginIDs {
		path := pluginID + ".yaml"
		raw, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			return "", err
		}
		p, err := ParseYAML(string(raw))
		if err != nil || p.ID != pluginID {
			return "", fmt.Errorf("installed plugin %s is invalid", pluginID)
		}
		files[path] = base64.StdEncoding.EncodeToString(raw)
		for _, widget := range p.Widgets {
			if widget.View == nil {
				continue
			}
			v := widget.View
			asset := filepath.Join("packages", v.PackageID, v.Version, v.Entry)
			bytes, err := os.ReadFile(filepath.Join(dir, asset))
			if err != nil {
				return "", err
			}
			files[asset] = base64.StdEncoding.EncodeToString(bytes)
		}
	}
	snapshot := pluginSnapshot{Version: 1, Root: id, Files: files}
	canonical, _ := json.Marshal(snapshot)
	sum := sha256.Sum256(canonical)
	snapshot.SHA256 = hex.EncodeToString(sum[:])
	raw, _ := json.MarshalIndent(snapshot, "", "  ")
	path := filepath.Join(snapshotPath(dir, id), strconv.FormatInt(time.Now().UnixNano(), 10)+".json")
	write := componentWrite{path: path, data: append(raw, '\n')}
	if err := write.preflight(dir); err != nil {
		return "", err
	}
	if err := write.commit(); err != nil {
		return "", err
	}
	return path, nil
}

// RollbackPluginInstall restores the latest verified SDK snapshot atomically.
// Locks and reverse dependencies are checked before any file is changed.
func RollbackPluginInstall(dir, id string) error {
	if !rePluginID.MatchString(id) {
		return errors.New("invalid plugin id")
	}
	paths, err := filepath.Glob(filepath.Join(snapshotPath(dir, id), "*.json"))
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return errors.New("no previous plugin version is available")
	}
	sort.Strings(paths)
	raw, err := os.ReadFile(paths[len(paths)-1])
	if err != nil {
		return err
	}
	var snapshot pluginSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return err
	}
	checksum := snapshot.SHA256
	snapshot.SHA256 = ""
	canonical, _ := json.Marshal(snapshot)
	sum := sha256.Sum256(canonical)
	if snapshot.Version != 1 || snapshot.Root != id || checksum != hex.EncodeToString(sum[:]) {
		return errors.New("plugin rollback snapshot is invalid or tampered")
	}
	decoded := make(map[string][]byte, len(snapshot.Files))
	manifests := make(map[string]Plugin)
	for rel, encoded := range snapshot.Files {
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.Clean(rel) != rel {
			return errors.New("rollback path escapes plugin directory")
		}
		data, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil {
			return err
		}
		decoded[rel] = data
		if strings.HasSuffix(rel, ".yaml") {
			p, err := ParseYAML(string(data))
			if err != nil || rel != p.ID+".yaml" {
				return errors.New("rollback plugin manifest is invalid")
			}
			manifests[p.ID] = p
		} else if rel != filepath.Join("component-locks", id+".json") && !strings.HasPrefix(rel, "packages"+string(filepath.Separator)) {
			return errors.New("rollback contains unexpected file")
		}
	}
	if _, ok := manifests[id]; !ok {
		return errors.New("rollback root manifest is missing")
	}
	for _, p := range manifests {
		assets := map[string]string{}
		for _, widget := range p.Widgets {
			if widget.View == nil {
				continue
			}
			key := widget.View.PackageID + "/" + widget.View.Version + "/" + widget.View.Entry
			data, ok := decoded[filepath.Join("packages", filepath.FromSlash(key))]
			if !ok {
				return fmt.Errorf("rollback asset %s is missing", key)
			}
			assets[key] = base64.StdEncoding.EncodeToString(data)
		}
		if _, err := ValidateWidgetPackageAssets(p, assets); err != nil {
			return err
		}
	}
	var oldLock ComponentLock
	removeCurrentLock := false
	if data, ok := decoded[filepath.Join("component-locks", id+".json")]; ok {
		if err := json.Unmarshal(data, &oldLock); err != nil {
			return err
		}
		lockDigest := oldLock.SHA256
		oldLock.SHA256 = ""
		canonical, _ := json.Marshal(oldLock)
		calculated := sha256.Sum256(canonical)
		if oldLock.Version != 1 || oldLock.Root != id || lockDigest != hex.EncodeToString(calculated[:]) {
			return errors.New("rollback lock is invalid")
		}
		oldLock.SHA256 = lockDigest
		for _, entry := range oldLock.Entries {
			if entry.Kind != "plugin" {
				continue
			}
			manifest, ok := decoded[entry.ID+".yaml"]
			if !ok {
				return fmt.Errorf("rollback dependency %s is missing", entry.ID)
			}
			digest := sha256.Sum256(manifest)
			if entry.Digest != hex.EncodeToString(digest[:]) || manifests[entry.ID].PackageVersion != entry.Version {
				return fmt.Errorf("rollback dependency %s does not match lock", entry.ID)
			}
		}
		if err := checkComponentDependents(dir, id, oldLock); err != nil {
			return err
		}
	} else if _, err := os.Stat(componentLockPath(dir, id)); err == nil {
		if err := checkComponentDependents(dir, id, ComponentLock{Root: id}); err != nil {
			return err
		}
		lockWrite := componentWrite{path: componentLockPath(dir, id)}
		if err := lockWrite.preflight(dir); err != nil {
			return err
		}
		removeCurrentLock = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	writes := make([]componentWrite, 0, len(snapshot.Files))
	for rel, data := range decoded {
		writes = append(writes, componentWrite{path: filepath.Join(dir, rel), data: data})
	}
	for i := range writes {
		if err := writes[i].preflight(dir); err != nil {
			return err
		}
	}
	sort.Slice(writes, func(i, j int) bool {
		a, b := writes[i].path, writes[j].path
		if strings.HasSuffix(a, ".json") != strings.HasSuffix(b, ".json") {
			return !strings.HasSuffix(a, ".json")
		}
		if strings.HasSuffix(a, id+".yaml") {
			return false
		}
		if strings.HasSuffix(b, id+".yaml") {
			return true
		}
		return a < b
	})
	committed := []componentWrite{}
	for _, write := range writes {
		if err := write.commit(); err != nil {
			for i := len(committed) - 1; i >= 0; i-- {
				committed[i].rollback()
			}
			return err
		}
		committed = append(committed, write)
	}
	if removeCurrentLock {
		if err := os.Remove(componentLockPath(dir, id)); err != nil {
			for i := len(committed) - 1; i >= 0; i-- {
				committed[i].rollback()
			}
			return err
		}
	}
	return nil
}

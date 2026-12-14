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
	"strings"

	"gopkg.in/yaml.v3"
)

type ComponentBundle struct {
	Candidate      PackageCandidate
	WidgetPackages map[string]string
}

// LoadComponentBundles reads installed manifests and an optional offline cache
// from component-cache/. Cache entries are inert until explicitly selected by
// an install plan. Package bytes must be present under the matching packages/
// directory; an absent or tampered file fails the install preflight.
func LoadComponentBundles(dir string) ([]ComponentBundle, error) {
	var out []ComponentBundle
	for _, location := range []struct{ path, origin string }{{dir, "installed"}, {filepath.Join(dir, "component-cache"), "offline-cache"}} {
		entries, err := os.ReadDir(location.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.IsDir() || (!strings.HasSuffix(entry.Name(), ".yaml") && !strings.HasSuffix(entry.Name(), ".yml")) {
				continue
			}
			path := filepath.Join(location.path, entry.Name())
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			p, err := LoadFile(path)
			if err != nil {
				return nil, err
			}
			if p.ComponentContractVersion != 1 {
				continue
			}
			if err = p.Validate(); err != nil {
				return nil, err
			}
			sum := sha256.Sum256(raw)
			bundle := ComponentBundle{Candidate: PackageCandidate{Plugin: p, Manifest: raw, ManifestSHA256: hex.EncodeToString(sum[:]), Origin: location.origin, Trust: "local"}, WidgetPackages: map[string]string{}}
			for _, widget := range p.Widgets {
				if widget.View == nil {
					continue
				}
				view := widget.View
				key := view.PackageID + "/" + view.Version + "/" + view.Entry
				bytes, err := os.ReadFile(filepath.Join(location.path, "packages", filepath.FromSlash(key)))
				if err != nil {
					return nil, fmt.Errorf("cached package %s: %w", key, err)
				}
				bundle.WidgetPackages[key] = base64.StdEncoding.EncodeToString(bytes)
			}
			out = append(out, bundle)
		}
	}
	return out, nil
}

type ComponentInstallPreview struct {
	Lock           ComponentLock `json:"lock"`
	NewPermissions []string      `json:"new_permissions,omitempty"`
	Changed        []string      `json:"changed,omitempty"`
}

func componentLockPath(dir, rootID string) string {
	return filepath.Join(dir, "component-locks", rootID+".json")
}

func ReadComponentLock(dir, rootID string) (ComponentLock, error) {
	if !rePluginID.MatchString(rootID) {
		return ComponentLock{}, errors.New("invalid plugin id")
	}
	raw, err := os.ReadFile(componentLockPath(dir, rootID))
	if err != nil {
		return ComponentLock{}, err
	}
	var lock ComponentLock
	if err = json.Unmarshal(raw, &lock); err != nil {
		return ComponentLock{}, err
	}
	checksum := lock.SHA256
	lock.SHA256 = ""
	canonical, _ := json.Marshal(lock)
	sum := sha256.Sum256(canonical)
	if checksum != hex.EncodeToString(sum[:]) || lock.Version != 1 || lock.Root != rootID {
		return ComponentLock{}, errors.New("component lock is invalid or tampered")
	}
	for _, entry := range lock.Entries {
		if entry.Kind != "plugin" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.ID+".yaml"))
		if err != nil {
			return ComponentLock{}, err
		}
		digest := sha256.Sum256(raw)
		if hex.EncodeToString(digest[:]) != entry.Digest {
			return ComponentLock{}, fmt.Errorf("installed plugin %s differs from component lock", entry.ID)
		}
	}
	lock.SHA256 = checksum
	return lock, nil
}

func PreviewComponentInstall(dir string, root ComponentBundle, catalog []ComponentBundle) (ComponentInstallPreview, error) {
	var err error
	root, err = normalizeComponentBundle(root)
	if err != nil {
		return ComponentInstallPreview{}, err
	}
	candidates := make([]PackageCandidate, 0, len(catalog))
	for _, bundle := range catalog {
		if bundle.Candidate.Plugin.ID == root.Candidate.Plugin.ID {
			continue
		}
		bundle, err = normalizeComponentBundle(bundle)
		if err != nil {
			return ComponentInstallPreview{}, err
		}
		candidates = append(candidates, bundle.Candidate)
	}
	lock, err := ResolveComponentLock(root.Candidate, candidates)
	if err != nil {
		return ComponentInstallPreview{}, err
	}
	old, err := ReadComponentLock(dir, lock.Root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ComponentInstallPreview{}, err
	}
	preview := ComponentInstallPreview{Lock: lock}
	oldEntries := map[string]ComponentLockEntry{}
	oldPermissions := map[string]bool{}
	for _, e := range old.Entries {
		oldEntries[e.Kind+":"+e.ID+"@"+e.Version] = e
		for _, permission := range e.Permissions {
			oldPermissions[e.ID+":"+permission] = true
		}
	}
	for _, e := range lock.Entries {
		key := e.Kind + ":" + e.ID + "@" + e.Version
		if prior, ok := oldEntries[key]; !ok || prior.Digest != e.Digest {
			preview.Changed = append(preview.Changed, key)
		}
		for _, permission := range e.Permissions {
			key := e.ID + ":" + permission
			if !oldPermissions[key] {
				preview.NewPermissions = append(preview.NewPermissions, key)
			}
		}
	}
	sort.Strings(preview.Changed)
	sort.Strings(preview.NewPermissions)
	preview.NewPermissions = dedupeStrings(preview.NewPermissions)
	return preview, nil
}

func normalizeComponentBundle(bundle ComponentBundle) (ComponentBundle, error) {
	if len(bundle.Candidate.Manifest) == 0 {
		raw, err := yaml.Marshal(bundle.Candidate.Plugin)
		if err != nil {
			return bundle, err
		}
		bundle.Candidate.Manifest = raw
	}
	if bundle.Candidate.ManifestSHA256 == "" {
		sum := sha256.Sum256(bundle.Candidate.Manifest)
		bundle.Candidate.ManifestSHA256 = hex.EncodeToString(sum[:])
	}
	return bundle, nil
}

// InstallComponentBundle resolves only verified local/cached bundles. Assets
// are staged first, and the root manifest is committed last. A failed commit
// restores prior files. The lock records exact versions and bytes for review.
func InstallComponentBundle(dir string, root ComponentBundle, catalog []ComponentBundle) (ComponentLock, error) {
	return installComponentBundleWithCommit(dir, root, catalog, func(write componentWrite) error { return write.commit() })
}

func installComponentBundleWithCommit(dir string, root ComponentBundle, catalog []ComponentBundle, commit func(componentWrite) error) (ComponentLock, error) {
	preview, err := PreviewComponentInstall(dir, root, catalog)
	if err != nil {
		return ComponentLock{}, err
	}
	lock := preview.Lock
	all := append(append([]ComponentBundle{}, catalog...), root)
	byVersion := map[string]ComponentBundle{}
	for _, bundle := range all {
		byVersion[bundle.Candidate.Plugin.ID+"@"+bundle.Candidate.Plugin.PackageVersion] = bundle
	}
	var writes []componentWrite
	for _, entry := range lock.Entries {
		if entry.Kind != "plugin" {
			continue
		}
		bundle, ok := byVersion[entry.ID+"@"+entry.Version]
		if !ok {
			return ComponentLock{}, fmt.Errorf("missing cached plugin %s@%s", entry.ID, entry.Version)
		}
		manifest := bundle.Candidate.Manifest
		if len(manifest) == 0 {
			manifest, err = yaml.Marshal(bundle.Candidate.Plugin)
			if err != nil {
				return ComponentLock{}, err
			}
		}
		if bundle.Candidate.ManifestSHA256 != "" {
			sum := sha256.Sum256(manifest)
			if hex.EncodeToString(sum[:]) != bundle.Candidate.ManifestSHA256 {
				return ComponentLock{}, fmt.Errorf("plugin %s manifest hash mismatch", entry.ID)
			}
		}
		assets, err := ValidateWidgetPackageAssets(bundle.Candidate.Plugin, bundle.WidgetPackages)
		if err != nil {
			return ComponentLock{}, err
		}
		for key, data := range assets {
			writes = append(writes, componentWrite{path: filepath.Join(dir, "packages", filepath.FromSlash(key)), data: data, immutable: true})
		}
		writes = append(writes, componentWrite{path: filepath.Join(dir, entry.ID+".yaml"), data: manifest})
	}
	lockBytes, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return ComponentLock{}, err
	}
	writes = append(writes, componentWrite{path: componentLockPath(dir, lock.Root), data: append(lockBytes, '\n')})
	// Never replace an installed version that another root has pinned.
	if err := checkComponentDependents(dir, lock.Root, lock); err != nil {
		return ComponentLock{}, err
	}
	// Validate every target and payload before writing anything.
	for i := range writes {
		if err := writes[i].preflight(dir); err != nil {
			return ComponentLock{}, err
		}
	}
	sort.SliceStable(writes, func(i, j int) bool {
		a, b := writes[i], writes[j]
		if a.immutable != b.immutable {
			return a.immutable
		}
		if strings.HasSuffix(a.path, ".json") != strings.HasSuffix(b.path, ".json") {
			return !strings.HasSuffix(a.path, ".json")
		}
		if a.path == filepath.Join(dir, lock.Root+".yaml") {
			return false
		}
		if b.path == filepath.Join(dir, lock.Root+".yaml") {
			return true
		}
		return a.path < b.path
	})
	committed := []componentWrite{}
	for _, write := range writes {
		if err := commit(write); err != nil {
			for i := len(committed) - 1; i >= 0; i-- {
				committed[i].rollback()
			}
			return ComponentLock{}, err
		}
		committed = append(committed, write)
	}
	return lock, nil
}

type componentWrite struct {
	path      string
	data      []byte
	immutable bool
	before    []byte
	existed   bool
}

func (w *componentWrite) preflight(root string) error {
	rel, err := filepath.Rel(root, w.path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("component package escapes plugin directory")
	}
	current := root
	for _, part := range strings.Split(filepath.Dir(rel), string(filepath.Separator)) {
		if part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("component package directory is not safe")
		}
	}
	info, err := os.Lstat(w.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("component target is not a regular file")
	}
	w.before, err = os.ReadFile(w.path)
	if err != nil {
		return err
	}
	w.existed = true
	if w.immutable && string(w.before) != string(w.data) {
		return fmt.Errorf("immutable component package changed: %s", rel)
	}
	return nil
}

func (w componentWrite) commit() error {
	if w.existed && string(w.before) == string(w.data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(w.path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(w.path), ".component-stage-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err = f.Write(w.data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), w.path)
}

func (w componentWrite) rollback() {
	if w.existed {
		_ = os.WriteFile(w.path, w.before, 0o600)
	} else {
		_ = os.Remove(w.path)
	}
}

func checkComponentDependents(dir, rootID string, next ComponentLock) error {
	files, err := filepath.Glob(filepath.Join(dir, "component-locks", "*.json"))
	if err != nil {
		return err
	}
	nextPlugins := map[string]ComponentLockEntry{}
	for _, entry := range next.Entries {
		if entry.Kind == "plugin" {
			nextPlugins[entry.ID] = entry
		}
	}
	for _, path := range files {
		otherID := strings.TrimSuffix(filepath.Base(path), ".json")
		if otherID == rootID {
			continue
		}
		lock, err := ReadComponentLock(dir, otherID)
		if err != nil {
			return err
		}
		for _, entry := range lock.Entries {
			if entry.Kind != "plugin" {
				continue
			}
			if replacement, ok := nextPlugins[entry.ID]; ok && (replacement.Version != entry.Version || replacement.Digest != entry.Digest) {
				return fmt.Errorf("plugin %s@%s is required by %s", entry.ID, entry.Version, otherID)
			}
		}
	}
	return nil
}

func UninstallComponentBundle(dir, rootID string) error {
	if !rePluginID.MatchString(rootID) {
		return errors.New("invalid plugin id")
	}
	if err := CheckComponentRemoval(dir, rootID); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, rootID+".yaml")); err != nil {
		return err
	}
	if err := os.Remove(componentLockPath(dir, rootID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// CheckComponentRemoval protects transitive packages even when they were
// installed only as dependencies and have no root lock of their own.
func CheckComponentRemoval(dir, rootID string) error {
	if !rePluginID.MatchString(rootID) {
		return errors.New("invalid plugin id")
	}
	files, err := filepath.Glob(filepath.Join(dir, "component-locks", "*.json"))
	if err != nil {
		return err
	}
	for _, path := range files {
		other := strings.TrimSuffix(filepath.Base(path), ".json")
		if other == rootID {
			continue
		}
		lock, err := ReadComponentLock(dir, other)
		if err != nil {
			return err
		}
		for _, entry := range lock.Entries {
			if entry.Kind == "plugin" && entry.ID == rootID {
				return fmt.Errorf("plugin %s is required by %s", rootID, other)
			}
		}
	}
	return nil
}

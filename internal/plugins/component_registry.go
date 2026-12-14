package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Component contract v1 describes components without granting executable code.
// Rendering third-party implementations belongs to the isolated package runtime.
type PackageDependency struct {
	ID      string `yaml:"id" json:"id"`
	Version string `yaml:"version" json:"version"`
}

type ComponentDefinition struct {
	ID            string                 `yaml:"id" json:"id"` // <plugin>/<component>
	Version       string                 `yaml:"version" json:"version"`
	InputSchema   map[string]any         `yaml:"input_schema,omitempty" json:"input_schema,omitempty"`
	OutputSchema  map[string]any         `yaml:"output_schema,omitempty" json:"output_schema,omitempty"`
	Events        []string               `yaml:"events,omitempty" json:"events,omitempty"`
	Actions       []string               `yaml:"actions,omitempty" json:"actions,omitempty"`
	Accessibility ComponentAccessibility `yaml:"accessibility" json:"accessibility"`
	Runtime       ComponentRuntime       `yaml:"runtime" json:"runtime"`
	Dependencies  []PackageDependency    `yaml:"dependencies,omitempty" json:"dependencies,omitempty"`
	Props         map[string]ParamSpec   `yaml:"props,omitempty" json:"props,omitempty"`
	Slots         []string               `yaml:"slots,omitempty" json:"slots,omitempty"`
	Root          *WidgetNode            `yaml:"root,omitempty" json:"root,omitempty"`
}

type ComponentAccessibility struct {
	Role          string `yaml:"role" json:"role"`
	LabelRequired bool   `yaml:"label_required,omitempty" json:"label_required,omitempty"`
	Keyboard      bool   `yaml:"keyboard" json:"keyboard"`
}

type ComponentRuntime struct {
	Kind           string   `yaml:"kind" json:"kind"` // builtin | declarative | sandbox
	MinHostVersion string   `yaml:"min_host_version,omitempty" json:"min_host_version,omitempty"`
	Permissions    []string `yaml:"permissions,omitempty" json:"permissions,omitempty"`
}

type PackageCandidate struct {
	Plugin         Plugin
	ManifestSHA256 string
	Manifest       []byte
	Origin         string
	Trust          string
}

type ComponentLock struct {
	Version int                  `json:"version"`
	Root    string               `json:"root"`
	Entries []ComponentLockEntry `json:"entries"`
	SHA256  string               `json:"sha256"`
}

type ComponentLockEntry struct {
	Kind        string   `json:"kind"`
	ID          string   `json:"id"`
	Version     string   `json:"version"`
	Digest      string   `json:"digest"`
	Origin      string   `json:"origin"`
	Trust       string   `json:"trust"`
	Permissions []string `json:"permissions,omitempty"`
	Requires    []string `json:"requires,omitempty"`
	RequiredBy  []string `json:"required_by,omitempty"`
}

var semverRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
var componentIDRE = regexp.MustCompile(`^[a-z][a-z0-9_-]*/[a-z][a-z0-9_-]*$`)

type semver [3]int

func parseSemver(raw string) (semver, error) {
	m := semverRE.FindStringSubmatch(raw)
	if m == nil {
		return semver{}, fmt.Errorf("invalid semantic version %q", raw)
	}
	var v semver
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return v, err
		}
		v[i] = n
	}
	return v, nil
}

func compareSemver(a, b semver) int {
	for i := range a {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

// Version ranges accept *, an exact x.y.z, ^x.y.z, or space-separated
// comparison clauses (>=x.y.z <y.y.z). No implicit upgrades occur: the
// resulting exact versions and digests are recorded in the lock.
func versionMatches(version, constraint string) (bool, error) {
	v, err := parseSemver(version)
	if err != nil {
		return false, err
	}
	constraint = strings.TrimSpace(constraint)
	if constraint == "*" {
		return true, nil
	}
	if strings.HasPrefix(constraint, "^") {
		base, err := parseSemver(strings.TrimPrefix(constraint, "^"))
		if err != nil {
			return false, err
		}
		upper := base
		if base[0] > 0 {
			upper[0]++
			upper[1], upper[2] = 0, 0
		} else if base[1] > 0 {
			upper[1]++
			upper[2] = 0
		} else {
			upper[2]++
		}
		return compareSemver(v, base) >= 0 && compareSemver(v, upper) < 0, nil
	}
	if exact, err := parseSemver(constraint); err == nil {
		return compareSemver(v, exact) == 0, nil
	}
	parts := strings.Fields(constraint)
	if len(parts) == 0 || len(parts) > 4 {
		return false, fmt.Errorf("invalid version range %q", constraint)
	}
	for _, part := range parts {
		op := ""
		for _, candidate := range []string{">=", "<=", ">", "<"} {
			if strings.HasPrefix(part, candidate) {
				op = candidate
				break
			}
		}
		if op == "" {
			return false, fmt.Errorf("invalid version range %q", constraint)
		}
		bound, err := parseSemver(strings.TrimPrefix(part, op))
		if err != nil {
			return false, err
		}
		cmp := compareSemver(v, bound)
		if (op == ">=" && cmp < 0) || (op == "<=" && cmp > 0) || (op == ">" && cmp <= 0) || (op == "<" && cmp >= 0) {
			return false, nil
		}
	}
	return true, nil
}

func validateComponentContract(p Plugin) error {
	hasContract := p.PackageVersion != "" || len(p.PluginDependencies) != 0 || len(p.Components) != 0
	for _, w := range p.Widgets {
		hasContract = hasContract || len(w.ComponentDependencies) != 0
	}
	if !hasContract && p.ComponentContractVersion == 0 {
		return nil
	}
	if p.ComponentContractVersion != 1 {
		return errors.New("component_contract_version must be 1 when component packages or dependencies are declared")
	}
	if _, err := parseSemver(p.PackageVersion); err != nil {
		return fmt.Errorf("package_version: %w", err)
	}
	if len(p.Components) > 32 || len(p.PluginDependencies) > 16 {
		return errors.New("component or plugin dependency limit exceeded")
	}
	validateDeps := func(deps []PackageDependency, component bool) error {
		if len(deps) > 16 {
			return errors.New("dependency limit exceeded")
		}
		for _, d := range deps {
			if component {
				if !componentIDRE.MatchString(d.ID) {
					return fmt.Errorf("invalid component dependency %q", d.ID)
				}
			} else if !rePluginID.MatchString(d.ID) {
				return fmt.Errorf("invalid plugin dependency %q", d.ID)
			}
			if _, err := versionMatches("0.0.0", d.Version); err != nil {
				return err
			}
		}
		return nil
	}
	if err := validateDeps(p.PluginDependencies, false); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, c := range p.Components {
		if !componentIDRE.MatchString(c.ID) || !strings.HasPrefix(c.ID, p.ID+"/") {
			return fmt.Errorf("component %q must be namespaced by plugin", c.ID)
		}
		if _, err := parseSemver(c.Version); err != nil {
			return err
		}
		key := c.ID + "@" + c.Version
		if seen[key] {
			return fmt.Errorf("duplicate component %q", key)
		}
		seen[key] = true
		if (c.Runtime.Kind != "sandbox" && c.Runtime.Kind != "declarative") || (c.Runtime.Kind == "declarative") != (c.Root != nil) {
			return fmt.Errorf("component %q requires a declarative tree or sandbox runtime", c.ID)
		}
		if c.Runtime.MinHostVersion != "" {
			if _, err := parseSemver(c.Runtime.MinHostVersion); err != nil {
				return err
			}
		}
		if c.Accessibility.Role == "" {
			return fmt.Errorf("component %q requires accessibility role", c.ID)
		}
		for _, schema := range []map[string]any{c.InputSchema, c.OutputSchema} {
			if len(schema) > 0 {
				data, err := json.Marshal(schema)
				if err != nil || len(data) > 8192 {
					return fmt.Errorf("component %q schema exceeds limit", c.ID)
				}
			}
		}
		for _, names := range [][]string{c.Events, c.Actions, c.Runtime.Permissions} {
			if len(names) > 16 {
				return fmt.Errorf("component %q metadata exceeds limit", c.ID)
			}
			for _, name := range names {
				if !reToolName.MatchString(name) {
					return fmt.Errorf("invalid component metadata %q", name)
				}
			}
		}
		if err := validateDeps(c.Dependencies, true); err != nil {
			return err
		}
		if err := validateCompositeTemplate(c); err != nil {
			return err
		}
	}
	for _, w := range p.Widgets {
		if err := validateDeps(w.ComponentDependencies, true); err != nil {
			return fmt.Errorf("widget %q: %w", w.ID, err)
		}
	}
	return nil
}

func builtinComponent(id string) (ComponentDefinition, bool) {
	name := strings.TrimPrefix(id, "builtin/")
	if !strings.HasPrefix(id, "builtin/") || !widgetTypes[name] {
		return ComponentDefinition{}, false
	}
	return ComponentDefinition{ID: id, Version: "1.0.0", Accessibility: ComponentAccessibility{Role: name, Keyboard: true}, Runtime: ComponentRuntime{Kind: "builtin"}}, true
}

// ResolveComponentLock resolves from an explicit catalog of installed or
// already verified cached candidates. It never downloads or trusts a new
// version implicitly. Component versions may coexist; plugin versions may not.
func ResolveComponentLock(root PackageCandidate, catalog []PackageCandidate) (ComponentLock, error) {
	if err := root.Plugin.Validate(); err != nil {
		return ComponentLock{}, err
	}
	if root.Plugin.ComponentContractVersion == 0 {
		return ComponentLock{Version: 1, Root: root.Plugin.ID}, nil
	}
	all := append(append([]PackageCandidate{}, catalog...), root)
	seenPackages := map[string]string{}
	for _, candidate := range all {
		key := candidate.Plugin.ID + "@" + candidate.Plugin.PackageVersion
		digest := candidate.ManifestSHA256
		if digest == "" {
			data, _ := json.Marshal(candidate.Plugin)
			sum := sha256.Sum256(data)
			digest = hex.EncodeToString(sum[:])
		}
		if prior, ok := seenPackages[key]; ok && prior != digest {
			return ComponentLock{}, fmt.Errorf("conflicting package bytes for %s", key)
		}
		seenPackages[key] = digest
	}
	selected := map[string]PackageCandidate{}
	entries := map[string]*ComponentLockEntry{}
	visiting := map[string]bool{}
	visited := map[string]bool{}
	var visitPlugin func(PackageCandidate) error
	var visitComponent func(PackageDependency, string) error
	choosePlugin := func(dep PackageDependency) (PackageCandidate, error) {
		if chosen, ok := selected[dep.ID]; ok {
			matches, err := versionMatches(chosen.Plugin.PackageVersion, dep.Version)
			if err != nil || !matches {
				return PackageCandidate{}, fmt.Errorf("incompatible plugin dependency %s %s", dep.ID, dep.Version)
			}
			return chosen, nil
		}
		candidates := []PackageCandidate{}
		for _, c := range all {
			if c.Plugin.ID == dep.ID {
				matches, err := versionMatches(c.Plugin.PackageVersion, dep.Version)
				if err != nil {
					return PackageCandidate{}, err
				}
				if matches {
					candidates = append(candidates, c)
				}
			}
		}
		if len(candidates) == 0 {
			return PackageCandidate{}, fmt.Errorf("missing plugin dependency %s %s", dep.ID, dep.Version)
		}
		sort.Slice(candidates, func(i, j int) bool {
			a, _ := parseSemver(candidates[i].Plugin.PackageVersion)
			b, _ := parseSemver(candidates[j].Plugin.PackageVersion)
			return compareSemver(a, b) > 0
		})
		return candidates[0], nil
	}
	visitPlugin = func(c PackageCandidate) error {
		id := "plugin:" + c.Plugin.ID
		if visiting[id] {
			return fmt.Errorf("dependency cycle at %s", id)
		}
		if visited[id] {
			return nil
		}
		if err := c.Plugin.Validate(); err != nil {
			return err
		}
		if c.ManifestSHA256 != "" {
			if len(c.Manifest) == 0 {
				return fmt.Errorf("plugin %s has no bytes for pinned manifest", c.Plugin.ID)
			}
			sum := sha256.Sum256(c.Manifest)
			if hex.EncodeToString(sum[:]) != c.ManifestSHA256 {
				return fmt.Errorf("plugin %s manifest hash mismatch", c.Plugin.ID)
			}
		}
		if len(c.Manifest) > 0 {
			parsed, err := ParseYAML(string(c.Manifest))
			if err != nil {
				return fmt.Errorf("plugin %s manifest is invalid: %w", c.Plugin.ID, err)
			}
			parsed.SourcePath, c.Plugin.SourcePath = "", ""
			actual, _ := json.Marshal(parsed)
			expected, _ := json.Marshal(c.Plugin)
			if string(actual) != string(expected) {
				return fmt.Errorf("plugin %s manifest content does not match candidate", c.Plugin.ID)
			}
		}
		if c.Plugin.ComponentContractVersion != 1 {
			return fmt.Errorf("plugin %s does not declare component contract v1", c.Plugin.ID)
		}
		if prior, ok := selected[c.Plugin.ID]; ok && prior.Plugin.PackageVersion != c.Plugin.PackageVersion {
			return fmt.Errorf("incompatible plugin versions for %s", c.Plugin.ID)
		}
		selected[c.Plugin.ID] = c
		visiting[id] = true
		entry := &ComponentLockEntry{Kind: "plugin", ID: c.Plugin.ID, Version: c.Plugin.PackageVersion, Digest: c.ManifestSHA256, Origin: c.Origin, Trust: c.Trust, Permissions: pluginPermissions(c.Plugin)}
		if entry.Digest == "" {
			data, _ := json.Marshal(c.Plugin)
			sum := sha256.Sum256(data)
			entry.Digest = hex.EncodeToString(sum[:])
		}
		entries[id] = entry
		for _, dep := range c.Plugin.PluginDependencies {
			next, err := choosePlugin(dep)
			if err != nil {
				return err
			}
			entry.Requires = append(entry.Requires, "plugin:"+dep.ID)
			if err = visitPlugin(next); err != nil {
				return err
			}
		}
		for _, w := range c.Plugin.Widgets {
			for _, dep := range w.ComponentDependencies {
				if err := visitComponent(dep, id); err != nil {
					return err
				}
			}
		}
		for _, component := range c.Plugin.Components {
			if err := visitComponent(PackageDependency{ID: component.ID, Version: component.Version}, id); err != nil {
				return err
			}
		}
		visiting[id] = false
		visited[id] = true
		return nil
	}
	visitComponent = func(dep PackageDependency, parent string) error {
		var chosen ComponentDefinition
		var owner PackageCandidate
		found := false
		if builtin, ok := builtinComponent(dep.ID); ok {
			matches, err := versionMatches(builtin.Version, dep.Version)
			if err != nil {
				return err
			}
			if matches {
				chosen = builtin
				found = true
				owner = PackageCandidate{Origin: "builtin", Trust: "builtin"}
			}
		}
		if !found {
			for _, c := range all {
				if selectedOwner, ok := selected[c.Plugin.ID]; ok && selectedOwner.Plugin.PackageVersion != c.Plugin.PackageVersion {
					continue
				}
				for _, definition := range c.Plugin.Components {
					if definition.ID != dep.ID {
						continue
					}
					matches, err := versionMatches(definition.Version, dep.Version)
					if err != nil {
						return err
					}
					if !matches {
						continue
					}
					if !found {
						chosen, owner, found = definition, c, true
					} else {
						a, _ := parseSemver(definition.Version)
						b, _ := parseSemver(chosen.Version)
						if compareSemver(a, b) > 0 {
							chosen, owner = definition, c
						}
					}
				}
			}
		}
		if !found {
			return fmt.Errorf("missing component dependency %s %s", dep.ID, dep.Version)
		}
		id := "component:" + chosen.ID + "@" + chosen.Version
		if visiting[id] {
			return fmt.Errorf("dependency cycle at %s", id)
		}
		if parent != "" {
			if e := entries[parent]; e != nil {
				e.Requires = append(e.Requires, id)
			}
		}
		if visited[id] {
			return nil
		}
		if owner.Plugin.ID != "" && !visiting["plugin:"+owner.Plugin.ID] && !visited["plugin:"+owner.Plugin.ID] {
			selectedOwner, err := choosePlugin(PackageDependency{ID: owner.Plugin.ID, Version: owner.Plugin.PackageVersion})
			if err != nil {
				return err
			}
			if err := visitPlugin(selectedOwner); err != nil {
				return err
			}
			if visited[id] {
				return nil
			}
		}
		visiting[id] = true
		entry := &ComponentLockEntry{Kind: "component", ID: chosen.ID, Version: chosen.Version, Origin: owner.Origin, Trust: owner.Trust, Permissions: append([]string{}, chosen.Runtime.Permissions...)}
		data, _ := json.Marshal(chosen)
		sum := sha256.Sum256(data)
		entry.Digest = hex.EncodeToString(sum[:])
		entries[id] = entry
		for _, child := range chosen.Dependencies {
			if err := visitComponent(child, id); err != nil {
				return err
			}
		}
		visiting[id] = false
		visited[id] = true
		return nil
	}
	if err := visitPlugin(root); err != nil {
		return ComponentLock{}, err
	}
	for id, e := range entries {
		sort.Strings(e.Requires)
		e.Requires = dedupeStrings(e.Requires)
		for _, target := range e.Requires {
			if child := entries[target]; child != nil {
				child.RequiredBy = append(child.RequiredBy, id)
			}
		}
	}
	lock := ComponentLock{Version: 1, Root: root.Plugin.ID}
	for _, e := range entries {
		sort.Strings(e.RequiredBy)
		e.RequiredBy = dedupeStrings(e.RequiredBy)
		lock.Entries = append(lock.Entries, *e)
	}
	sort.Slice(lock.Entries, func(i, j int) bool {
		a, b := lock.Entries[i], lock.Entries[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Version < b.Version
	})
	data, _ := json.Marshal(lock)
	sum := sha256.Sum256(data)
	lock.SHA256 = hex.EncodeToString(sum[:])
	return lock, nil
}

func dedupeStrings(values []string) []string {
	if len(values) < 2 {
		return values
	}
	out := values[:1]
	for _, v := range values[1:] {
		if v != out[len(out)-1] {
			out = append(out, v)
		}
	}
	return out
}

func pluginPermissions(p Plugin) []string {
	permissions := []string{}
	for _, tool := range p.Tools {
		access := "mutation"
		if tool.ReadOnly && !tool.Dangerous {
			access = "read"
		}
		permissions = append(permissions, "tool:"+tool.Name+":"+access)
	}
	for _, widget := range p.Widgets {
		for _, source := range widget.Sources {
			if source.Event != nil {
				permissions = append(permissions, "event:"+widget.ID+"/"+source.ID+":"+source.Event.Adapter)
			}
		}
	}
	switch p.Kind {
	case "command":
		permissions = append(permissions, "runtime:host-command")
	case "http":
		permissions = append(permissions, "runtime:http")
	case "mcp":
		permissions = append(permissions, "runtime:mcp")
	}
	sort.Strings(permissions)
	return dedupeStrings(permissions)
}

// Dependents returns exact lock references that prevent removal of a package.
func (l ComponentLock) Dependents(id string) []string {
	for _, e := range l.Entries {
		key := e.Kind + ":" + e.ID
		if e.Kind == "component" {
			key += "@" + e.Version
		}
		if key == id {
			return append([]string{}, e.RequiredBy...)
		}
	}
	return nil
}

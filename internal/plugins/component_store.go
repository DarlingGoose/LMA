package plugins

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ComponentDependencyBundles finds published candidates for the root's
// transitive package IDs. It sends a bounded set to the connector, which
// resolves them alongside its installed and offline-cached candidates.
func (s Store) ComponentDependencyBundles(ctx context.Context, root Plugin) ([]RemoteComponentBundle, error) {
	if s.DB == nil {
		return nil, errors.New("plugin store unavailable")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT slug FROM lma_plugin_store WHERE yaml_manifest LIKE '%component_contract_version:%' ORDER BY slug LIMIT 129`)
	if err != nil {
		return nil, err
	}
	var slugs []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			rows.Close()
			return nil, err
		}
		slugs = append(slugs, slug)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(slugs) > 128 {
		return nil, errors.New("component store candidate limit exceeded")
	}
	type item struct {
		store  StorePlugin
		plugin Plugin
	}
	candidates := map[string][]item{}
	for _, slug := range slugs {
		stored, err := s.GetBySlug(ctx, slug)
		if err != nil {
			return nil, err
		}
		p, err := ParseYAML(stored.YAMLManifest)
		if err != nil {
			return nil, fmt.Errorf("stored component %s is invalid: %w", slug, err)
		}
		if p.ComponentContractVersion == 1 {
			candidates[p.ID] = append(candidates[p.ID], item{store: stored, plugin: p})
		}
	}
	needed := map[string]bool{}
	addDeps := func(p Plugin) {
		for _, dep := range p.PluginDependencies {
			needed[dep.ID] = true
		}
		for _, w := range p.Widgets {
			for _, dep := range w.ComponentDependencies {
				needed[strings.SplitN(dep.ID, "/", 2)[0]] = true
			}
		}
		for _, c := range p.Components {
			for _, dep := range c.Dependencies {
				needed[strings.SplitN(dep.ID, "/", 2)[0]] = true
			}
		}
	}
	addDeps(root)
	selected := map[string]item{}
	for changed := true; changed; {
		changed = false
		ids := make([]string, 0, len(needed))
		for id := range needed {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			if id == root.ID || id == "builtin" {
				continue
			}
			for _, candidate := range candidates[id] {
				key := candidate.plugin.ID + "@" + candidate.plugin.PackageVersion
				if _, ok := selected[key]; ok {
					continue
				}
				if len(selected) >= 16 {
					return nil, errors.New("component dependency candidate limit exceeded")
				}
				selected[key] = candidate
				addDeps(candidate.plugin)
				changed = true
			}
		}
	}
	keys := make([]string, 0, len(selected))
	for key := range selected {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]RemoteComponentBundle, 0, len(keys))
	size := 0
	for _, key := range keys {
		item := selected[key]
		bundle := RemoteComponentBundle{YAMLManifest: item.store.YAMLManifest, ManifestSHA256: item.store.ManifestSHA256, WidgetPackages: item.store.WidgetPackages, Origin: "store:" + item.store.Slug, Trust: item.store.TrustTier}
		size += len(bundle.YAMLManifest)
		for k, v := range bundle.WidgetPackages {
			size += len(k) + len(v)
		}
		if size > 3<<20 {
			return nil, errors.New("component dependency payload exceeds limit")
		}
		out = append(out, bundle)
	}
	return out, nil
}

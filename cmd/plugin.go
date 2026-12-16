package cmd

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/spf13/cobra"
)

func resolvePluginsDirFlag(cmd *cobra.Command) (string, error) {
	dir, _ := cmd.Flags().GetString("dir")
	if strings.TrimSpace(dir) != "" {
		return expandUserPath(dir)
	}
	return plugins.DefaultPluginsDir()
}

func newPluginCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plugin",
		Short: "Manage local YAML plugins (MCP, command, HTTP, skill) in ~/.config/lma/plugins/",
		Long:  "List, install, scaffold, enable, disable, validate, or remove local YAML plugins in ~/.config/lma/plugins/. Plugins are auto-loaded by `lma connect`.",
	}
	cmd.AddCommand(
		newPluginListCommand(),
		newPluginSearchCommand(),
		newPluginInstallCommand(),
		newPluginPublishCommand(),
		newPluginInitCommand(),
		newPluginToggleCommand("enable", true),
		newPluginToggleCommand("disable", false),
		newPluginRemoveCommand(),
		newPluginValidateCommand(),
		newPluginTestCommand(),
		newPluginPreviewCommand(),
		newPluginDoctorCommand(),
		newPluginRollbackCommand(),
		newPluginComponentRevocationCommand("revoke-component", true),
		newPluginComponentRevocationCommand("restore-component", false),
		newPluginAuthCommand(),
	)
	return cmd
}

func newPluginComponentRevocationCommand(use string, revoke bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   use + " <component-id>@<version>",
		Short: "Change local declarative component availability",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := resolvePluginsDirFlag(cmd)
			if err != nil {
				return err
			}
			id, version, ok := strings.Cut(args[0], "@")
			if !ok {
				return errors.New("expected <component-id>@<version>")
			}
			if err := plugins.SetComponentRevocation(dir, id, version, revoke); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated component %s@%s; refresh the connector to update widgets.\n", id, version)
			return nil
		},
	}
	cmd.Flags().String("dir", "", "override plugins directory")
	return cmd
}

func newPluginListCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List installed plugins and built-in presets",
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := resolvePluginsDirFlag(cmd)
			if err != nil {
				return err
			}
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
			res := plugins.LoadDir(dir, logger)

			fmt.Fprintf(cmd.OutOrStdout(), "Plugins directory: %s\n", dir)
			fmt.Fprintf(cmd.OutOrStdout(), "Loaded %d of %d enabled plugins", len(res.Plugins), res.Total)
			if len(res.Errors) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), " (%d failed)", len(res.Errors))
			}
			if res.Skipped > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), " (%d disabled)", res.Skipped)
			}
			fmt.Fprintln(cmd.OutOrStdout())

			if len(res.Plugins) > 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "\nEnabled plugins:")
				for _, p := range res.Plugins {
					extra := p.Kind
					if p.Kind == "command" {
						extra = fmt.Sprintf("command, %d tools", len(p.Tools))
					} else if p.Kind == "mcp" {
						extra = fmt.Sprintf("mcp/%s", p.Transport)
					}
					fmt.Fprintf(cmd.OutOrStdout(), "  - %-16s (%s) — %s\n", p.ID, extra, p.DisplayName())
				}
			}

			if len(res.Errors) > 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "\nFailed plugins:")
				for _, e := range res.Errors {
					fmt.Fprintf(cmd.OutOrStdout(), "  ! %s: %v\n", filepath.Base(e.Path), e.Err)
				}
			}

			fmt.Fprintln(cmd.OutOrStdout(), "\nBuilt-in presets (install with `lma plugin install <name>`):")
			for _, preset := range plugins.BuiltinPresets() {
				fmt.Fprintf(cmd.OutOrStdout(), "  - %-16s (%s) — %s\n", preset.ID, preset.Kind, preset.Description)
			}
			return nil
		},
	}
	cmd.Flags().String("dir", "", "override plugins directory")
	return cmd
}

func resolvePluginStoreAuth(cmd *cobra.Command) (string, string, error) {
	configPath, credPath, err := configFiles()
	if err != nil {
		return "", "", err
	}
	profiles, err := loadProfiles(configPath)
	if err != nil {
		return "", "", err
	}
	serverFlag, _ := cmd.Flags().GetString("server")
	profileFlag, _ := cmd.Flags().GetString("profile")
	serverURL, profile, err := resolveServerURL(serverFlag, os.Getenv("LMA_SERVER_URL"), profileFlag, profiles)
	if err != nil {
		return "", "", err
	}
	cred, err := loadBoundCredential(credPath, profile, serverURL)
	if err != nil {
		return "", "", err
	}
	return strings.TrimRight(serverURL, "/"), cred.AccessToken, nil
}

func newPluginSearchCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search the LMA Plugin Store (sortable by popular or new, filterable by tag)",
		RunE: func(cmd *cobra.Command, args []string) error {
			serverURL, token, err := resolvePluginStoreAuth(cmd)
			if err != nil {
				return err
			}
			q := url.Values{}
			if len(args) > 0 {
				q.Set("q", strings.Join(args, " "))
			}
			if sortBy, _ := cmd.Flags().GetString("sort"); sortBy != "" {
				q.Set("sort", sortBy)
			}
			if tag, _ := cmd.Flags().GetString("tag"); tag != "" {
				q.Set("tag", tag)
			}
			if capability, _ := cmd.Flags().GetString("capability"); capability != "" {
				q.Set("capability", capability)
			}
			if kind, _ := cmd.Flags().GetString("kind"); kind != "" {
				q.Set("kind", kind)
			}

			req, err := http.NewRequestWithContext(cmd.Context(), http.MethodGet, serverURL+"/v1/plugins/store?"+q.Encode(), nil)
			if err != nil {
				return err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", serverURL)
			req.Header.Set("Authorization", "Bearer "+token)
			cli := &http.Client{Timeout: 15 * time.Second}
			resp, err := cli.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				return fmt.Errorf("store search failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
			}
			var out struct {
				Plugins []plugins.StorePlugin `json:"plugins"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				return err
			}
			if len(out.Plugins) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No plugins found matching your query.")
				return nil
			}
			for _, p := range out.Plugins {
				fmt.Fprintf(cmd.OutOrStdout(), "%-18s [%s] (%s, %d installs) by @%s\n  %s\n  tags: %s · capabilities: %s  |  install: lma plugin install store:%s\n",
					p.Slug, strings.ToUpper(p.TrustTier), p.Kind, p.InstallCount, p.AuthorUsername,
					p.Description, strings.Join(p.Tags, ", "), strings.Join(p.Capabilities, ", "), p.Slug)
			}
			return nil
		},
	}
	cmd.Flags().String("sort", "popular", "sort order: popular|new")
	cmd.Flags().String("tag", "", "filter by tag")
	cmd.Flags().String("capability", "", "filter by derived capability")
	cmd.Flags().String("kind", "", "filter by kind: mcp|command")
	cmd.Flags().String("server", "", "LMA server URL override")
	cmd.Flags().String("profile", "", "named server profile")
	return cmd
}

func newPluginPublishCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "publish <yaml-file|package-directory>",
		Short: "Publish a local plugin or modular package to the LMA Plugin Store",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			absFile, err := expandUserPath(args[0])
			if err != nil {
				return err
			}
			var rawBytes []byte
			var packageBundle *plugins.SDKPackage
			if info, statErr := os.Stat(absFile); statErr == nil && info.IsDir() {
				pkg, err := plugins.LoadSDKPackage(absFile)
				if err != nil {
					return err
				}
				packageBundle = &pkg
				rawBytes = pkg.Root.Candidate.Manifest
			} else {
				rawBytes, err = os.ReadFile(absFile)
				if err != nil {
					return err
				}
			}
			p, err := plugins.ParseYAML(string(rawBytes))
			if err != nil {
				return err
			}
			if err := plugins.CheckNoEmbeddedSecrets(p); err != nil {
				return err
			}
			slug, _ := cmd.Flags().GetString("slug")
			if strings.TrimSpace(slug) == "" {
				slug = strings.ToLower(p.ID)
			}
			tags, _ := cmd.Flags().GetStringSlice("tag")
			packages := map[string]string{}
			var dependencies []plugins.StoreDependencyBundle
			var widgetPreviews map[string]map[string]any
			if packageBundle != nil {
				packages = packageBundle.Root.WidgetPackages
				widgetPreviews = packageBundle.WidgetFixtures()
				for _, bundle := range packageBundle.Dependencies {
					dependencies = append(dependencies, plugins.StoreDependencyBundle{YAMLManifest: string(bundle.Candidate.Manifest), ManifestSHA256: bundle.Candidate.ManifestSHA256, WidgetPackages: bundle.WidgetPackages})
				}
			}
			for _, widget := range p.Widgets {
				if widget.View == nil {
					continue
				}
				if packageBundle != nil {
					continue
				}
				view := widget.View
				key := view.PackageID + "/" + view.Version + "/" + view.Entry
				asset, err := os.ReadFile(filepath.Join(filepath.Dir(absFile), "packages", filepath.FromSlash(key)))
				if err != nil {
					return fmt.Errorf("read widget package %s: %w", key, err)
				}
				packages[key] = base64.StdEncoding.EncodeToString(asset)
			}
			if _, err := plugins.ValidateWidgetPackageAssets(p, packages); err != nil {
				return err
			}
			if len(dependencies) > 0 {
				if err := plugins.ValidateStoreDependencyBundles(p, string(rawBytes), dependencies); err != nil {
					return err
				}
			}
			serverURL, token, err := resolvePluginStoreAuth(cmd)
			if err != nil {
				return err
			}
			body, _ := json.Marshal(map[string]any{
				"slug":               slug,
				"name":               p.DisplayName(),
				"description":        p.Description,
				"tags":               tags,
				"yaml_manifest":      string(rawBytes),
				"widget_packages":    packages,
				"widget_previews":    widgetPreviews,
				"dependency_bundles": dependencies,
			})
			req, err := http.NewRequestWithContext(cmd.Context(), http.MethodPost, serverURL+"/v1/plugins/store", bytes.NewReader(body))
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", serverURL)
			cli := &http.Client{Timeout: 15 * time.Second}
			resp, err := cli.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				return fmt.Errorf("publish failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
			}
			var pub plugins.StorePlugin
			_ = json.NewDecoder(resp.Body).Decode(&pub)
			fmt.Fprintf(cmd.OutOrStdout(), "Published %q [%s] to Plugin Store (sha256: %s)\n", pub.Slug, pub.TrustTier, pub.ManifestSHA256[:12])
			return nil
		},
	}
	cmd.Flags().String("slug", "", "store slug (defaults to plugin id)")
	cmd.Flags().StringSlice("tag", nil, "tags to attach (repeatable)")
	cmd.Flags().String("server", "", "LMA server URL override")
	cmd.Flags().String("profile", "", "named server profile")
	return cmd
}

func newPluginInstallCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install <preset|store:slug|yaml-file>",
		Short: "Install a built-in preset, Plugin Store entry (with pre-install review), or local YAML plugin",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := resolvePluginsDirFlag(cmd)
			if err != nil {
				return err
			}
			target := strings.TrimSpace(args[0])
			autoYes, _ := cmd.Flags().GetBool("yes")
			if packagePath, pathErr := expandUserPath(target); pathErr == nil {
				if info, statErr := os.Stat(packagePath); statErr == nil && info.IsDir() {
					return installLocalSDKPackage(cmd, dir, packagePath, autoYes)
				}
			}

			// Store install: explicit `store:<slug>` or fallback if not a preset and not an existing file.
			isStore := strings.HasPrefix(strings.ToLower(target), "store:")
			storeSlug := strings.TrimPrefix(target, "store:")
			if !isStore {
				isPreset := false
				for _, preset := range plugins.BuiltinPresets() {
					if strings.EqualFold(preset.ID, target) {
						isPreset = true
						break
					}
				}
				if !isPreset && !fileExists(target) {
					if abs, aerr := expandUserPath(target); aerr != nil || !fileExists(abs) {
						isStore = true
						storeSlug = target
					}
				}
			}

			if isStore {
				serverURL, token, err := resolvePluginStoreAuth(cmd)
				if err != nil {
					return err
				}
				cli := &http.Client{Timeout: 15 * time.Second}
				req, err := http.NewRequestWithContext(cmd.Context(), http.MethodGet, serverURL+"/v1/plugins/store/"+url.PathEscape(storeSlug), nil)
				if err != nil {
					return err
				}
				req.Header.Set("Authorization", "Bearer "+token)
				resp, err := cli.Do(req)
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
					return fmt.Errorf("fetch store plugin %q failed (%d): %s", storeSlug, resp.StatusCode, strings.TrimSpace(string(raw)))
				}
				var sp plugins.StorePlugin
				if err := json.NewDecoder(resp.Body).Decode(&sp); err != nil {
					return err
				}
				p, err := plugins.ParseYAML(sp.YAMLManifest)
				if err != nil {
					return fmt.Errorf("store plugin manifest is invalid: %w", err)
				}
				var componentCatalog []plugins.ComponentBundle
				componentRoot := plugins.ComponentBundle{Candidate: plugins.PackageCandidate{Plugin: p, Manifest: []byte(sp.YAMLManifest), ManifestSHA256: sp.ManifestSHA256, Origin: "store:" + sp.Slug, Trust: sp.TrustTier}, WidgetPackages: sp.WidgetPackages}
				if p.ComponentContractVersion == 1 {
					componentCatalog, err = plugins.LoadComponentBundles(dir)
					if err != nil {
						return err
					}
					if len(sp.DependencyBundles) > 0 {
						if err := plugins.ValidateStoreDependencyBundles(p, sp.YAMLManifest, sp.DependencyBundles); err != nil {
							return err
						}
						for _, dependency := range sp.DependencyBundles {
							parsed, err := plugins.ParseYAML(dependency.YAMLManifest)
							if err != nil {
								return err
							}
							componentCatalog = append(componentCatalog, plugins.ComponentBundle{Candidate: plugins.PackageCandidate{Plugin: parsed, Manifest: []byte(dependency.YAMLManifest), ManifestSHA256: dependency.ManifestSHA256, Origin: "store:" + sp.Slug, Trust: sp.TrustTier}, WidgetPackages: dependency.WidgetPackages})
						}
					}
					preview, err := plugins.PreviewComponentInstall(dir, componentRoot, componentCatalog)
					if err != nil {
						return err
					}
					printComponentInstallPreview(cmd.OutOrStdout(), preview)
				}

				fmt.Fprintf(cmd.OutOrStdout(), "\n=== Plugin Review Before Installing ===\n")
				fmt.Fprintf(cmd.OutOrStdout(), "Name     : %s (%s)\n", sp.Name, sp.Slug)
				fmt.Fprintf(cmd.OutOrStdout(), "Author   : @%s\n", sp.AuthorUsername)
				fmt.Fprintf(cmd.OutOrStdout(), "Trust    : %s\n", strings.ToUpper(sp.TrustTier))
				fmt.Fprintf(cmd.OutOrStdout(), "Installs : %d\n", sp.InstallCount)
				fmt.Fprintf(cmd.OutOrStdout(), "SHA-256  : %s\n", sp.ManifestSHA256)
				if sp.TrustTier == plugins.TrustCommunity {
					fmt.Fprintln(cmd.OutOrStdout(), "WARNING  : Community-published plugin. Review every command, argument, URL, and env var below before installing.")
				}
				fmt.Fprintf(cmd.OutOrStdout(), "\n--- Manifest YAML ---\n%s\n---------------------\n", strings.TrimSpace(sp.YAMLManifest))

				if !autoYes {
					reader := bufio.NewReader(cmd.InOrStdin())
					ans, perr := promptLine(cmd.Context(), reader, cmd.OutOrStdout(), fmt.Sprintf("Install %q to %s? [y/N]: ", p.ID, filepath.Join(dir, p.ID+".yaml")))
					if perr != nil {
						return perr
					}
					if strings.ToLower(strings.TrimSpace(ans)) != "y" && strings.ToLower(strings.TrimSpace(ans)) != "yes" {
						fmt.Fprintln(cmd.OutOrStdout(), "Install canceled.")
						return nil
					}
				}

				skipDepCheck, _ := cmd.Flags().GetBool("skip-dep-check")
				if !skipDepCheck {
					if missing := plugins.CheckDependencies(p); len(missing) > 0 {
						return plugins.FormatMissingDependenciesError(missing)
					}
				}

				destPath := filepath.Join(dir, p.ID+".yaml")
				if _, err := plugins.SnapshotPluginInstall(dir, p.ID); err != nil {
					return fmt.Errorf("save previous plugin version: %w", err)
				}
				if p.ComponentContractVersion == 1 {
					if _, err := plugins.InstallComponentBundle(dir, componentRoot, componentCatalog); err != nil {
						return err
					}
				} else {
					if err := plugins.InstallWidgetPackageAssets(dir, p, sp.WidgetPackages); err != nil {
						return err
					}
					if err := plugins.SaveFile(destPath, p); err != nil {
						return err
					}
				}
				// Record unique install on server (best-effort).
				recReq, _ := http.NewRequestWithContext(cmd.Context(), http.MethodPost, serverURL+"/v1/plugins/store/"+url.PathEscape(sp.Slug)+"/install", nil)
				if recReq != nil {
					recReq.Header.Set("Authorization", "Bearer "+token)
					if rresp, rerr := cli.Do(recReq); rerr == nil {
						rresp.Body.Close()
					}
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Installed store plugin %q to %s.\n", p.ID, destPath)
				return nil
			}

			var p plugins.Plugin
			foundPreset := false
			for _, preset := range plugins.BuiltinPresets() {
				if strings.EqualFold(preset.ID, target) {
					p = preset
					foundPreset = true
					break
				}
			}

			if !foundPreset {
				absFile, err := expandUserPath(target)
				if err != nil {
					return err
				}
				loaded, err := plugins.LoadFile(absFile)
				if err != nil {
					return fmt.Errorf("load plugin %s: %w", absFile, err)
				}
				p = loaded
			}

			if err := p.Validate(); err != nil {
				return fmt.Errorf("invalid plugin: %w", err)
			}
			if p.ComponentContractVersion == 1 {
				catalog, err := plugins.LoadComponentBundles(dir)
				if err != nil {
					return err
				}
				root := plugins.ComponentBundle{Candidate: plugins.PackageCandidate{Plugin: p, Origin: "local", Trust: "local"}}
				preview, err := plugins.PreviewComponentInstall(dir, root, catalog)
				if err != nil {
					return err
				}
				printComponentInstallPreview(cmd.OutOrStdout(), preview)
				if !autoYes {
					reader := bufio.NewReader(cmd.InOrStdin())
					answer, err := promptLine(cmd.Context(), reader, cmd.OutOrStdout(), "Install this component dependency plan? [y/N]: ")
					if err != nil {
						return err
					}
					if !strings.EqualFold(strings.TrimSpace(answer), "y") && !strings.EqualFold(strings.TrimSpace(answer), "yes") {
						fmt.Fprintln(cmd.OutOrStdout(), "Install canceled.")
						return nil
					}
				}
				if _, err := plugins.InstallComponentBundle(dir, root, catalog); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Installed plugin %q with component lock %s.\n", p.ID, preview.Lock.SHA256)
				return nil
			}
			skipDepCheck, _ := cmd.Flags().GetBool("skip-dep-check")
			if !skipDepCheck {
				if missing := plugins.CheckDependencies(p); len(missing) > 0 {
					return plugins.FormatMissingDependenciesError(missing)
				}
			}
			destPath := filepath.Join(dir, p.ID+".yaml")
			if err := plugins.SaveFile(destPath, p); err != nil {
				return err
			}
			state := "enabled"
			if !p.Enabled {
				state = "disabled (edit credentials/config then run `lma plugin enable " + p.ID + "`)"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Installed plugin %q (%s) to %s [%s]\n", p.ID, p.Kind, destPath, state)
			return nil
		},
	}
	cmd.Flags().String("dir", "", "override plugins directory")
	cmd.Flags().Bool("yes", false, "skip interactive review confirmation prompt")
	cmd.Flags().Bool("skip-dep-check", false, "bypass local system dependency checks when staging a plugin")
	cmd.Flags().String("server", "", "LMA server URL override")
	cmd.Flags().String("profile", "", "named server profile")
	return cmd
}

func printComponentInstallPreview(w io.Writer, preview plugins.ComponentInstallPreview) {
	fmt.Fprintf(w, "\n=== Component Dependency Plan ===\nLock SHA-256: %s\n", preview.Lock.SHA256)
	for _, entry := range preview.Lock.Entries {
		fmt.Fprintf(w, "  %s %s@%s · %s · %s · %s\n", entry.Kind, entry.ID, entry.Version, entry.Origin, entry.Trust, entry.Digest)
		if len(entry.Permissions) > 0 {
			fmt.Fprintf(w, "    permissions: %s\n", strings.Join(entry.Permissions, ", "))
		}
		if len(entry.RequiredBy) > 0 {
			fmt.Fprintf(w, "    required by: %s\n", strings.Join(entry.RequiredBy, ", "))
		}
	}
	if len(preview.Changed) > 0 {
		fmt.Fprintf(w, "Changed: %s\n", strings.Join(preview.Changed, ", "))
	}
	if len(preview.NewPermissions) > 0 {
		fmt.Fprintf(w, "New permissions: %s\n", strings.Join(preview.NewPermissions, ", "))
	}
}

func newPluginInitCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "init <id>",
		Short: "Scaffold a new starter plugin YAML in ~/.config/lma/plugins/",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := resolvePluginsDirFlag(cmd)
			if err != nil {
				return err
			}
			id := strings.TrimSpace(args[0])
			kind, _ := cmd.Flags().GetString("kind")
			kind = strings.ToLower(strings.TrimSpace(kind))

			var p plugins.Plugin
			switch kind {
			case "command":
				p = plugins.Plugin{
					Version:     plugins.SchemaVersion,
					ID:          id,
					Name:        id + " tools",
					Description: "Custom local command plugin",
					Kind:        "command",
					Enabled:     true,
					Tools: []plugins.CommandToolSpec{
						{
							Name:           "hello",
							Description:    "Example safe command tool",
							Command:        "echo",
							Args:           []string{"Hello from", "{{name}}"},
							TimeoutSeconds: 10,
							ReadOnly:       true,
							Parameters: map[string]plugins.ParamSpec{
								"name": {
									Type:        "string",
									Description: "Name to greet",
									Default:     "LMA",
								},
							},
						},
					},
				}
			case "mcp":
				p = plugins.Plugin{
					Version:     plugins.SchemaVersion,
					ID:          id,
					Name:        id + " MCP",
					Description: "Custom MCP server plugin",
					Kind:        "mcp",
					Enabled:     false,
					Transport:   "stdio",
					Command:     "npx",
					Args:        []string{"-y", "@example/mcp-server"},
				}
			default:
				return fmt.Errorf("invalid --kind %q (must be command or mcp)", kind)
			}

			destPath := filepath.Join(dir, id+".yaml")
			if err := plugins.SaveFile(destPath, p); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created starter %s plugin at %s\n", kind, destPath)
			return nil
		},
	}
	cmd.Flags().String("kind", "command", "plugin kind: command|mcp")
	cmd.Flags().String("dir", "", "override plugins directory")
	return cmd
}

func newPluginToggleCommand(use string, enable bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   use + " <id>",
		Short: strings.ToUpper(use[:1]) + use[1:] + " an installed plugin by ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := resolvePluginsDirFlag(cmd)
			if err != nil {
				return err
			}
			id := strings.TrimSpace(args[0])
			path := filepath.Join(dir, id+".yaml")
			if !fileExists(path) {
				alt := filepath.Join(dir, id+".yml")
				if fileExists(alt) {
					path = alt
				}
			}
			p, err := plugins.LoadFile(path)
			if err != nil {
				return fmt.Errorf("load plugin %q: %w", id, err)
			}
			p.Enabled = enable
			if p.ComponentContractVersion == 1 {
				catalog, err := plugins.LoadComponentBundles(dir)
				if err != nil {
					return err
				}
				var root plugins.ComponentBundle
				found := false
				installed := make([]plugins.ComponentBundle, 0, len(catalog))
				for _, bundle := range catalog {
					if bundle.Candidate.Origin != "installed" {
						continue
					}
					if bundle.Candidate.Plugin.ID == p.ID {
						root = bundle
						found = true
					}
					installed = append(installed, bundle)
				}
				if !found {
					return fmt.Errorf("component package %q is not installed", p.ID)
				}
				root.Candidate.Plugin = p
				root.Candidate.Manifest = nil
				root.Candidate.ManifestSHA256 = ""
				if _, err := plugins.InstallComponentBundle(dir, root, installed); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Plugin %q is now %sd (%s).\n", p.ID, use, path)
				return nil
			}
			if err := plugins.SaveFile(path, p); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Plugin %q is now %sd (%s).\n", p.ID, use, path)
			return nil
		},
	}
	cmd.Flags().String("dir", "", "override plugins directory")
	return cmd
}

func newPluginRemoveCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove <id>",
		Short: "Remove an installed plugin YAML from ~/.config/lma/plugins/",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := resolvePluginsDirFlag(cmd)
			if err != nil {
				return err
			}
			id := strings.TrimSpace(args[0])
			if err := plugins.CheckComponentRemoval(dir, id); err != nil {
				return err
			}
			if _, err := plugins.ReadComponentLock(dir, id); err == nil {
				if err := plugins.UninstallComponentBundle(dir, id); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Removed plugin %q and its component lock.\n", id)
				return nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			for _, ext := range []string{".yaml", ".yml"} {
				p := filepath.Join(dir, id+ext)
				if err := os.Remove(p); err == nil {
					fmt.Fprintf(cmd.OutOrStdout(), "Removed plugin %q (%s).\n", id, p)
					return nil
				} else if !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			return fmt.Errorf("plugin %q not found in %s", id, dir)
		},
	}
	cmd.Flags().String("dir", "", "override plugins directory")
	return cmd
}

func newPluginValidateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "validate [yaml-file|package-directory]",
		Short: "Validate installed plugins, a YAML manifest, or a modular package offline",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				return validateLocalSDKTarget(cmd, args[0])
			}
			dir, err := resolvePluginsDirFlag(cmd)
			if err != nil {
				return err
			}
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
			res := plugins.LoadDir(dir, logger)
			fmt.Fprintf(cmd.OutOrStdout(), "Loaded %d of %d plugins from %s (%d failed, %d disabled)\n",
				len(res.Plugins), res.Total, dir, len(res.Errors), res.Skipped)
			if len(res.Errors) > 0 {
				return fmt.Errorf("%d plugin(s) failed validation", len(res.Errors))
			}
			return nil
		},
	}
	cmd.Flags().String("dir", "", "override plugins directory")
	return cmd
}

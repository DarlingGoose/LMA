package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/webmcp"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func hasFeatureSelected(answers map[string]string, feature string) bool {
	for _, part := range strings.Split(answers["features"], ",") {
		if strings.TrimSpace(part) == feature {
			return true
		}
	}
	return false
}

func newSetupCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Interactive Bubble Tea setup wizard for Ollama, files, local data store, plugins, and web/FlareSolverr",
		Long:  "Walks you through selecting which LMA features to enable on this machine, configuring each one, and installing recommended plugins.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !isInteractiveTTY(cmd.InOrStdin(), cmd.OutOrStdout()) {
				return errors.New("lma setup requires an interactive terminal (use `lma files setup`, `lma data setup`, `lma plugin install`, or `lma web setup` for non-interactive scripting)")
			}

			defaultDataDir, _ := datastore.DefaultStorageDir()
			if defaultDataDir == "" {
				defaultDataDir = "~/.local/share/lma/data"
			}

			fields := []wizardField{
				{
					Key:         "features",
					Title:       "Choose features to configure",
					Description: "Toggle the local capabilities you want on this machine (Space to toggle, Enter to continue).",
					Default:     "ollama,plugins",
					Kind:        wizardFieldMultiSelect,
					Options: []wizardOption{
						{Value: "ollama", Label: "Ollama Models", Description: "Connect your local Ollama GPU/CPU models"},
						{Value: "files", Label: "Sandboxed Local Files", Description: "Expose one or more labeled folders (files.yaml)"},
						{Value: "data", Label: "Local Private Data Store", Description: "Keep chats, search, memories & instructions on this device"},
						{Value: "plugins", Label: "Plugins & Plugin Store", Description: "Install recommended MCP packs & safe command plugins"},
						{Value: "web", Label: "Web Research / FlareSolverr", Description: "Local direct or FlareSolverr web fetching (web.yaml)"},
					},
					Validate: func(v string, _ map[string]string) error {
						if strings.TrimSpace(v) == "" {
							return errors.New("select at least one feature to configure")
						}
						return nil
					},
				},

				// --- Ollama ---
				{
					Key:         "ollama_url",
					Title:       "Local Ollama URL",
					Description: "Address of your local Ollama server.",
					Default:     connector.DefaultOllamaURL,
					Placeholder: connector.DefaultOllamaURL,
					Kind:        wizardFieldText,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "ollama") },
				},
				{
					Key:         "ollama_max_ram_percent",
					Title:       "Max host RAM usage (%)",
					Description: "Reject new inference when host RAM reaches this percent (1-100, or 0 for unlimited).",
					Default:     "90",
					Placeholder: "90",
					Kind:        wizardFieldText,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "ollama") },
					Validate: func(v string, _ map[string]string) error {
						n, err := strconv.Atoi(strings.TrimSpace(v))
						if err != nil || n < 0 || n > 100 {
							return errors.New("enter a number from 0 to 100")
						}
						return nil
					},
				},
				{
					Key:         "ollama_max_vram_percent",
					Title:       "Max GPU VRAM usage (%)",
					Description: "Reject new inference when GPU VRAM reaches this percent (1-100, or 0 for unlimited).",
					Default:     "90",
					Placeholder: "90",
					Kind:        wizardFieldText,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "ollama") },
					Validate: func(v string, _ map[string]string) error {
						n, err := strconv.Atoi(strings.TrimSpace(v))
						if err != nil || n < 0 || n > 100 {
							return errors.New("enter a number from 0 to 100")
						}
						return nil
					},
				},

				// --- Sandboxed Files ---
				{
					Key:         "files_dir",
					Title:       "Primary directory to expose",
					Description: "Local folder to share with LMA (~ and relative paths are expanded).",
					Placeholder: "~/Documents/lma-files",
					Kind:        wizardFieldText,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "files") },
					Validate: func(v string, _ map[string]string) error {
						if strings.TrimSpace(v) == "" {
							return errors.New("a directory path is required")
						}
						abs, err := expandUserPath(v)
						if err != nil {
							return err
						}
						info, err := os.Stat(abs)
						if err != nil || !info.IsDir() {
							return fmt.Errorf("directory does not exist: %s", abs)
						}
						return nil
					},
				},
				{
					Key:         "files_label",
					Title:       "Primary folder label",
					Description: "Friendly label shown in /files and Chat instead of your full local path.",
					Kind:        wizardFieldText,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "files") },
					DynamicDefault: func(a map[string]string) string {
						if abs, err := expandUserPath(a["files_dir"]); err == nil && abs != "" {
							return filepath.Base(filepath.Clean(abs))
						}
						return "files"
					},
				},
				{
					Key:         "files_extra_dir",
					Title:       "Optional second folder (label=/path)",
					Description: "Leave empty to skip, or add another labeled folder (e.g. work=~/Work).",
					Placeholder: "work=~/Work (optional)",
					Kind:        wizardFieldText,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "files") },
					Validate: func(v string, _ map[string]string) error {
						if strings.TrimSpace(v) == "" {
							return nil
						}
						dm, err := files.ParseDirMountSpec(v)
						if err != nil {
							return err
						}
						abs, err := expandUserPath(dm.Path)
						if err != nil {
							return err
						}
						info, err := os.Stat(abs)
						if err != nil || !info.IsDir() {
							return fmt.Errorf("directory does not exist: %s", abs)
						}
						return nil
					},
				},
				{
					Key:         "files_max_size",
					Title:       "Files storage quota",
					Description: "Total quota across exposed folders (e.g. 512MB, 2GB, 10GB).",
					Default:     "2GB",
					Kind:        wizardFieldText,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "files") },
					Validate: func(v string, _ map[string]string) error {
						_, err := ParseHumanBytes(v)
						return err
					},
				},
				{
					Key:         "files_execute_mode",
					Title:       "Sandboxed Go & Python code execution",
					Description: "Allow Chat to run ephemeral Go and Python (uv) containers with per-run approval.",
					Default:     "none",
					Kind:        wizardFieldSelect,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "files") },
					Options: []wizardOption{
						{Value: "none", Label: "Disabled (none)", Description: "Files read/write only — recommended default"},
						{Value: "docker", Label: "Docker sandbox", Description: "Enable lma_sandbox__run_go and lma_sandbox__run_python via ephemeral --rm containers"},
						{Value: "kubernetes", Label: "Kubernetes Jobs", Description: "Run ephemeral Restricted PSS Jobs on a cluster"},
					},
				},

				// --- Local Private Data Store ---
				{
					Key:         "data_dir",
					Title:       "Local private data store directory",
					Description: "Where your local chats, search index, and memories will be stored.",
					Default:     defaultDataDir,
					Kind:        wizardFieldText,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "data") },
				},
				{
					Key:         "data_encrypt",
					Title:       "Encrypt local data store at rest?",
					Description: "Generates a local user-only keyfile (0600) on this machine.",
					Default:     "yes",
					Kind:        wizardFieldSelect,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "data") },
					Options: []wizardOption{
						{Value: "yes", Label: "Yes (Recommended)", Description: "Encrypt local chats & memories at rest"},
						{Value: "no", Label: "No", Description: "Store unencrypted in user-only directory"},
					},
				},

				// --- Plugins & Plugin Store ---
				{
					Key:         "plugins_presets",
					Title:       "Recommended plugins to install",
					Description: "Select official starter plugins to install into ~/.config/lma/plugins/ (Space to toggle).",
					Default:     "sysinfo,gpu-monitor",
					Kind:        wizardFieldMultiSelect,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "plugins") },
					Options: []wizardOption{
						{Value: "sysinfo", Label: "sysinfo", Description: "Disk usage, uptime & RAM (command, read-only)"},
						{Value: "neofetch", Label: "neofetch", Description: "OS, kernel, CPU, GPU & RAM summary (neofetch / fastfetch)"},
						{Value: "gpu-monitor", Label: "gpu-monitor", Description: "NVIDIA VRAM, temp & GPU processes via nvidia-smi"},
						{Value: "amd-gpu-monitor", Label: "amd-gpu-monitor", Description: "AMD GPU VRAM, temp & power via rocm-smi / amd-smi"},
						{Value: "docker-readonly", Label: "docker-readonly", Description: "Docker containers, stats & recent logs"},
						{Value: "network-diag", Label: "network-diag", Description: "Read-only ping & DNS diagnostics"},
						{Value: "context7", Label: "context7", Description: "Live library/framework docs MCP (npx)"},
						{Value: "sequential-thinking", Label: "sequential-thinking", Description: "Structured step-by-step planning MCP"},
						{Value: "playwright", Label: "playwright", Description: "Browser automation MCP (npx)"},
						{Value: "github", Label: "github", Description: "GitHub MCP (disabled until token added)"},
					},
				},
				{
					Key:         "plugins_remote_install",
					Title:       "Allow 1-click installs from the Plugin Store UI?",
					Description: "Opt-in: lets you install, disable, or uninstall plugins on this node directly from the browser.",
					Default:     "no",
					Kind:        wizardFieldSelect,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "plugins") },
					Options: []wizardOption{
						{Value: "no", Label: "CLI-only (Recommended)", Description: "Install plugins locally via `lma plugin install`"},
						{Value: "yes", Label: "Allow 1-click from browser", Description: "Run with `lma connect --allow-remote-plugin-install`"},
					},
				},

				// --- Web / FlareSolverr ---
				{
					Key:         "web_mode",
					Title:       "Web research retrieval mode",
					Description: "Choose direct HTTP retrieval or a local FlareSolverr instance.",
					Default:     "direct",
					Kind:        wizardFieldSelect,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "web") },
					Options: []wizardOption{
						{Value: "direct", Label: "Direct HTTP", Description: "Fetch allowed domains directly from this machine"},
						{Value: "flaresolverr", Label: "Local FlareSolverr", Description: "Route allowed domains through local FlareSolverr"},
					},
				},
				{
					Key:         "web_flaresolverr_url",
					Title:       "Local FlareSolverr endpoint",
					Description: "URL of your local FlareSolverr instance.",
					Default:     "http://127.0.0.1:8191/v1",
					Kind:        wizardFieldText,
					SkipWhen: func(a map[string]string) bool {
						return !hasFeatureSelected(a, "web") || a["web_mode"] != "flaresolverr"
					},
				},
				{
					Key:         "web_domains",
					Title:       "Allowed web domains (comma-separated)",
					Description: "Domains permitted for web.fetch (e.g. docs.ollama.com, github.com).",
					Default:     "docs.ollama.com,github.com",
					Kind:        wizardFieldText,
					SkipWhen:    func(a map[string]string) bool { return !hasFeatureSelected(a, "web") },
				},
			}

			answers, err := runWizard(
				cmd.Context(),
				cmd.InOrStdin(),
				cmd.OutOrStdout(),
				"Local Model Anywhere · Full Setup Wizard",
				"Configure your local connector, storage, files, and plugins in one step",
				fields,
			)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "\nApplying your LMA setup:")

			// 1. Apply Files config
			if hasFeatureSelected(answers, "files") {
				cfgPath, err := files.DefaultConfigPath()
				if err != nil {
					return err
				}
				fcfg := files.DefaultConfig()
				if defAudit, aerr := files.DefaultAuditLogPath(); aerr == nil {
					fcfg.AuditLogPath = defAudit
				}
				absMain, err := expandUserPath(answers["files_dir"])
				if err != nil {
					return err
				}
				labelMain := strings.TrimSpace(answers["files_label"])
				if labelMain == "" {
					labelMain = filepath.Base(filepath.Clean(absMain))
				}
				if extra := strings.TrimSpace(answers["files_extra_dir"]); extra != "" {
					dm, err := files.ParseDirMountSpec(extra)
					if err != nil {
						return err
					}
					absExtra, err := expandUserPath(dm.Path)
					if err != nil {
						return err
					}
					dm.Path = absExtra
					fcfg.Dirs = []files.DirMount{
						{Label: labelMain, Path: absMain},
						dm,
					}
				} else {
					fcfg.RootDir = absMain
					fcfg.Label = labelMain
				}
				if totalB, err := ParseHumanBytes(answers["files_max_size"]); err == nil && totalB > 0 {
					fcfg.MaxTotalBytes = totalB
					if fcfg.MaxFileBytes > totalB {
						fcfg.MaxFileBytes = totalB
					}
				}
				if mode := strings.ToLower(strings.TrimSpace(answers["files_execute_mode"])); mode != "" {
					fcfg.ExecuteMode = mode
				}
				if err := files.SaveConfig(cfgPath, fcfg); err != nil {
					return fmt.Errorf("save files.yaml: %w", err)
				}
				fmt.Fprintf(out, "  ✓ Sandboxed files saved to %s (execute=%s)\n", cfgPath, fcfg.ExecuteMode)
			}

			// 2. Apply Local Private Data Store config
			if hasFeatureSelected(answers, "data") {
				dataCfgPath, err := resolveDataConfigPath("")
				if err != nil {
					return err
				}
				dataDir, err := expandUserPath(answers["data_dir"])
				if err != nil {
					return err
				}
				if err := os.MkdirAll(dataDir, 0o700); err != nil {
					return fmt.Errorf("create data directory: %w", err)
				}
				encrypt := answers["data_encrypt"] == "yes"
				keyPath := filepath.Join(filepath.Dir(dataCfgPath), "data.key")
				if encrypt {
					if _, statErr := os.Stat(keyPath); os.IsNotExist(statErr) {
						if _, err := datastore.GenerateKeyFile(keyPath); err != nil {
							return fmt.Errorf("generate data key: %w", err)
						}
					}
				}
				dcfg := datastore.Config{
					Version:    datastore.ConfigVersion,
					StorageDir: dataDir,
					Encryption: datastore.EncryptionConfig{
						Enabled: encrypt,
						KeyFile: keyPath,
					},
					BackupDir: filepath.Join(dataDir, "backups"),
				}
				if err := datastore.SaveConfig(dataCfgPath, dcfg); err != nil {
					return fmt.Errorf("save data.yaml: %w", err)
				}
				fmt.Fprintf(out, "  ✓ Local private data store saved to %s (encrypted=%v)\n", dataCfgPath, encrypt)
			}

			// 3. Install selected recommended plugins
			if hasFeatureSelected(answers, "plugins") {
				pluginsDir, err := plugins.DefaultPluginsDir()
				if err != nil {
					return err
				}
				if err := os.MkdirAll(pluginsDir, 0o700); err != nil {
					return err
				}
				presetByID := make(map[string]plugins.Plugin)
				for _, p := range plugins.BuiltinPresets() {
					presetByID[p.ID] = p
				}
				installedCount := 0
				for _, id := range strings.Split(answers["plugins_presets"], ",") {
					id = strings.TrimSpace(id)
					if p, ok := presetByID[id]; ok {
						dest := filepath.Join(pluginsDir, p.ID+".yaml")
						if err := plugins.SaveFile(dest, p); err != nil {
							fmt.Fprintf(out, "  ! Failed to install plugin %s: %v\n", id, err)
							continue
						}
						installedCount++
					}
				}
				fmt.Fprintf(out, "  ✓ Installed %d plugin(s) into %s\n", installedCount, pluginsDir)
			}

			// 4. Apply Web / FlareSolverr config
			if hasFeatureSelected(answers, "web") {
				webCfgPath, err := webmcp.DefaultConfigPath()
				if err != nil {
					return err
				}
				wcfg := webmcp.DefaultConfig()
				wcfg.Enabled = true
				wcfg.Mode = answers["web_mode"]
				if wcfg.Mode == "flaresolverr" {
					wcfg.FlareSolverrURL = strings.TrimSpace(answers["web_flaresolverr_url"])
				}
				for _, d := range strings.Split(answers["web_domains"], ",") {
					if clean := strings.TrimSpace(d); clean != "" {
						wcfg.AllowedDomains = append(wcfg.AllowedDomains, clean)
					}
				}
				if err := webmcp.SaveConfig(webCfgPath, wcfg); err != nil {
					return fmt.Errorf("save web.yaml: %w", err)
				}
				fmt.Fprintf(out, "  ✓ Web MCP saved to %s (mode=%s)\n", webCfgPath, wcfg.Mode)
			}

			// Persist connector settings (RAM/VRAM ceilings & remote-plugin-install) in ~/.config/lma/config.yaml
			// so `lma connect` picks them up automatically without needing flags each time.
			if hasFeatureSelected(answers, "plugins") || hasFeatureSelected(answers, "ollama") {
				if cfgPath, _, cerr := configFiles(); cerr == nil {
					if pcfg, lerr := loadProfiles(cfgPath); lerr == nil {
						if hasFeatureSelected(answers, "plugins") {
							pcfg.AllowRemotePluginInstall = answers["plugins_remote_install"] == "yes"
						}
						if hasFeatureSelected(answers, "ollama") {
							if n, nerr := strconv.Atoi(strings.TrimSpace(answers["ollama_max_ram_percent"])); nerr == nil && n >= 0 && n <= 100 {
								pcfg.MaxRAMPercent = n
							}
							if n, nerr := strconv.Atoi(strings.TrimSpace(answers["ollama_max_vram_percent"])); nerr == nil && n >= 0 && n <= 100 {
								pcfg.MaxVRAMPercent = n
							}
						}
						if b, merr := yaml.Marshal(pcfg); merr == nil {
							_ = atomicPrivateFile(cfgPath, b)
							fmt.Fprintf(out, "  ✓ Saved connector limits in %s (max_ram=%d%%, max_vram=%d%%, allow_remote_plugin_install=%v)\n",
								cfgPath, pcfg.MaxRAMPercent, pcfg.MaxVRAMPercent, pcfg.AllowRemotePluginInstall)
						}
					}
				}
			}

			// Build tailored next-step command.
			connectArgs := []string{"lma connect"}
			if !hasFeatureSelected(answers, "ollama") {
				connectArgs = append(connectArgs, "--ollama=false")
			} else if u := strings.TrimSpace(answers["ollama_url"]); u != "" && u != connector.DefaultOllamaURL {
				connectArgs = append(connectArgs, "--ollama-url", u)
			}

			fmt.Fprintln(out, "\nNext steps:")
			fmt.Fprintln(out, "  1. Sign in (if not already signed in):  lma auth login")
			fmt.Fprintf(out, "  2. Start your connector:                %s\n", strings.Join(connectArgs, " "))
			return nil
		},
	}
	return cmd
}

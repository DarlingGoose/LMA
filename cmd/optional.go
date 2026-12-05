package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/opencode"
	"github.com/DarlingGoose/lma/internal/speech"
	"github.com/DarlingGoose/lma/internal/webmcp"
	"github.com/spf13/cobra"
)

func newOpenCodeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "opencode",
		Short: "Configure and manage an isolated OpenCode remote coding workspace (opt-in)",
	}

	setup := &cobra.Command{
		Use:   "setup",
		Short: "Guided or flag-driven setup for ~/.config/lma/opencode.yaml",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := opencode.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg := opencode.DefaultConfig()
			if existing, lerr := opencode.LoadConfig(cfgPath); lerr == nil {
				cfg = existing
			}

			nonInteractive, _ := cmd.Flags().GetBool("non-interactive")
			useTUI, _ := cmd.Flags().GetBool("tui")
			repo, _ := cmd.Flags().GetString("repo")
			execMode, _ := cmd.Flags().GetString("execute")
			allowNet, _ := cmd.Flags().GetBool("allow-network")

			expandPath := func(raw string) (string, error) {
				p := strings.TrimSpace(raw)
				if strings.HasPrefix(p, "~/") || p == "~" {
					if home, herr := os.UserHomeDir(); herr == nil {
						p = filepath.Join(home, strings.TrimPrefix(p, "~"))
					}
				}
				return filepath.Abs(p)
			}

			if cmd.Flags().Changed("repo") && strings.TrimSpace(repo) != "" {
				abs, err := expandPath(repo)
				if err != nil {
					return err
				}
				cfg.RepoPath = abs
			}
			if cmd.Flags().Changed("execute") && strings.TrimSpace(execMode) != "" {
				cfg.ExecuteMode = strings.ToLower(strings.TrimSpace(execMode))
			}
			if cmd.Flags().Changed("allow-network") {
				cfg.AllowNetwork = allowNet
			}

			if !nonInteractive && (!cmd.Flags().Changed("repo") || useTUI) {
				if isInteractiveTTY(cmd.InOrStdin(), cmd.OutOrStdout()) {
					netDefault := "no"
					if cfg.AllowNetwork {
						netDefault = "yes"
					}
					execDefault := strings.ToLower(strings.TrimSpace(cfg.ExecuteMode))
					if execDefault == "" {
						execDefault = "none"
					}
					answers, err := runWizard(
						cmd.Context(),
						cmd.InOrStdin(),
						cmd.OutOrStdout(),
						"Local Model Anywhere · OpenCode Workspace Setup",
						"Configure ~/.config/lma/opencode.yaml",
						[]wizardField{
							{
								Key:         "repo_path",
								Title:       "Git repository path",
								Description: "Absolute path to the Git repository to expose (never inferred from CWD; ~ is expanded).",
								Placeholder: "~/projects/my-repo",
								Default:     cfg.RepoPath,
								Kind:        wizardFieldText,
								Validate: func(v string, _ map[string]string) error {
									if strings.TrimSpace(v) == "" {
										return fmt.Errorf("a repository directory path is required")
									}
									abs, err := expandPath(v)
									if err != nil {
										return err
									}
									info, err := os.Stat(abs)
									if err != nil {
										return fmt.Errorf("directory does not exist: %s", abs)
									}
									if !info.IsDir() {
										return fmt.Errorf("path is not a directory: %s", abs)
									}
									return nil
								},
							},
							{
								Key:         "execute_mode",
								Title:       "Sandbox execution mode",
								Description: "Choose whether remote commands can run inside an isolated sandbox.",
								Default:     execDefault,
								Kind:        wizardFieldSelect,
								Options: []wizardOption{
									{Value: "none", Label: "None (read/edit only)", Description: "Disable remote command execution (safest)"},
									{Value: "docker", Label: "Docker sandbox", Description: "Run commands inside an isolated Docker container"},
									{Value: "kubernetes", Label: "Kubernetes sandbox", Description: "Run commands inside an isolated Kubernetes pod"},
								},
							},
							{
								Key:         "allow_network",
								Title:       "Allow outbound network inside sandbox?",
								Description: "Permit outbound network access during sandboxed command execution.",
								Default:     netDefault,
								Kind:        wizardFieldSelect,
								SkipWhen: func(a map[string]string) bool {
									return strings.ToLower(strings.TrimSpace(a["execute_mode"])) == "none"
								},
								Options: []wizardOption{
									{Value: "no", Label: "No (Recommended)", Description: "Block outbound network inside the sandbox"},
									{Value: "yes", Label: "Yes", Description: "Allow outbound network inside the sandbox"},
								},
							},
						},
					)
					if err != nil {
						return err
					}
					abs, err := expandPath(answers["repo_path"])
					if err != nil {
						return err
					}
					cfg.RepoPath = abs
					cfg.ExecuteMode = strings.ToLower(strings.TrimSpace(answers["execute_mode"]))
					if cfg.ExecuteMode == "none" {
						cfg.AllowNetwork = false
					} else {
						cfg.AllowNetwork = answers["allow_network"] == "yes"
					}
				} else {
					reader := bufio.NewReader(cmd.InOrStdin())
					prompt := func(label, def string) string {
						if def != "" {
							fmt.Fprintf(cmd.OutOrStdout(), "%s [%s]: ", label, def)
						} else {
							fmt.Fprintf(cmd.OutOrStdout(), "%s: ", label)
						}
						line, _ := reader.ReadString('\n')
						line = strings.TrimSpace(line)
						if line == "" {
							return def
						}
						return line
					}

					fmt.Fprintln(cmd.OutOrStdout(), "=== LMA OpenCode Workspace Setup ===")
					repoInput := prompt("Absolute Git repository path to expose (never inferred from CWD)", cfg.RepoPath)
					if repoInput != "" {
						abs, err := expandPath(repoInput)
						if err != nil {
							return err
						}
						cfg.RepoPath = abs
					}
					cfg.ExecuteMode = strings.ToLower(prompt("Sandbox execution mode (none | docker | kubernetes)", cfg.ExecuteMode))
					if cfg.ExecuteMode != "none" {
						netAns := strings.ToLower(prompt("Allow outbound network inside sandbox? (y/N)", "n"))
						cfg.AllowNetwork = netAns == "y" || netAns == "yes"
					} else {
						cfg.AllowNetwork = false
					}
				}
			}

			if err := opencode.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "\nEffective OpenCode workspace policy:")
			fmt.Fprintf(cmd.OutOrStdout(), "  Repository     : %s\n", cfg.RepoPath)
			fmt.Fprintf(cmd.OutOrStdout(), "  Execution mode : %s (network=%v)\n", cfg.ExecuteMode, cfg.AllowNetwork)
			fmt.Fprintf(cmd.OutOrStdout(), "  Ignored paths  : %v\n", cfg.IgnoredPaths)
			fmt.Fprintf(cmd.OutOrStdout(), "Saved %s (mode 0600). Run 'lma opencode connect' to start.\n", cfgPath)
			return nil
		},
	}
	setup.Flags().String("repo", "", "absolute path to Git repository (required)")
	setup.Flags().String("execute", "none", "sandbox execution mode: none|docker|kubernetes")
	setup.Flags().Bool("allow-network", false, "allow outbound network inside the execution sandbox")
	setup.Flags().Bool("tui", false, "launch interactive Bubble Tea setup wizard")
	setup.Flags().Bool("non-interactive", false, "skip interactive prompts")

	status := &cobra.Command{
		Use:   "status",
		Short: "Show effective OpenCode workspace policy",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			if strings.TrimSpace(cfgPath) == "" {
				var err error
				cfgPath, err = opencode.DefaultConfigPath()
				if err != nil {
					return err
				}
			}
			cfg, err := opencode.LoadConfig(cfgPath)
			if err != nil {
				return err
			}
			repos := cfg.EffectiveRepos()
			labels := make([]string, 0, len(repos))
			for _, r := range repos {
				labels = append(labels, fmt.Sprintf("%s=%s", r.Label, r.Path))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Repos (%d): %s | Execute: %s | Network: %v\n", len(repos), strings.Join(labels, ", "), cfg.ExecuteMode, cfg.AllowNetwork)
			return nil
		},
	}
	status.Flags().String("config", "", "path to opencode.yaml")

	addRepo := &cobra.Command{
		Use:   "add <label>=<path>",
		Short: "Add a labeled repository/area to opencode.yaml",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			if strings.TrimSpace(cfgPath) == "" {
				var err error
				cfgPath, err = opencode.DefaultConfigPath()
				if err != nil {
					return err
				}
			}
			cfg, err := opencode.LoadConfig(cfgPath)
			if err != nil {
				return fmt.Errorf("load opencode.yaml (run 'lma opencode setup' first): %w", err)
			}
			dm, err := files.ParseDirMountSpec(args[0])
			if err != nil {
				return err
			}
			abs, err := expandUserPath(dm.Path)
			if err != nil {
				return err
			}
			existing := cfg.EffectiveRepos()
			updated := false
			for i := range existing {
				if strings.EqualFold(existing[i].Label, dm.Label) {
					existing[i].Path = abs
					updated = true
					break
				}
			}
			if !updated {
				existing = append(existing, opencode.RepoMount{Label: dm.Label, Path: abs})
			}
			cfg.Repos = existing
			cfg.RepoPath = ""
			if err := opencode.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved OpenCode area %s=%s in %s (%d total)\n", dm.Label, abs, cfgPath, len(existing))
			return nil
		},
	}
	addRepo.Flags().String("config", "", "path to opencode.yaml")

	removeRepo := &cobra.Command{
		Use:   "remove <label>",
		Short: "Remove a labeled repository/area from opencode.yaml",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			if strings.TrimSpace(cfgPath) == "" {
				var err error
				cfgPath, err = opencode.DefaultConfigPath()
				if err != nil {
					return err
				}
			}
			cfg, err := opencode.LoadConfig(cfgPath)
			if err != nil {
				return err
			}
			target := strings.TrimSpace(args[0])
			existing := cfg.EffectiveRepos()
			var kept []opencode.RepoMount
			removed := false
			for _, r := range existing {
				if strings.EqualFold(r.Label, target) {
					removed = true
					continue
				}
				kept = append(kept, r)
			}
			if !removed {
				return fmt.Errorf("area %q not found in %s", target, cfgPath)
			}
			if len(kept) == 0 {
				return errors.New("cannot remove the last remaining repo; keep at least one or delete opencode.yaml")
			}
			cfg.Repos = kept
			cfg.RepoPath = ""
			if err := opencode.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed OpenCode area %q from %s (%d remaining)\n", target, cfgPath, len(kept))
			return nil
		},
	}
	removeRepo.Flags().String("config", "", "path to opencode.yaml")

	connect := &cobra.Command{
		Use:   "connect",
		Short: "Connect the configured OpenCode coding workspace to LMA over an outbound tunnel",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			if strings.TrimSpace(cfgPath) == "" {
				var err error
				cfgPath, err = opencode.DefaultConfigPath()
				if err != nil {
					return err
				}
			}
			cfg, err := opencode.LoadConfig(cfgPath)
			if err != nil {
				return fmt.Errorf("load opencode.yaml (run 'lma opencode setup --repo <abs-path>' first): %w", err)
			}
			if repoFlag, _ := cmd.Flags().GetString("repo"); strings.TrimSpace(repoFlag) != "" {
				abs, err := filepath.Abs(repoFlag)
				if err != nil {
					return err
				}
				cfg.RepoPath = abs
				cfg.Repos = nil
			}
			if execFlag, _ := cmd.Flags().GetString("execute"); strings.TrimSpace(execFlag) != "" {
				cfg.ExecuteMode = strings.ToLower(strings.TrimSpace(execFlag))
			}

			configPath, credPath, err := configFiles()
			if err != nil {
				return err
			}
			profiles, err := loadProfiles(configPath)
			if err != nil {
				return err
			}
			serverFlag, _ := cmd.Flags().GetString("server")
			profileFlag, _ := cmd.Flags().GetString("profile")
			if profileFlag == "" {
				profileFlag = cfg.Profile
			}
			serverURL, profile, err := resolveServerURL(serverFlag, os.Getenv("LMA_SERVER_URL"), profileFlag, profiles)
			if err != nil {
				return err
			}
			cred, err := loadBoundCredential(credPath, profile, serverURL)
			if err != nil {
				return err
			}

			mgr, err := opencode.NewWorkspaceManager(cfg)
			if err != nil {
				return err
			}
			defer mgr.Close()

			deviceName, _ := cmd.Flags().GetString("device-name")
			if strings.TrimSpace(deviceName) == "" {
				host, _ := os.Hostname()
				deviceName = host + "-opencode"
			}
			agent, err := connector.NewAgent(connector.AgentConfig{
				ServerURL:         serverURL,
				ConnectorID:       cred.ConnectorID,
				Token:             cred.AccessToken,
				DeviceName:        deviceName,
				ClientVersion:     Version,
				OpenCodeWorkspace: mgr,
				Logger:            slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil)),
			})
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			fmt.Fprintf(cmd.OutOrStdout(), "Connecting OpenCode workspace [%s] (execute=%s) to %s (profile=%s)...\n", strings.Join(mgr.RepoLabels(), ", "), cfg.ExecuteMode, serverURL, profile)
			return agent.Run(ctx)
		},
	}
	connect.Flags().String("config", "", "path to opencode.yaml (use separate files for multiple clients)")
	connect.Flags().String("device-name", "", "custom device label for this OpenCode client")
	connect.Flags().String("repo", "", "override absolute Git repository path")
	connect.Flags().String("execute", "", "override sandbox execution mode (none|docker|kubernetes)")
	connect.Flags().String("server", "", "LMA server URL override")
	connect.Flags().String("profile", "", "named server profile")

	cmd.AddCommand(setup, addRepo, removeRepo, connect, status)
	return cmd
}

func newWebCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Configure the opt-in web search and fetch MCP server (disabled by default)",
	}

	setup := &cobra.Command{
		Use:   "setup",
		Short: "Guided or flag-driven setup for direct or local FlareSolverr web MCP",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := webmcp.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg := webmcp.DefaultConfig()
			if existing, lerr := webmcp.LoadConfig(cfgPath); lerr == nil {
				cfg = existing
			}
			cfg.Enabled = true

			nonInteractive, _ := cmd.Flags().GetBool("non-interactive")
			modeFlag, _ := cmd.Flags().GetString("mode")
			fsURL, _ := cmd.Flags().GetString("flaresolverr-url")
			searchURL, _ := cmd.Flags().GetString("search-url")
			domains, _ := cmd.Flags().GetStringSlice("allow-domain")
			maxRPM, _ := cmd.Flags().GetInt("max-rpm")

			anyFlagSet := cmd.Flags().Changed("mode") ||
				cmd.Flags().Changed("flaresolverr-url") ||
				cmd.Flags().Changed("search-url") ||
				cmd.Flags().Changed("allow-domain") ||
				cmd.Flags().Changed("max-rpm")

			if cmd.Flags().Changed("mode") && strings.TrimSpace(modeFlag) != "" {
				cfg.Mode = strings.ToLower(strings.TrimSpace(modeFlag))
			}
			if cmd.Flags().Changed("flaresolverr-url") && strings.TrimSpace(fsURL) != "" {
				cfg.Mode = "flaresolverr"
				cfg.FlareSolverrURL = strings.TrimSpace(fsURL)
			}
			if cmd.Flags().Changed("search-url") {
				cfg.SearchEndpoint = strings.TrimSpace(searchURL)
			}
			if cmd.Flags().Changed("allow-domain") {
				cfg.AllowedDomains = domains
			}
			if cmd.Flags().Changed("max-rpm") && maxRPM > 0 {
				cfg.MaxRequestsPerMin = maxRPM
			}

			if !nonInteractive && !anyFlagSet {
				reader := bufio.NewReader(cmd.InOrStdin())
				prompt := func(label, def string) string {
					if def != "" {
						fmt.Fprintf(cmd.OutOrStdout(), "%s [%s]: ", label, def)
					} else {
						fmt.Fprintf(cmd.OutOrStdout(), "%s: ", label)
					}
					line, _ := reader.ReadString('\n')
					line = strings.TrimSpace(line)
					if line == "" {
						return def
					}
					return line
				}

				fmt.Fprintln(cmd.OutOrStdout(), "=== LMA Web MCP Setup ===")
				cfg.Mode = strings.ToLower(prompt("Retrieval mode (direct | flaresolverr)", cfg.Mode))
				if cfg.Mode == "flaresolverr" {
					defFS := cfg.FlareSolverrURL
					if defFS == "" {
						defFS = "http://127.0.0.1:8191/v1"
					}
					cfg.FlareSolverrURL = prompt("Local FlareSolverr URL", defFS)
					// Best-effort connectivity check (non-fatal if FlareSolverr isn't started yet).
					cli := &http.Client{Timeout: 3 * time.Second}
					if resp, perr := cli.Get(strings.TrimSuffix(cfg.FlareSolverrURL, "/v1") + "/health"); perr == nil {
						_ = resp.Body.Close()
						fmt.Fprintf(cmd.OutOrStdout(), "  ✓ FlareSolverr reachable (%d)\n", resp.StatusCode)
					} else {
						fmt.Fprintf(cmd.OutOrStdout(), "  ! Could not reach FlareSolverr right now (%v) — make sure it is running before using web.fetch\n", perr)
					}
				} else {
					cfg.Mode = "direct"
				}

				defDomains := strings.Join(cfg.AllowedDomains, ",")
				domLine := prompt("Allowed target domains (comma-separated, e.g. example.com,docs.golang.org)", defDomains)
				var parsedDomains []string
				for _, part := range strings.Split(domLine, ",") {
					if d := strings.TrimSpace(part); d != "" {
						parsedDomains = append(parsedDomains, d)
					}
				}
				cfg.AllowedDomains = parsedDomains

				cfg.SearchEndpoint = prompt("Optional search provider JSON endpoint (blank to disable web.search)", cfg.SearchEndpoint)
				rpmStr := prompt("Max requests per minute", strconv.Itoa(cfg.MaxRequestsPerMin))
				if n, nerr := strconv.Atoi(rpmStr); nerr == nil && n > 0 {
					cfg.MaxRequestsPerMin = n
				}
			}

			if err := cfg.Validate(); err != nil {
				return err
			}

			fmt.Fprintln(cmd.OutOrStdout(), "\nEffective Web MCP policy:")
			fmt.Fprintf(cmd.OutOrStdout(), "  Mode           : %s\n", cfg.Mode)
			if cfg.Mode == "flaresolverr" {
				fmt.Fprintf(cmd.OutOrStdout(), "  FlareSolverr   : %s\n", cfg.FlareSolverrURL)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "  Allowed domains: %v\n", cfg.AllowedDomains)
			if cfg.SearchEndpoint != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "  Search endpoint: %s\n", cfg.SearchEndpoint)
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "  Search endpoint: (disabled — web.fetch only)")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "  Rate limit     : %d req/min\n", cfg.MaxRequestsPerMin)

			if err := webmcp.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved %s (mode 0600). Run 'lma connect' or 'lma web connect' to activate.\n", cfgPath)
			return nil
		},
	}
	setup.Flags().String("mode", "direct", "retrieval mode: direct or flaresolverr")
	setup.Flags().String("flaresolverr-url", "", "optional local FlareSolverr endpoint (e.g. http://127.0.0.1:8191/v1)")
	setup.Flags().String("search-url", "", "optional configured search provider endpoint")
	setup.Flags().StringSlice("allow-domain", nil, "explicitly permitted target domains")
	setup.Flags().Int("max-rpm", 20, "maximum requests per minute")
	setup.Flags().Bool("non-interactive", false, "skip interactive prompts")

	disable := &cobra.Command{
		Use:   "disable",
		Short: "Disable the web MCP server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := webmcp.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg := webmcp.DefaultConfig()
			cfg.Enabled = false
			if err := webmcp.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Web MCP server disabled.")
			return nil
		},
	}

	status := &cobra.Command{
		Use:   "status",
		Short: "Show effective web MCP configuration (direct or FlareSolverr)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := webmcp.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg, err := webmcp.LoadConfig(cfgPath)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Config: %s | Enabled: %v | Mode: %s | FlareSolverr: %s | Domains: %v\n",
				cfgPath, cfg.Enabled, cfg.Mode, cfg.FlareSolverrURL, cfg.AllowedDomains)
			return nil
		},
	}

	connect := &cobra.Command{
		Use:   "connect",
		Short: "Connect the local web MCP server (direct or FlareSolverr) to LMA over an outbound tunnel",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			if strings.TrimSpace(cfgPath) == "" {
				var err error
				cfgPath, err = webmcp.DefaultConfigPath()
				if err != nil {
					return err
				}
			}
			cfg, err := webmcp.LoadConfig(cfgPath)
			if err != nil {
				return fmt.Errorf("load web.yaml (run 'lma web setup' first): %w", err)
			}
			if !cfg.Enabled {
				return fmt.Errorf("web MCP server is disabled in %s; run 'lma web setup' to enable", cfgPath)
			}
			webSrv, err := webmcp.NewServer(cfg, nil, nil)
			if err != nil {
				return err
			}

			configPath, credPath, err := configFiles()
			if err != nil {
				return err
			}
			profiles, err := loadProfiles(configPath)
			if err != nil {
				return err
			}
			serverFlag, _ := cmd.Flags().GetString("server")
			profileFlag, _ := cmd.Flags().GetString("profile")
			serverURL, profile, err := resolveServerURL(serverFlag, os.Getenv("LMA_SERVER_URL"), profileFlag, profiles)
			if err != nil {
				return err
			}
			cred, err := loadBoundCredential(credPath, profile, serverURL)
			if err != nil {
				return err
			}

			host, _ := os.Hostname()
			agent, err := connector.NewAgent(connector.AgentConfig{
				ServerURL:     serverURL,
				ConnectorID:   cred.ConnectorID,
				Token:         cred.AccessToken,
				DeviceName:    host + "-web",
				ClientVersion: Version,
				WebMCP:        webSrv,
				Logger:        slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil)),
			})
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			fmt.Fprintf(cmd.OutOrStdout(), "Connecting web MCP server (mode=%s, domains=%v) to %s (profile=%s)...\n", cfg.Mode, cfg.AllowedDomains, serverURL, profile)
			return agent.Run(ctx)
		},
	}
	connect.Flags().String("config", "", "path to web.yaml")
	connect.Flags().String("server", "", "LMA server URL override")
	connect.Flags().String("profile", "", "named server profile")

	cmd.AddCommand(setup, connect, status, disable)
	return cmd
}

func newSpeechCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "speech",
		Short: "Configure opt-in local STT and TTS speech providers (disabled by default)",
	}

	setup := &cobra.Command{
		Use:   "setup",
		Short: "Guided or flag-driven setup for local STT and/or Voicevox TTS endpoints",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := speech.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg := speech.DefaultConfig()
			if existing, lerr := speech.LoadConfig(cfgPath); lerr == nil {
				cfg = existing
			}
			cfg.Enabled = true

			nonInteractive, _ := cmd.Flags().GetBool("non-interactive")
			if cmd.Flags().Changed("stt-url") {
				cfg.STTEndpoint, _ = cmd.Flags().GetString("stt-url")
			}
			if cmd.Flags().Changed("tts-url") {
				cfg.TTSEndpoint, _ = cmd.Flags().GetString("tts-url")
			}

			if !nonInteractive && !cmd.Flags().Changed("stt-url") && !cmd.Flags().Changed("tts-url") {
				reader := bufio.NewReader(cmd.InOrStdin())
				prompt := func(label, def string) string {
					if def != "" {
						fmt.Fprintf(cmd.OutOrStdout(), "%s [%s]: ", label, def)
					} else {
						fmt.Fprintf(cmd.OutOrStdout(), "%s: ", label)
					}
					line, _ := reader.ReadString('\n')
					line = strings.TrimSpace(line)
					if line == "" {
						return def
					}
					return line
				}
				fmt.Fprintln(cmd.OutOrStdout(), "=== LMA Local Speech Provider Setup ===")
				cfg.STTEndpoint = prompt("OpenAI-compatible STT endpoint (blank to skip, e.g. http://127.0.0.1:8000/v1/audio/transcriptions)", cfg.STTEndpoint)
				cfg.TTSEndpoint = prompt("Voicevox-compatible TTS base URL (blank to skip, e.g. http://127.0.0.1:50021)", cfg.TTSEndpoint)
			}

			if err := speech.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved speech provider config to %s (stt=%q tts=%q enabled=%v)\n", cfgPath, cfg.STTEndpoint, cfg.TTSEndpoint, cfg.Enabled)
			return nil
		},
	}
	setup.Flags().String("stt-url", "", "local OpenAI-compatible STT endpoint")
	setup.Flags().String("tts-url", "", "local Voicevox-compatible TTS base URL")
	setup.Flags().Bool("non-interactive", false, "skip interactive prompts")

	disable := &cobra.Command{
		Use:   "disable",
		Short: "Disable local speech providers",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := speech.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg := speech.DefaultConfig()
			cfg.Enabled = false
			if err := speech.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Speech providers disabled.")
			return nil
		},
	}

	cmd.AddCommand(setup, disable)
	return cmd
}

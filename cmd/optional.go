package cmd

import (
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/DarlingGoose/lma/internal/connector"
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
		Short: "Write user-only opencode.yaml for an explicit Git repository",
		RunE: func(cmd *cobra.Command, _ []string) error {
			repo, _ := cmd.Flags().GetString("repo")
			execMode, _ := cmd.Flags().GetString("execute")
			cfgPath, err := opencode.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg := opencode.DefaultConfig()
			if strings.TrimSpace(repo) != "" {
				abs, err := filepath.Abs(repo)
				if err != nil {
					return err
				}
				cfg.RepoPath = abs
			}
			if strings.TrimSpace(execMode) != "" {
				cfg.ExecuteMode = strings.ToLower(strings.TrimSpace(execMode))
			}
			if err := opencode.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved OpenCode workspace policy to %s (repo=%s execute=%s)\n", cfgPath, cfg.RepoPath, cfg.ExecuteMode)
			return nil
		},
	}
	setup.Flags().String("repo", "", "absolute path to Git repository (required)")
	setup.Flags().String("execute", "none", "sandbox execution mode: none|docker|kubernetes")

	status := &cobra.Command{
		Use:   "status",
		Short: "Show effective OpenCode workspace policy",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := opencode.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg, err := opencode.LoadConfig(cfgPath)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Repo: %s | Execute: %s | Network: %v\n", cfg.RepoPath, cfg.ExecuteMode, cfg.AllowNetwork)
			return nil
		},
	}

	connect := &cobra.Command{
		Use:   "connect",
		Short: "Connect the configured OpenCode coding workspace to LMA over an outbound tunnel",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := opencode.DefaultConfigPath()
			if err != nil {
				return err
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

			host, _ := os.Hostname()
			agent, err := connector.NewAgent(connector.AgentConfig{
				ServerURL:         serverURL,
				ConnectorID:       cred.ConnectorID,
				Token:             cred.AccessToken,
				DeviceName:        host + "-opencode",
				ClientVersion:     Version,
				OpenCodeWorkspace: mgr,
				Logger:            slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil)),
			})
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			fmt.Fprintf(cmd.OutOrStdout(), "Connecting OpenCode workspace (%s, execute=%s) to %s (profile=%s)...\n", filepath.Base(cfg.RepoPath), cfg.ExecuteMode, serverURL, profile)
			return agent.Run(ctx)
		},
	}
	connect.Flags().String("repo", "", "override absolute Git repository path")
	connect.Flags().String("execute", "", "override sandbox execution mode (none|docker|kubernetes)")
	connect.Flags().String("server", "", "LMA server URL override")
	connect.Flags().String("profile", "", "named server profile")

	cmd.AddCommand(setup, connect, status)
	return cmd
}

func newWebCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Configure the opt-in web search and fetch MCP server (disabled by default)",
	}

	setup := &cobra.Command{
		Use:   "setup",
		Short: "Configure direct or local FlareSolverr retrieval and allowed domains",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := webmcp.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg := webmcp.DefaultConfig()
			cfg.Enabled = true
			fsURL, _ := cmd.Flags().GetString("flaresolverr-url")
			searchURL, _ := cmd.Flags().GetString("search-url")
			domains, _ := cmd.Flags().GetStringSlice("allow-domain")
			if strings.TrimSpace(fsURL) != "" {
				cfg.Mode = "flaresolverr"
				cfg.FlareSolverrURL = strings.TrimSpace(fsURL)
			}
			cfg.SearchEndpoint = strings.TrimSpace(searchURL)
			cfg.AllowedDomains = domains
			if err := webmcp.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved web MCP config to %s (mode=%s domains=%v)\n", cfgPath, cfg.Mode, cfg.AllowedDomains)
			return nil
		},
	}
	setup.Flags().String("flaresolverr-url", "", "optional local FlareSolverr endpoint (e.g. http://127.0.0.1:8191/v1)")
	setup.Flags().String("search-url", "", "optional configured search provider endpoint")
	setup.Flags().StringSlice("allow-domain", nil, "explicitly permitted target domains")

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
		Short: "Configure local OpenAI-compatible STT and/or Voicevox TTS endpoints",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := speech.DefaultConfigPath()
			if err != nil {
				return err
			}
			cfg := speech.DefaultConfig()
			cfg.Enabled = true
			cfg.STTEndpoint, _ = cmd.Flags().GetString("stt-url")
			cfg.TTSEndpoint, _ = cmd.Flags().GetString("tts-url")
			if err := speech.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved speech provider config to %s (enabled=%v)\n", cfgPath, cfg.Enabled)
			return nil
		},
	}
	setup.Flags().String("stt-url", "", "local OpenAI-compatible STT endpoint")
	setup.Flags().String("tts-url", "", "local Voicevox-compatible TTS base URL")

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

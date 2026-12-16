package cmd

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/opencode"
	"github.com/DarlingGoose/lma/internal/pluginoauth"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/webmcp"
	"github.com/spf13/cobra"
)

func defaultMCPConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lma", "mcp.yaml"), nil
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func newConnectCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Connect local models, files, data, and MCP over one shared tunnel",
		Long:  "Runs a local Ollama or Strata model server, sandboxed files, private data store, and MCP connectors in a single process sharing one authenticated WebSocket+yamux tunnel to LMA.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			enableOllama := v.GetBool("ollama")
			enableStrata := v.GetBool("strata")
			enableModel := enableOllama || enableStrata

			// Files: enabled explicitly via --files/--files-config, or auto-enabled
			// when ~/.config/lma/files.yaml exists and --files=false was not passed.
			filesCfgPath := strings.TrimSpace(v.GetString("files-config"))
			filesExplicit := cmd.Flags().Changed("files") || filesCfgPath != ""
			enableFiles := v.GetBool("files") || filesCfgPath != ""
			if !filesExplicit {
				if defPath, err := files.DefaultConfigPath(); err == nil && fileExists(defPath) {
					enableFiles = true
					filesCfgPath = defPath
				}
			}

			// Data: enabled explicitly via --data/--data-config, or auto-enabled
			// when ~/.config/lma/data.yaml exists and --data=false was not passed.
			dataCfgPath := strings.TrimSpace(v.GetString("data-config"))
			dataExplicit := cmd.Flags().Changed("data") || dataCfgPath != ""
			enableData := v.GetBool("data") || dataCfgPath != ""
			if !dataExplicit {
				if defPath, err := resolveDataConfigPath(""); err == nil && fileExists(defPath) {
					enableData = true
					dataCfgPath = defPath
				}
			}

			// MCP: enabled explicitly via --mcp/--mcp-config, or auto-enabled
			// when ~/.config/lma/mcp.yaml exists and --mcp=false was not passed.
			mcpCfgPath := strings.TrimSpace(v.GetString("mcp-config"))
			mcpExplicit := cmd.Flags().Changed("mcp") || mcpCfgPath != ""
			enableMCP := v.GetBool("mcp") || mcpCfgPath != ""
			if !mcpExplicit {
				if defPath, err := defaultMCPConfigPath(); err == nil && fileExists(defPath) {
					enableMCP = true
					mcpCfgPath = defPath
				}
			} else if enableMCP && mcpCfgPath == "" {
				if defPath, err := defaultMCPConfigPath(); err == nil {
					mcpCfgPath = defPath
				}
			}

			// Web MCP (direct or local FlareSolverr): enabled explicitly via --web/--web-config,
			// or auto-enabled when ~/.config/lma/web.yaml exists and has enabled: true.
			webCfgPath := strings.TrimSpace(v.GetString("web-config"))
			webExplicit := cmd.Flags().Changed("web") || webCfgPath != ""
			enableWeb := v.GetBool("web") || webCfgPath != ""
			if !webExplicit {
				if defPath, err := webmcp.DefaultConfigPath(); err == nil && fileExists(defPath) {
					if wcfg, lerr := webmcp.LoadConfig(defPath); lerr == nil && wcfg.Enabled {
						enableWeb = true
						webCfgPath = defPath
					}
				}
			} else if enableWeb && webCfgPath == "" {
				if defPath, err := webmcp.DefaultConfigPath(); err == nil {
					webCfgPath = defPath
				}
			}

			// OpenCode remote coding workspace: enabled explicitly via --opencode/--opencode-config,
			// or auto-enabled when ~/.config/lma/opencode.yaml exists and --opencode=false was not passed.
			opencodeCfgPath := strings.TrimSpace(v.GetString("opencode-config"))
			opencodeExplicit := cmd.Flags().Changed("opencode") || opencodeCfgPath != ""
			enableOpenCode := v.GetBool("opencode") || opencodeCfgPath != ""
			if !opencodeExplicit {
				if defPath, err := opencode.DefaultConfigPath(); err == nil && fileExists(defPath) {
					enableOpenCode = true
					opencodeCfgPath = defPath
				}
			} else if enableOpenCode && opencodeCfgPath == "" {
				if defPath, err := opencode.DefaultConfigPath(); err == nil {
					opencodeCfgPath = defPath
				}
			}

			enablePlugins := v.GetBool("plugins")
			pluginsDir := strings.TrimSpace(v.GetString("plugins-dir"))
			if pluginsDir == "" {
				if defDir, err := plugins.DefaultPluginsDir(); err == nil {
					pluginsDir = defDir
				}
			}
			skillsDir := strings.TrimSpace(v.GetString("skills-dir"))
			if skillsDir == "" {
				if defDir, err := plugins.DefaultSkillsDir(); err == nil {
					skillsDir = defDir
				}
			}

			if !enableModel && !enableFiles && !enableData && !enableMCP && !enableWeb && !enablePlugins {
				return fmt.Errorf("no services enabled; enable --ollama, --strata, --files, --data, --web, --plugins, and/or --mcp-config")
			}

			configPath, credPath, err := configFiles()
			if err != nil {
				return err
			}
			profiles, err := loadProfiles(configPath)
			if err != nil {
				return fmt.Errorf("read profile config: %w", err)
			}
			flagServer := ""
			if cmd.Flags().Changed("server") {
				flagServer = v.GetString("server")
			}
			profileFlag := ""
			if cmd.Flags().Changed("profile") {
				profileFlag = v.GetString("profile")
			}
			serverURL, profile, err := resolveServerURL(flagServer, os.Getenv("LMA_SERVER_URL"), profileFlag, profiles)
			if err != nil {
				return err
			}
			cred, tokenProvider, err := connectorCredential(v.GetString("credential-file"), credPath, profile, serverURL)
			if err != nil {
				return err
			}

			go checkAndPrintCLIUpdate(cmd.Context(), cmd.ErrOrStderr(), serverURL, false)

			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			runCtx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			activeServices := make([]string, 0, 4)
			if enableModel {
				if enableStrata {
					activeServices = append(activeServices, "strata")
				} else {
					activeServices = append(activeServices, "ollama")
				}
			}

			var sb *files.Sandbox
			if enableFiles {
				fcfg, _, err := files.LoadEffectiveConfig(filesCfgPath, files.FlagOverrides{}, os.Getenv)
				if err != nil {
					return fmt.Errorf("load files config: %w", err)
				}
				sb, err = files.NewSandbox(fcfg, nil)
				if err != nil {
					return fmt.Errorf("initialize file sandbox: %w", err)
				}
				defer sb.Close()
				activeServices = append(activeServices, fmt.Sprintf("files(%s)", sb.FriendlyName()))
			}

			var ls *datastore.LocalStore
			var localOAuthResolver *pluginoauth.Resolver
			if enableData {
				resolvedDataCfg, err := resolveDataConfigPath(dataCfgPath)
				if err != nil {
					return err
				}
				dataCfg, err := datastore.LoadConfig(resolvedDataCfg)
				if err != nil {
					return fmt.Errorf("load data config: %w", err)
				}
				key, err := datastore.LoadKeyFromConfig(dataCfg)
				if err != nil {
					return err
				}
				ls, err = datastore.OpenLocalStore(dataCfg.StorageDir, key)
				if err != nil {
					return err
				}
				defer ls.Close()
				localOAuthResolver = pluginoauth.NewResolver(func(_ context.Context, _ string) (datastore.Backend, datastore.StorageMode, error) {
					return ls, datastore.ModeLocal, nil
				}, nil)
				activeServices = append(activeServices, "data")
			}

			localTokenProvider := func(ctx context.Context, serverID, provider string) (mcp.CallAuth, error) {
				if ls == nil || localOAuthResolver == nil {
					return mcp.CallAuth{}, pluginoauth.ErrAuthRequired
				}
				key := provider
				if key == "" {
					key = serverID
				}
				found, err := ls.FindOAuthCredentialByIntegration(ctx, key)
				if err != nil {
					return mcp.CallAuth{}, err
				}
				cred, err := localOAuthResolver.ResolveValidToken(ctx, found.UserID, found.IntegrationKey)
				if err != nil {
					return mcp.CallAuth{}, err
				}
				return mcp.CallAuth{AccessToken: cred.AccessToken, TokenType: cred.TokenType}, nil
			}
			localStaticProvider := func(ctx context.Context, serverID, key, kind, origin string) (mcp.CallAuth, error) {
				if ls == nil {
					return mcp.CallAuth{}, pluginoauth.ErrAuthRequired
				}
				found, err := ls.FindDefaultPluginCredential(ctx, key)
				if err != nil || found.Kind != kind {
					return mcp.CallAuth{}, pluginoauth.ErrAuthRequired
				}
				if origin != "" {
					u, err := url.Parse(origin)
					if err != nil || !strings.EqualFold(found.AllowedOrigin, u.Scheme+"://"+u.Host) {
						return mcp.CallAuth{}, pluginoauth.ErrAuthRequired
					}
				} else if found.AllowedOrigin != "" {
					return mcp.CallAuth{}, pluginoauth.ErrAuthRequired
				}
				if kind == "basic" {
					return mcp.CallAuth{AccessToken: base64.StdEncoding.EncodeToString([]byte(found.Username + ":" + found.Secret)), TokenType: "Basic"}, nil
				}
				return mcp.CallAuth{AccessToken: found.Secret, TokenType: "Bearer"}, nil
			}

			var pluginRes plugins.LoadResult
			var pluginRunner *plugins.CommandRunner
			if enablePlugins && pluginsDir != "" {
				pluginRes = plugins.LoadDir(pluginsDir, logger)
				if pluginRes.Total > 0 || len(pluginRes.Errors) > 0 {
					fmt.Fprintf(
						cmd.OutOrStdout(),
						"Loaded %d of %d plugins from %s",
						len(pluginRes.Plugins), pluginRes.Total, pluginsDir,
					)
					if len(pluginRes.Errors) > 0 {
						fmt.Fprintf(cmd.OutOrStdout(), " (%d failed; see warnings)", len(pluginRes.Errors))
					}
					if pluginRes.Skipped > 0 {
						fmt.Fprintf(cmd.OutOrStdout(), " (%d disabled)", pluginRes.Skipped)
					}
					fmt.Fprintln(cmd.OutOrStdout())
				}
				pluginRunner = plugins.NewCommandRunner(pluginRes.CommandPlugins(), logger)
				if ls != nil {
					pluginRunner.SetTokenProvider(localTokenProvider)
					pluginRunner.SetStaticCredentialProvider(localStaticProvider)
				}
				if pluginRunner.Count() > 0 {
					activeServices = append(activeServices, fmt.Sprintf("plugins(%d)", pluginRunner.Count()))
				}
				allowRemotePluginInstall := profiles.AllowRemotePluginInstall
				if cmd.Flags().Changed("allow-remote-plugin-install") || os.Getenv("LMA_ALLOW_REMOTE_PLUGIN_INSTALL") != "" {
					allowRemotePluginInstall = v.GetBool("allow-remote-plugin-install")
				}
				if allowRemotePluginInstall {
					activeServices = append(activeServices, "remote-plugin-install")
				}
			}

			var mgr *mcp.Manager
			var mergedMCPCfg mcp.Config
			if enableMCP && mcpCfgPath != "" {
				mcpCfg, err := mcp.LoadConfig(mcpCfgPath)
				if err != nil {
					return fmt.Errorf("load mcp config: %w", err)
				}
				mergedMCPCfg = mcpCfg
			}
			// MCP servers declared by installed plugin manifests. Each one is
			// validated independently so a single bad manifest cannot disable
			// every other MCP server on the connector.
			var pluginMCPs []mcp.ServerConfig
			if !mcpExplicit || enableMCP {
				for _, ps := range pluginRes.MCPConfigs() {
					if err := ps.NormalizeAndValidate(); err != nil {
						logger.Warn("skipping mcp server from plugin", "server_id", ps.ID, "error", err)
						continue
					}
					pluginMCPs = append(pluginMCPs, ps)
				}
			}
			if len(mergedMCPCfg.Servers) > 0 || len(pluginMCPs) > 0 {
				mgr, err = mcp.NewManager(mergedMCPCfg, effectiveCLIVersion(), logger)
				if err != nil {
					logger.Warn("mcp manager initialization failed; continuing without mcp servers", "error", err)
					mgr = nil
				} else {
					if ls != nil {
						mgr.SetTokenProvider(localTokenProvider)
						mgr.SetStaticCredentialProvider(localStaticProvider)
					}
					if err := mgr.Start(runCtx); err != nil {
						logger.Warn("one or more mcp servers failed to start; continuing", "error", err)
					}
					if len(pluginMCPs) > 0 {
						if err := mgr.SyncDynamicServers(runCtx, pluginMCPs); err != nil {
							logger.Warn("failed to start mcp servers from plugins", "error", err)
						}
					}
					defer mgr.Close()
					activeServices = append(activeServices, "mcp")
				}
			}

			var webSrv *webmcp.Server
			if enableWeb && webCfgPath != "" {
				webCfg, err := webmcp.LoadConfig(webCfgPath)
				if err != nil {
					return fmt.Errorf("load web config: %w", err)
				}
				if webCfg.Enabled {
					webSrv, err = webmcp.NewServer(webCfg, nil, nil)
					if err != nil {
						return fmt.Errorf("initialize web MCP server: %w", err)
					}
					activeServices = append(activeServices, fmt.Sprintf("web(%s)", webCfg.Mode))
				}
			}

			var ocMgr *opencode.WorkspaceManager
			if enableOpenCode && opencodeCfgPath != "" {
				ocCfg, err := opencode.LoadConfig(opencodeCfgPath)
				if err != nil {
					return fmt.Errorf("load opencode config: %w", err)
				}
				ocMgr, err = opencode.NewWorkspaceManager(ocCfg)
				if err != nil {
					return fmt.Errorf("initialize opencode workspace: %w", err)
				}
				defer ocMgr.Close()
				activeServices = append(activeServices, fmt.Sprintf("opencode(%d)", len(ocMgr.RepoLabels())))
			}

			maxRAMPct := 90
			if profiles.MaxRAMPercent > 0 {
				maxRAMPct = profiles.MaxRAMPercent
			}
			if cmd.Flags().Changed("max-ram-percent") || os.Getenv("LMA_MAX_RAM_PERCENT") != "" {
				maxRAMPct = v.GetInt("max-ram-percent")
			}
			maxVRAMPct := 90
			if profiles.MaxVRAMPercent > 0 {
				maxVRAMPct = profiles.MaxVRAMPercent
			}
			if cmd.Flags().Changed("max-vram-percent") || os.Getenv("LMA_MAX_VRAM_PERCENT") != "" {
				maxVRAMPct = v.GetInt("max-vram-percent")
			}
			watchFilesPath := filesCfgPath
			if watchFilesPath == "" && (!filesExplicit || enableFiles) {
				if defPath, err := files.DefaultConfigPath(); err == nil {
					watchFilesPath = defPath
				}
			}
			watchOpenCodePath := opencodeCfgPath
			if watchOpenCodePath == "" && (!opencodeExplicit || enableOpenCode) {
				if defPath, err := opencode.DefaultConfigPath(); err == nil {
					watchOpenCodePath = defPath
				}
			}
			watchWebPath := webCfgPath
			if watchWebPath == "" && (!webExplicit || enableWeb) {
				if defPath, err := webmcp.DefaultConfigPath(); err == nil {
					watchWebPath = defPath
				}
			}
			allowRemotePluginEdit := true
			if profiles.AllowRemotePluginEdit != nil {
				allowRemotePluginEdit = *profiles.AllowRemotePluginEdit
			}
			if cmd.Flags().Changed("allow-remote-plugin-edit") || os.Getenv("LMA_ALLOW_REMOTE_PLUGIN_EDIT") != "" {
				allowRemotePluginEdit = v.GetBool("allow-remote-plugin-edit")
			}
			allowRemoteConfigEdit := profiles.AllowRemoteConfigEdit
			if cmd.Flags().Changed("allow-remote-config-edit") || os.Getenv("LMA_ALLOW_REMOTE_CONFIG_EDIT") != "" {
				allowRemoteConfigEdit = v.GetBool("allow-remote-config-edit")
			}
			agent, err := connector.NewAgent(connector.AgentConfig{
				ServerURL:         serverURL,
				ConnectorID:       cred.ConnectorID,
				Token:             cred.AccessToken,
				TokenProvider:     tokenProvider,
				DeviceName:        v.GetString("device-name"),
				ClientVersion:     effectiveCLIVersion(),
				Capacity:          v.GetInt("capacity"),
				HeartbeatInterval: v.GetDuration("heartbeat-interval"),
				Logger:            logger,
				EnableOllama:      enableModel,
				ModelProvider: func() string {
					if enableStrata {
						return "strata"
					}
					return "ollama"
				}(),
				OllamaURL:                  v.GetString("ollama-url"),
				StrataURL:                  v.GetString("strata-url"),
				StrataAPIKey:               v.GetString("strata-api-key"),
				AllowRemoteStrata:          v.GetBool("allow-remote-strata"),
				AllowRemoteOllama:          v.GetBool("allow-remote-ollama"),
				MaxRAMPercent:              maxRAMPct,
				MaxVRAMPercent:             maxVRAMPct,
				DisableAutoUnloadOnGPUBusy: !v.GetBool("auto-unload-on-gpu-busy"),
				FileSandbox:                sb,
				MCPManager:                 mgr,
				WebMCP:                     webSrv,
				OpenCodeWorkspace:          ocMgr,
				PluginRunner:               pluginRunner,
				PluginsDir:                 pluginsDir,
				SkillsDir:                  skillsDir,
				AllowRemotePluginInstall: func() bool {
					if cmd.Flags().Changed("allow-remote-plugin-install") || os.Getenv("LMA_ALLOW_REMOTE_PLUGIN_INSTALL") != "" {
						return v.GetBool("allow-remote-plugin-install")
					}
					return profiles.AllowRemotePluginInstall
				}(),
				DisableRemotePluginEdit: !allowRemotePluginEdit,
				AllowRemoteConfigEdit:   allowRemoteConfigEdit,
				FilesConfigPath:         watchFilesPath,
				OpenCodeConfigPath:      watchOpenCodePath,
				WebConfigPath:           watchWebPath,
				DisableRemoteUpdate:     v.GetBool("no-remote-update"),
				DataStore:               ls,
			})
			if err != nil {
				return err
			}
			watchPluginsDir := ""
			if enablePlugins {
				watchPluginsDir = pluginsDir
			}
			newConfigHotReloader(agent, hotReloadOpts{
				FilesPath:    watchFilesPath,
				OpenCodePath: watchOpenCodePath,
				WebPath:      watchWebPath,
				PluginsDir:   watchPluginsDir,
				PluginRunner: pluginRunner,
				Logger:       logger,
			}).start(runCtx)

			fmt.Fprintf(
				cmd.OutOrStdout(),
				"Connecting device %s (profile %s) to %s [services: %s]...\n",
				cred.ConnectorID, profile, serverURL, strings.Join(activeServices, ", "),
			)
			return agent.Run(runCtx)
		},
	}

	cmd.Flags().Bool("ollama", true, "enable local Ollama connector on this tunnel")
	cmd.Flags().Bool("strata", false, "use a local Strata server as the model backend on this tunnel")
	cmd.Flags().String("ollama-url", connector.DefaultOllamaURL, "local Ollama base URL (loopback by default)")
	cmd.Flags().String("strata-url", connector.DefaultStrataURL, "local Strata base URL (loopback by default)")
	cmd.Flags().String("strata-api-key", "", "Strata API key (prefer LMA_STRATA_API_KEY environment variable)")
	cmd.Flags().Bool("allow-remote-strata", false, "allow connecting to a non-loopback Strata URL")
	cmd.Flags().Bool("allow-remote-ollama", false, "allow connecting to a non-loopback Ollama URL")
	cmd.Flags().Int("max-ram-percent", 90, "reject new inference when host RAM usage reaches this percent (1-100, 0=unlimited)")
	cmd.Flags().Int("max-vram-percent", 90, "reject new inference when host GPU VRAM usage reaches this percent (1-100, 0=unlimited)")
	cmd.Flags().Bool("auto-unload-on-gpu-busy", true, "automatically unload idle Ollama models when an external app (e.g. game) uses significant GPU/VRAM")
	cmd.Flags().Bool("files", false, "enable sandboxed local files connector (auto-enabled when ~/.config/lma/files.yaml exists)")
	cmd.Flags().String("files-config", "", "optional path to files.yaml")
	cmd.Flags().Bool("mcp", false, "enable local MCP connector (auto-enabled when ~/.config/lma/mcp.yaml exists)")
	cmd.Flags().String("mcp-config", "", "optional YAML file defining approved local MCP servers")
	cmd.Flags().Bool("data", false, "enable personal local private data store (auto-enabled when ~/.config/lma/data.yaml exists)")
	cmd.Flags().String("data-config", "", "optional path to data.yaml when --data is enabled")
	cmd.Flags().Bool("web", false, "enable local web search/fetch MCP server (direct or FlareSolverr; auto-enabled when ~/.config/lma/web.yaml has enabled: true)")
	cmd.Flags().String("web-config", "", "optional path to web.yaml")
	cmd.Flags().Bool("opencode", false, "enable isolated OpenCode coding workspace (auto-enabled when ~/.config/lma/opencode.yaml exists)")
	cmd.Flags().String("opencode-config", "", "optional path to opencode.yaml")
	cmd.Flags().Bool("plugins", true, "auto-load YAML plugins from ~/.config/lma/plugins/")
	cmd.Flags().String("plugins-dir", "", "optional directory containing plugin YAML files")
	cmd.Flags().String("skills-dir", "", "optional directory containing local SKILL.md files (default ~/.config/lma/skills)")
	cmd.Flags().Bool("allow-remote-plugin-install", false, "opt-in: allow the connector owner to install/enable/disable/uninstall plugins remotely from the Plugin Store UI")
	cmd.Flags().Bool("allow-remote-plugin-edit", true, "allow the connector owner to view/edit/validate installed plugin YAML files from the browser (default true)")
	cmd.Flags().Bool("allow-remote-config-edit", false, "opt-in: allow the connector owner to view/edit/validate web.yaml, files.yaml, and opencode.yaml from the browser")
	cmd.Flags().Bool("no-remote-update", false, "disable owner-triggered remote CLI self-update and restart on this connector")
	cmd.Flags().String("profile", "", "local profile name")
	cmd.Flags().String("server", "", "API base URL override (must match profile credential origin)")
	cmd.Flags().String("credential-file", "", "read device credential from a mounted JSON file (LMA_CREDENTIAL_FILE)")
	cmd.Flags().String("device-name", "", "display name for this connector")
	cmd.Flags().Int("capacity", 4, "maximum concurrent streams handled by this connector")
	cmd.Flags().Duration("heartbeat-interval", 5*time.Second, "capability and health heartbeat interval")
	for _, key := range []string{
		"ollama", "strata", "ollama-url", "strata-url", "strata-api-key", "allow-remote-strata", "allow-remote-ollama", "max-ram-percent", "max-vram-percent", "auto-unload-on-gpu-busy",
		"files", "files-config",
		"mcp", "mcp-config",
		"data", "data-config",
		"web", "web-config",
		"opencode", "opencode-config",
		"plugins", "plugins-dir", "skills-dir", "allow-remote-plugin-install", "allow-remote-plugin-edit", "allow-remote-config-edit", "no-remote-update",
		"profile", "server", "credential-file", "device-name", "capacity", "heartbeat-interval",
	} {
		_ = v.BindPFlag(key, cmd.Flags().Lookup(key))
	}
	return cmd
}

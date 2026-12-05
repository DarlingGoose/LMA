package cmd

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/spf13/cobra"
)

func newMCPCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Publish local MCP servers (connect) or expose remote MCP tools to local clients (serve)",
	}
	cmd.AddCommand(newMCPConnectCommand())
	cmd.AddCommand(newMCPServeCommand())
	cmd.AddCommand(newMCPStatusCommand())
	cmd.AddCommand(newPluginAuthCommand())
	return cmd
}

func newMCPConnectCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Connect approved local MCP servers to LMA over an outbound tunnel",
		Long:  "Acts as an MCP client to locally configured MCP servers (stdio or loopback streamable HTTP) and advertises their tools through LMA's outbound tunnel. Commands and environment variables are loaded strictly from local CLI configuration.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			mcpCfgPath := v.GetString("mcp-config")
			if mcpCfgPath == "" {
				return fmt.Errorf("--mcp-config (or LMA_MCP_CONFIG) is required")
			}
			mcpCfg, err := mcp.LoadConfig(mcpCfgPath)
			if err != nil {
				return err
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
			cred, err := loadBoundCredential(credPath, profile, serverURL)
			if err != nil {
				return err
			}

			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			mgr, err := mcp.NewManager(mcpCfg, Version, logger)
			if err != nil {
				return err
			}
			runCtx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			if err := mgr.Start(runCtx); err != nil {
				return err
			}
			defer mgr.Close()

			agent, err := connector.NewAgent(connector.AgentConfig{
				ServerURL:         serverURL,
				ConnectorID:       cred.ConnectorID,
				Token:             cred.AccessToken,
				DeviceName:        v.GetString("device-name"),
				ClientVersion:     Version,
				Capacity:          v.GetInt("capacity"),
				HeartbeatInterval: v.GetDuration("heartbeat-interval"),
				Logger:            logger,
				MCPManager:        mgr,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Connecting MCP connector %s (profile %s) to %s...\n", cred.ConnectorID, profile, serverURL)
			return agent.Run(runCtx)
		},
	}

	cmd.Flags().String("mcp-config", "", "YAML file defining approved local MCP servers (required)")
	cmd.Flags().String("profile", "", "local profile name (defaults to active_profile in config.yaml)")
	cmd.Flags().String("server", "", "API base URL override (must match profile credential origin)")
	cmd.Flags().String("device-name", "", "display name for this connector (defaults to hostname)")
	cmd.Flags().Int("capacity", 4, "maximum concurrent MCP tool calls handled by this device")
	cmd.Flags().Duration("heartbeat-interval", 5*time.Second, "capability and health heartbeat interval")
	for _, key := range []string{"mcp-config", "profile", "server", "device-name", "capacity", "heartbeat-interval"} {
		_ = v.BindPFlag(key, cmd.Flags().Lookup(key))
	}
	return cmd
}

func newMCPStatusCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Validate local MCP server config and inspect discovered tools",
		RunE: func(cmd *cobra.Command, _ []string) error {
			mcpCfgPath := v.GetString("mcp-config")
			if mcpCfgPath == "" {
				return fmt.Errorf("--mcp-config (or LMA_MCP_CONFIG) is required")
			}
			mcpCfg, err := mcp.LoadConfig(mcpCfgPath)
			if err != nil {
				return err
			}
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
			mgr, err := mcp.NewManager(mcpCfg, Version, logger)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Second)
			defer cancel()
			if err := mgr.Start(ctx); err != nil {
				return err
			}
			defer mgr.Close()

			capSnap, _ := mgr.Snapshot()
			out := cmd.OutOrStdout()
			if len(capSnap.Servers) == 0 {
				fmt.Fprintln(out, "No enabled MCP servers configured.")
				return nil
			}
			for _, srv := range capSnap.Servers {
				status := "unhealthy"
				if srv.Healthy {
					status = "healthy"
				}
				fmt.Fprintf(out, "MCP Server %s (%s, %s, protocol=%s): %s (%d tools)\n",
					srv.ID, srv.Name, srv.Transport, srv.ProtocolVersion, status, len(srv.Tools))
				for _, t := range srv.Tools {
					confirm := ""
					if t.RequireConfirmation {
						confirm = " [confirmation required]"
					}
					fmt.Fprintf(out, "  - %s%s\n", t.Name, confirm)
				}
			}
			return nil
		},
	}
	cmd.Flags().String("mcp-config", "", "YAML file defining approved local MCP servers (required)")
	_ = v.BindPFlag("mcp-config", cmd.Flags().Lookup("mcp-config"))
	return cmd
}

func newMCPServeCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Expose authorized remote LMA MCP tools to a local MCP client",
		Long: "Acts as a local MCP server (stdio by default, or an explicit authenticated loopback HTTP listener) " +
			"for desktop editors and agents, forwarding authorized tool discovery and calls upstream to the LMA API. " +
			"Use 'lma mcp connect' to publish local MCP servers to LMA; use 'lma mcp serve' to consume remote tools.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			transport := strings.ToLower(strings.TrimSpace(v.GetString("transport")))
			if transport == "" {
				transport = "stdio"
			}
			listenAddr := strings.TrimSpace(v.GetString("listen"))
			if transport == "stdio" && listenAddr != "" {
				return fmt.Errorf("--listen requires --transport http")
			}
			if transport != "stdio" && transport != "http" {
				return fmt.Errorf("unsupported --transport %q (must be stdio or http)", transport)
			}
			if transport == "http" {
				if listenAddr == "" {
					return fmt.Errorf("--listen (loopback host:port, e.g. 127.0.0.1:8765) is required when --transport http")
				}
				if err := mcp.ValidateLoopbackListen(listenAddr); err != nil {
					return err
				}
			}

			scope := strings.TrimSpace(v.GetString("scope"))
			workspace := strings.TrimSpace(v.GetString("workspace"))
			if workspace != "" {
				wsScope := "workspace:" + workspace
				if scope != "" && scope != wsScope {
					return fmt.Errorf("cannot specify both --scope %q and --workspace %q", scope, workspace)
				}
				scope = wsScope
			}
			connectorID := strings.TrimSpace(v.GetString("connector"))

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
			cred, err := loadBoundCredential(credPath, profile, serverURL)
			if err != nil {
				return err
			}

			// All logs go strictly to stderr so stdout remains clean JSON-RPC for stdio clients.
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
			gw, err := mcp.NewGateway(mcp.GatewayConfig{
				ServerURL:     serverURL,
				AccessToken:   cred.AccessToken,
				Scope:         scope,
				ConnectorID:   connectorID,
				ClientVersion: Version,
				Timeout:       v.GetDuration("timeout"),
				Logger:        logger,
			})
			if err != nil {
				return err
			}

			runCtx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			if transport == "stdio" {
				return gw.ServeStdio(runCtx, cmd.InOrStdin(), cmd.OutOrStdout())
			}

			// Explicit loopback HTTP mode: require or generate a private 0600 bearer token.
			localToken := strings.TrimSpace(os.Getenv("LMA_MCP_LOCAL_TOKEN"))
			tokenFile := strings.TrimSpace(v.GetString("local-token-file"))
			if localToken == "" {
				localToken, err = mcp.GenerateLocalToken()
				if err != nil {
					return fmt.Errorf("generate local loopback token: %w", err)
				}
				if tokenFile == "" {
					cacheDir, cerr := os.UserCacheDir()
					if cerr != nil {
						return fmt.Errorf("resolve cache dir for loopback token file: %w", cerr)
					}
					tokenFile = filepath.Join(cacheDir, "lma", "mcp-gateway.token")
				}
				if err := mcp.WritePrivateTokenFile(tokenFile, localToken); err != nil {
					return fmt.Errorf("write local loopback token file: %w", err)
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "LMA MCP loopback HTTP gateway listening on http://%s/mcp (profile=%s, token file=%s)\n", listenAddr, profile, tokenFile)
			} else {
				fmt.Fprintf(cmd.ErrOrStderr(), "LMA MCP loopback HTTP gateway listening on http://%s/mcp (profile=%s, using LMA_MCP_LOCAL_TOKEN)\n", listenAddr, profile)
			}
			return gw.ServeHTTP(runCtx, listenAddr, localToken)
		},
	}

	cmd.Flags().String("profile", "", "signed-in profile name (defaults to active_profile in config.yaml)")
	cmd.Flags().String("server", "", "API base URL override (must match profile credential origin)")
	cmd.Flags().String("scope", "", "optional fixed scope filter (e.g. user:<id> or workspace:<id>)")
	cmd.Flags().String("workspace", "", "optional fixed workspace ID filter (shorthand for --scope workspace:<id>)")
	cmd.Flags().String("connector", "", "optional fixed connector ID filter")
	cmd.Flags().String("transport", "stdio", "local MCP transport: stdio (default) or http (loopback only)")
	cmd.Flags().String("listen", "", "loopback host:port for --transport http (e.g. 127.0.0.1:8765)")
	cmd.Flags().String("local-token-file", "", "0600 file path for generated loopback HTTP bearer token")
	cmd.Flags().Duration("timeout", mcp.DefaultCallTimeout, "default per-tool-call timeout")
	for _, key := range []string{"profile", "server", "scope", "workspace", "connector", "transport", "listen", "local-token-file", "timeout"} {
		_ = v.BindPFlag(key, cmd.Flags().Lookup(key))
	}
	return cmd
}

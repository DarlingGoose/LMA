package cmd

import (
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/spf13/cobra"
)

func newConnectCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Connect local Ollama and/or MCP servers over one shared outbound tunnel",
		Long:  "Runs local Ollama and/or MCP connectors in a single process sharing one authenticated WebSocket+yamux tunnel to LMA.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			enableOllama := v.GetBool("ollama")
			mcpCfgPath := v.GetString("mcp-config")
			enableData := v.GetBool("data")
			if !enableOllama && mcpCfgPath == "" && !enableData {
				return fmt.Errorf("enable --ollama, --data, and/or pass --mcp-config to connect at least one service")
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
			runCtx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			var mgr *mcp.Manager
			if mcpCfgPath != "" {
				mcpCfg, err := mcp.LoadConfig(mcpCfgPath)
				if err != nil {
					return err
				}
				mgr, err = mcp.NewManager(mcpCfg, Version, logger)
				if err != nil {
					return err
				}
				if err := mgr.Start(runCtx); err != nil {
					return err
				}
				defer mgr.Close()
			}

			var ls *datastore.LocalStore
			if enableData {
				dataCfgPath, err := resolveDataConfigPath(v.GetString("data-config"))
				if err != nil {
					return err
				}
				dataCfg, err := datastore.LoadConfig(dataCfgPath)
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
			}

			agent, err := connector.NewAgent(connector.AgentConfig{
				ServerURL:         serverURL,
				ConnectorID:       cred.ConnectorID,
				Token:             cred.AccessToken,
				DeviceName:        v.GetString("device-name"),
				ClientVersion:     Version,
				Capacity:          v.GetInt("capacity"),
				HeartbeatInterval: v.GetDuration("heartbeat-interval"),
				Logger:            logger,
				EnableOllama:      enableOllama,
				OllamaURL:         v.GetString("ollama-url"),
				AllowRemoteOllama: v.GetBool("allow-remote-ollama"),
				MCPManager:        mgr,
				DataStore:         ls,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Connecting device %s (profile %s) to %s...\n", cred.ConnectorID, profile, serverURL)
			return agent.Run(runCtx)
		},
	}

	cmd.Flags().Bool("ollama", true, "enable local Ollama connector on this tunnel")
	cmd.Flags().String("ollama-url", connector.DefaultOllamaURL, "local Ollama base URL (loopback by default)")
	cmd.Flags().Bool("allow-remote-ollama", false, "allow connecting to a non-loopback Ollama URL")
	cmd.Flags().String("mcp-config", "", "optional YAML file defining approved local MCP servers")
	cmd.Flags().Bool("data", false, "enable personal local private data store on this tunnel")
	cmd.Flags().String("data-config", "", "optional path to data.yaml when --data is enabled")
	cmd.Flags().String("profile", "", "local profile name")
	cmd.Flags().String("server", "", "API base URL override (must match profile credential origin)")
	cmd.Flags().String("device-name", "", "display name for this connector")
	cmd.Flags().Int("capacity", 4, "maximum concurrent streams handled by this connector")
	cmd.Flags().Duration("heartbeat-interval", 5*time.Second, "capability and health heartbeat interval")
	for _, key := range []string{"ollama", "ollama-url", "allow-remote-ollama", "mcp-config", "data", "data-config", "profile", "server", "device-name", "capacity", "heartbeat-interval"} {
		_ = v.BindPFlag(key, cmd.Flags().Lookup(key))
	}
	return cmd
}

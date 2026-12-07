package cmd

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/spf13/cobra"
)

func newOllamaCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ollama",
		Short: "Connect a local Ollama instance to LMA or inspect local status",
	}
	cmd.AddCommand(newOllamaConnectCommand())
	cmd.AddCommand(newOllamaStatusCommand())
	return cmd
}

func newOllamaConnectCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Connect local Ollama to the configured LMA server over an outbound tunnel",
		Long:  "Connects a local Ollama instance to LMA using the authenticated profile's device token. Precedence: CLI flags > LMA_* environment variables > config file > built-in defaults.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cfgPath := v.GetString("config"); cfgPath != "" {
				v.SetConfigFile(cfgPath)
				if err := v.ReadInConfig(); err != nil {
					return fmt.Errorf("read ollama config: %w", err)
				}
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
			envServer := os.Getenv("LMA_SERVER_URL")
			profileFlag := ""
			if cmd.Flags().Changed("profile") {
				profileFlag = v.GetString("profile")
			}
			serverURL, profile, err := resolveServerURL(flagServer, envServer, profileFlag, profiles)
			if err != nil {
				return err
			}
			cred, tokenProvider, err := connectorCredential(v.GetString("credential-file"), credPath, profile, serverURL)
			if err != nil {
				return err
			}

			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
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
			agent, err := connector.NewAgent(connector.AgentConfig{
				ServerURL:         serverURL,
				ConnectorID:       cred.ConnectorID,
				Token:             cred.AccessToken,
				TokenProvider:     tokenProvider,
				DeviceName:        v.GetString("device-name"),
				ClientVersion:     Version,
				EnableOllama:      true,
				OllamaURL:         v.GetString("ollama-url"),
				AllowRemoteOllama: v.GetBool("allow-remote-ollama"),
				MaxRAMPercent:     maxRAMPct,
				MaxVRAMPercent:    maxVRAMPct,
				Capacity:          v.GetInt("capacity"),
				HeartbeatInterval: v.GetDuration("heartbeat-interval"),
				Logger:            logger,
			})
			if err != nil {
				return err
			}

			runCtx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			fmt.Fprintf(cmd.OutOrStdout(), "Connecting device %s (profile %s) to %s...\n", cred.ConnectorID, profile, serverURL)
			return agent.Run(runCtx)
		},
	}

	cmd.Flags().String("config", "", "optional YAML config file for ollama connector settings")
	cmd.Flags().String("profile", "", "local profile name (defaults to active_profile in config.yaml)")
	cmd.Flags().String("server", "", "API base URL override (must match profile credential origin)")
	cmd.Flags().String("credential-file", "", "read device credential from a mounted JSON file (LMA_CREDENTIAL_FILE)")
	cmd.Flags().String("ollama-url", connector.DefaultOllamaURL, "local Ollama base URL (loopback by default)")
	cmd.Flags().Bool("allow-remote-ollama", false, "allow connecting to a non-loopback Ollama URL")
	cmd.Flags().Int("max-ram-percent", 90, "reject new inference when host RAM usage reaches this percent (1-100, 0=unlimited)")
	cmd.Flags().Int("max-vram-percent", 90, "reject new inference when host GPU VRAM usage reaches this percent (1-100, 0=unlimited)")
	cmd.Flags().String("device-name", "", "display name for this connector (defaults to hostname)")
	cmd.Flags().Int("capacity", 2, "maximum concurrent Ollama requests handled by this device")
	cmd.Flags().Duration("heartbeat-interval", 5*time.Second, "capability and health heartbeat interval")
	for _, key := range []string{"config", "profile", "server", "credential-file", "ollama-url", "allow-remote-ollama", "max-ram-percent", "max-vram-percent", "device-name", "capacity", "heartbeat-interval"} {
		_ = v.BindPFlag(key, cmd.Flags().Lookup(key))
	}
	return cmd
}

func newOllamaStatusCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check local Ollama reachability, discovered models, hardware preflight, and active profile",
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			ollamaURL, err := connector.ValidateOllamaURL(v.GetString("ollama-url"), v.GetBool("allow-remote-ollama"))
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			creds, err := loadCredentials(credPath)
			if err != nil {
				return err
			}
			if entry, ok := creds.Profiles[profile]; ok && entry.ConnectorID != "" {
				fmt.Fprintf(out, "Profile: %s (device %s at %s)\n", profile, entry.ConnectorID, entry.ServerURL)
			} else {
				fmt.Fprintf(out, "Profile: %s (not signed in; target server %s)\n", profile, serverURL)
			}

			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Second)
			defer cancel()
			capInfo, discErr := connector.DiscoverOllama(ctx, nil, ollamaURL.String(), 2)
			if discErr != nil {
				fmt.Fprintf(out, "Ollama (%s): unavailable (%v)\n", ollamaURL.String(), discErr)
			} else {
				fmt.Fprintf(out, "Ollama (%s): healthy (version %s, %d models, %d running)\n",
					ollamaURL.String(), capInfo.Version, len(capInfo.Models), len(capInfo.RunningModels))
				for _, m := range capInfo.Models {
					fmt.Fprintf(out, "  - %s\n", m.Name)
				}
			}

			hw := connector.ProbeHardware(ctx)
			if hw != nil {
				storage := "unknown"
				if hw.StorageFreeBytes != nil {
					storage = fmt.Sprintf("%d MiB free", *hw.StorageFreeBytes/(1024*1024))
				}
				ram := "unknown"
				if hw.RAMAvailableBytes != nil && hw.RAMTotalBytes != nil {
					ram = fmt.Sprintf("%d/%d MiB available", *hw.RAMAvailableBytes/(1024*1024), *hw.RAMTotalBytes/(1024*1024))
				}
				vram := "unknown"
				if hw.VRAMAvailableBytes != nil && hw.VRAMTotalBytes != nil {
					vram = fmt.Sprintf("%d/%d MiB available", *hw.VRAMAvailableBytes/(1024*1024), *hw.VRAMTotalBytes/(1024*1024))
				}
				fmt.Fprintf(out, "Hardware: %s/%s (%d CPUs), storage=%s, ram=%s, vram=%s\n",
					hw.OS, hw.Arch, hw.CPUCores, storage, ram, vram)
			}
			return nil
		},
	}
	cmd.Flags().String("profile", "", "local profile name")
	cmd.Flags().String("server", "", "API base URL override")
	cmd.Flags().String("ollama-url", connector.DefaultOllamaURL, "local Ollama base URL")
	cmd.Flags().Bool("allow-remote-ollama", false, "allow checking a non-loopback Ollama URL")
	for _, key := range []string{"profile", "server", "ollama-url", "allow-remote-ollama"} {
		_ = v.BindPFlag(key, cmd.Flags().Lookup(key))
	}
	return cmd
}

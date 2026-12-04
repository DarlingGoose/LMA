package cmd

import (
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/spf13/cobra"
)

func newDataCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "data",
		Short: "Run and manage a personal local private data store connector",
		Long:  "Stores your LMA chats, search index, memories, instructions, and compaction checkpoints on your own device instead of the hosted database.",
	}
	cmd.AddCommand(
		newDataSetupCommand(),
		newDataConnectCommand(),
		newDataStatusCommand(),
		newDataBackupCommand(),
		newDataRestoreCommand(),
	)
	return cmd
}

func resolveDataConfigPath(override string) (string, error) {
	if override != "" {
		return filepath.Abs(override)
	}
	return datastore.DefaultConfigPath()
}

func newDataSetupCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Create or update ~/.config/lma/data.yaml and initialize the local store",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := resolveDataConfigPath(v.GetString("config"))
			if err != nil {
				return err
			}
			nonInteractive, _ := cmd.Flags().GetBool("non-interactive")
			useTUI, _ := cmd.Flags().GetBool("tui")
			explicitFlags := cmd.Flags().Changed("storage-dir") || cmd.Flags().Changed("encrypt") || cmd.Flags().Changed("backup-dir") || cmd.Flags().Changed("key-file")

			storageDir := v.GetString("storage-dir")
			if storageDir == "" {
				storageDir, err = datastore.DefaultStorageDir()
				if err != nil {
					return err
				}
			} else {
				storageDir, err = expandUserPath(storageDir)
				if err != nil {
					return err
				}
			}
			encrypt := v.GetBool("encrypt")
			keyFile := v.GetString("key-file")
			backupDir := v.GetString("backup-dir")

			if !nonInteractive && (!explicitFlags || useTUI) && isInteractiveTTY(cmd.InOrStdin(), cmd.OutOrStdout()) {
				encDefault := "no"
				if encrypt {
					encDefault = "yes"
				}
				answers, err := runWizard(
					cmd.Context(),
					cmd.InOrStdin(),
					cmd.OutOrStdout(),
					"Local Model Anywhere · Local Private Data Setup",
					"Configure ~/.config/lma/data.yaml",
					[]wizardField{
						{
							Key:         "storage_dir",
							Title:       "Local data directory",
							Description: "Where your private chats, memories, and instructions will be stored locally.",
							Placeholder: storageDir,
							Default:     storageDir,
							Kind:        wizardFieldText,
						},
						{
							Key:         "encrypt",
							Title:       "Encrypt local data at rest?",
							Description: "Generates a 256-bit key file (0600) next to data.yaml.",
							Default:     encDefault,
							Kind:        wizardFieldSelect,
							Options: []wizardOption{
								{Value: "yes", Label: "Yes (Recommended)", Description: "Encrypt stored chats & memories with AES-256-GCM"},
								{Value: "no", Label: "No", Description: "Store unencrypted SQLite files on local disk"},
							},
						},
						{
							Key:         "backup_dir",
							Title:       "Backup directory (optional)",
							Description: "Leave blank to skip configuring a default backup folder.",
							Placeholder: "(optional)",
							Default:     backupDir,
							Kind:        wizardFieldText,
						},
					},
				)
				if err != nil {
					return err
				}
				if abs, err := expandUserPath(answers["storage_dir"]); err == nil && abs != "" {
					storageDir = abs
				}
				encrypt = answers["encrypt"] == "yes"
				backupDir = strings.TrimSpace(answers["backup_dir"])
			}

			if encrypt && keyFile == "" {
				keyFile = filepath.Join(filepath.Dir(cfgPath), "data.key")
			}
			if keyFile != "" {
				keyFile, err = expandUserPath(keyFile)
				if err != nil {
					return err
				}
			}
			if backupDir != "" {
				backupDir, err = expandUserPath(backupDir)
				if err != nil {
					return err
				}
			}

			var key []byte
			if encrypt {
				if _, statErr := os.Stat(keyFile); os.IsNotExist(statErr) {
					key, err = datastore.GenerateKeyFile(keyFile)
					if err != nil {
						return fmt.Errorf("generate encryption key: %w", err)
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Generated 256-bit encryption key at %s (0600).\n", keyFile)
					fmt.Fprintln(cmd.OutOrStdout(), "IMPORTANT: Back up this key separately. Losing it makes encrypted local data unrecoverable.")
				}
			}

			cfg := datastore.Config{
				Version:    datastore.ConfigVersion,
				StorageDir: storageDir,
				Encryption: datastore.EncryptionConfig{
					Enabled: encrypt,
					KeyFile: keyFile,
				},
				BackupDir: backupDir,
			}
			if err := datastore.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			if encrypt && len(key) == 0 {
				key, err = datastore.LoadKeyFromConfig(cfg)
				if err != nil {
					return err
				}
			}
			ls, err := datastore.OpenLocalStore(cfg.StorageDir, key)
			if err != nil {
				return err
			}
			_ = ls.Close()

			fmt.Fprintf(cmd.OutOrStdout(), "Saved local data config to %s\n", cfgPath)
			fmt.Fprintf(cmd.OutOrStdout(), "Storage directory: %s (encrypted=%v)\n", cfg.StorageDir, cfg.Encryption.Enabled)
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to data.yaml (default ~/.config/lma/data.yaml)")
	cmd.Flags().String("storage-dir", "", "absolute directory for the local private data store")
	cmd.Flags().Bool("encrypt", false, "enable AES-256-GCM encryption at rest with a user-owned key")
	cmd.Flags().String("key-file", "", "path to user-only (0600) 32-byte encryption key file")
	cmd.Flags().String("backup-dir", "", "optional default directory for local backups")
	cmd.Flags().Bool("non-interactive", false, "disable interactive setup wizard")
	cmd.Flags().Bool("tui", false, "launch the interactive Bubble Tea setup wizard")
	for _, k := range []string{"config", "storage-dir", "encrypt", "key-file", "backup-dir"} {
		_ = v.BindPFlag(k, cmd.Flags().Lookup(k))
	}
	return cmd
}

func newDataConnectCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Connect the local private data store to LMA over an outbound tunnel",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := resolveDataConfigPath(v.GetString("config"))
			if err != nil {
				return err
			}
			dataCfg, err := datastore.LoadConfig(cfgPath)
			if err != nil {
				return fmt.Errorf("load data config (run 'lma data setup' first): %w", err)
			}
			key, err := datastore.LoadKeyFromConfig(dataCfg)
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

			ls, err := datastore.OpenLocalStore(dataCfg.StorageDir, key)
			if err != nil {
				return err
			}
			defer ls.Close()

			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			runCtx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			agent, err := connector.NewAgent(connector.AgentConfig{
				ServerURL:         serverURL,
				ConnectorID:       cred.ConnectorID,
				Token:             cred.AccessToken,
				DeviceName:        v.GetString("device-name"),
				ClientVersion:     Version,
				Capacity:          v.GetInt("capacity"),
				HeartbeatInterval: v.GetDuration("heartbeat-interval"),
				Logger:            logger,
				DataStore:         ls,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Connecting local data store %s (profile %s, encrypted=%v) to %s...\n",
				cred.ConnectorID, profile, ls.Encrypted(), serverURL)
			return agent.Run(runCtx)
		},
	}
	cmd.Flags().String("config", "", "path to data.yaml")
	cmd.Flags().String("profile", "", "local profile name")
	cmd.Flags().String("server", "", "API base URL override (must match profile credential origin)")
	cmd.Flags().String("device-name", "", "display name for this connector")
	cmd.Flags().Int("capacity", 4, "maximum concurrent streams")
	cmd.Flags().Duration("heartbeat-interval", 5*time.Second, "capability and health heartbeat interval")
	for _, k := range []string{"config", "profile", "server", "device-name", "capacity", "heartbeat-interval"} {
		_ = v.BindPFlag(k, cmd.Flags().Lookup(k))
	}
	return cmd
}

func newDataStatusCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show local private data store configuration and status",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := resolveDataConfigPath(v.GetString("config"))
			if err != nil {
				return err
			}
			cfg, err := datastore.LoadConfig(cfgPath)
			if err != nil {
				return err
			}
			dbPath := filepath.Join(cfg.StorageDir, "lma-data.db")
			var size int64
			exists := false
			if info, err := os.Stat(dbPath); err == nil {
				exists = true
				size = info.Size()
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Config:      %s\n", cfgPath)
			fmt.Fprintf(cmd.OutOrStdout(), "Storage Dir: %s\n", cfg.StorageDir)
			fmt.Fprintf(cmd.OutOrStdout(), "Initialized: %v (%d bytes)\n", exists, size)
			fmt.Fprintf(cmd.OutOrStdout(), "Encrypted:   %v\n", cfg.Encryption.Enabled)
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to data.yaml")
	_ = v.BindPFlag("config", cmd.Flags().Lookup("config"))
	return cmd
}

func newDataBackupCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Create a SHA-256 verified backup of the local private data store",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := resolveDataConfigPath(v.GetString("config"))
			if err != nil {
				return err
			}
			cfg, err := datastore.LoadConfig(cfgPath)
			if err != nil {
				return err
			}
			key, err := datastore.LoadKeyFromConfig(cfg)
			if err != nil {
				return err
			}
			outPath := v.GetString("output")
			if outPath == "" {
				dir := cfg.BackupDir
				if dir == "" {
					dir = cfg.StorageDir
				}
				outPath = filepath.Join(dir, fmt.Sprintf("lma-backup-%s.lmabak", time.Now().UTC().Format("20060102-150405")))
			}
			ls, err := datastore.OpenLocalStore(cfg.StorageDir, key)
			if err != nil {
				return err
			}
			defer ls.Close()
			sum, err := ls.BackupToFile(outPath)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Backup written to %s (sha256=%s)\n", outPath, sum)
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to data.yaml")
	cmd.Flags().String("output", "", "destination backup file path")
	for _, k := range []string{"config", "output"} {
		_ = v.BindPFlag(k, cmd.Flags().Lookup(k))
	}
	return cmd
}

func newDataRestoreCommand() *cobra.Command {
	v := newIsolatedViper()
	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Verify checksum and restore the local private data store from a backup",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := resolveDataConfigPath(v.GetString("config"))
			if err != nil {
				return err
			}
			cfg, err := datastore.LoadConfig(cfgPath)
			if err != nil {
				return err
			}
			key, err := datastore.LoadKeyFromConfig(cfg)
			if err != nil {
				return err
			}
			inPath := v.GetString("input")
			if inPath == "" {
				return fmt.Errorf("--input backup path is required")
			}
			ls, err := datastore.OpenLocalStore(cfg.StorageDir, key)
			if err != nil {
				return err
			}
			defer ls.Close()
			if err := ls.RestoreFromFile(inPath); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Restored local data store from %s\n", inPath)
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to data.yaml")
	cmd.Flags().String("input", "", "source backup file path")
	for _, k := range []string{"config", "input"} {
		_ = v.BindPFlag(k, cmd.Flags().Lookup(k))
	}
	return cmd
}

package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/spf13/cobra"
)

var errSetupCanceled = errors.New("setup canceled")

// promptLine reads one line while honoring context cancellation (Ctrl+C),
// EOF (Ctrl+D), and explicit 'q' / 'quit' input.
func promptLine(ctx context.Context, r *bufio.Reader, out io.Writer, prompt string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", errSetupCanceled
	}
	fmt.Fprint(out, prompt)

	type readResult struct {
		line string
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		line, err := r.ReadString('\n')
		ch <- readResult{line: line, err: err}
	}()

	select {
	case <-ctx.Done():
		fmt.Fprintln(out)
		return "", errSetupCanceled
	case res := <-ch:
		trimmed := strings.TrimSpace(res.line)
		if res.err != nil {
			if errors.Is(res.err, io.EOF) && trimmed == "" {
				fmt.Fprintln(out)
				return "", errSetupCanceled
			}
			if !errors.Is(res.err, io.EOF) {
				return "", res.err
			}
		}
		lower := strings.ToLower(trimmed)
		if lower == "q" || lower == "quit" {
			return "", errSetupCanceled
		}
		return trimmed, nil
	}
}

func newFilesCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "files",
		Short: "Expose one explicitly chosen local directory via a sandboxed file connector",
		Long:  "Configure, validate, audit, and connect a sandboxed local directory over LMA's outbound tunnel. Execution is disabled by default.",
	}
	cmd.AddCommand(
		newFilesSetupCommand(),
		newFilesConnectCommand(),
		newFilesStatusCommand(),
		newFilesAuditCommand(),
		newFilesConfigCommand(),
	)
	return cmd
}

func buildFilesFlagOverrides(cmd *cobra.Command) files.FlagOverrides {
	var ov files.FlagOverrides
	if cmd.Flags().Changed("profile") {
		s, _ := cmd.Flags().GetString("profile")
		ov.Profile = &s
	}
	if cmd.Flags().Changed("label") {
		s, _ := cmd.Flags().GetString("label")
		ov.Label = &s
	}
	if cmd.Flags().Changed("dir") {
		s, _ := cmd.Flags().GetString("dir")
		ov.RootDir = &s
	}
	if cmd.Flags().Changed("audit-log") {
		s, _ := cmd.Flags().GetString("audit-log")
		ov.AuditLogPath = &s
	}
	if cmd.Flags().Changed("max-bytes") {
		n, _ := cmd.Flags().GetInt64("max-bytes")
		ov.MaxTotalBytes = &n
	}
	if cmd.Flags().Changed("max-file-bytes") {
		n, _ := cmd.Flags().GetInt64("max-file-bytes")
		ov.MaxFileBytes = &n
	}
	if cmd.Flags().Changed("allow-type") {
		list, _ := cmd.Flags().GetStringSlice("allow-type")
		ov.AllowedTypes = list
	}
	if cmd.Flags().Changed("execute") {
		s, _ := cmd.Flags().GetString("execute")
		ov.ExecuteMode = &s
	}
	return ov
}

func newFilesSetupCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Guided or noninteractive setup wizard for ~/.config/lma/files.yaml",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			if strings.TrimSpace(cfgPath) == "" {
				var err error
				cfgPath, err = files.DefaultConfigPath()
				if err != nil {
					return err
				}
			}
			nonInteractive, _ := cmd.Flags().GetBool("non-interactive")
			cfg := files.DefaultConfig()
			defAudit, _ := files.DefaultAuditLogPath()
			cfg.AuditLogPath = defAudit

			if dir, _ := cmd.Flags().GetString("dir"); strings.TrimSpace(dir) != "" {
				abs, err := filepath.Abs(dir)
				if err != nil {
					return err
				}
				cfg.RootDir = abs
			}
			if maxB, _ := cmd.Flags().GetInt64("max-bytes"); maxB > 0 {
				cfg.MaxTotalBytes = maxB
			}
			if maxF, _ := cmd.Flags().GetInt64("max-file-bytes"); maxF > 0 {
				cfg.MaxFileBytes = maxF
			}
			if types, _ := cmd.Flags().GetStringSlice("allow-type"); len(types) > 0 {
				cfg.AllowedTypes = types
			}
			if execMode, _ := cmd.Flags().GetString("execute"); strings.TrimSpace(execMode) != "" {
				cfg.ExecuteMode = strings.ToLower(strings.TrimSpace(execMode))
			}
			if auditPath, _ := cmd.Flags().GetString("audit-log"); strings.TrimSpace(auditPath) != "" {
				cfg.AuditLogPath = auditPath
			}
			if profile, _ := cmd.Flags().GetString("profile"); strings.TrimSpace(profile) != "" {
				cfg.Profile = profile
			}

			if !nonInteractive && cfg.RootDir == "" {
				reader := bufio.NewReader(cmd.InOrStdin())
				fmt.Fprintln(cmd.OutOrStdout(), "Guided file connector setup (press Ctrl+C or enter 'q' to cancel).")
				line, err := promptLine(cmd.Context(), reader, cmd.OutOrStdout(), "Absolute directory path to expose (required): ")
				if err != nil {
					return err
				}
				if line != "" {
					abs, err := filepath.Abs(line)
					if err != nil {
						return err
					}
					cfg.RootDir = abs
				}
				szLine, err := promptLine(cmd.Context(), reader, cmd.OutOrStdout(), fmt.Sprintf("Max total bytes [%d]: ", cfg.MaxTotalBytes))
				if err != nil {
					return err
				}
				if szLine != "" {
					if n, err := strconv.ParseInt(szLine, 10, 64); err == nil {
						cfg.MaxTotalBytes = n
					}
				}
				exLine, err := promptLine(cmd.Context(), reader, cmd.OutOrStdout(), fmt.Sprintf("Execution mode (none|docker|kubernetes) [%s]: ", cfg.ExecuteMode))
				if err != nil {
					return err
				}
				if exLine != "" {
					cfg.ExecuteMode = strings.ToLower(exLine)
				}
			}

			if cfg.Label == "" && cfg.RootDir != "" {
				cfg.Label = filepath.Base(filepath.Clean(cfg.RootDir))
			}
			if err := cfg.Validate(); err != nil {
				return fmt.Errorf("invalid files policy: %w", err)
			}

			// Preview exact effective policy before writing.
			fmt.Fprintln(cmd.OutOrStdout(), "Effective file connector policy preview:")
			fmt.Fprintf(cmd.OutOrStdout(), "  Root directory : %s (friendly name: %s)\n", cfg.RootDir, cfg.Label)
			fmt.Fprintf(cmd.OutOrStdout(), "  Permissions    : read=%v write=%v delete=%v rename=%v execute=%s\n", cfg.AllowRead, cfg.AllowWrite, cfg.AllowDelete, cfg.AllowRename, cfg.ExecuteMode)
			fmt.Fprintf(cmd.OutOrStdout(), "  Quotas         : max_total=%dB max_file=%dB max_count=%d\n", cfg.MaxTotalBytes, cfg.MaxFileBytes, cfg.MaxFileCount)
			fmt.Fprintf(cmd.OutOrStdout(), "  Allowed types  : %s\n", strings.Join(cfg.AllowedTypes, ", "))
			fmt.Fprintf(cmd.OutOrStdout(), "  Audit log      : %s\n", cfg.AuditLogPath)

			if err := files.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved %s (mode 0600, no tokens stored).\n", cfgPath)
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to files.yaml")
	cmd.Flags().String("profile", "", "named server profile from config.yaml")
	cmd.Flags().String("dir", "", "absolute path to expose")
	cmd.Flags().String("audit-log", "", "path for local append-only audit log (must be outside --dir)")
	cmd.Flags().Int64("max-bytes", 0, "total directory quota in bytes")
	cmd.Flags().Int64("max-file-bytes", 0, "per-file size limit in bytes")
	cmd.Flags().StringSlice("allow-type", nil, "allowed MIME types")
	cmd.Flags().String("execute", "none", "isolated execution mode: none|docker|kubernetes")
	cmd.Flags().Bool("non-interactive", false, "disable interactive prompts")
	cmd.Flags().Bool("tui", false, "use guided terminal wizard")
	return cmd
}

func newFilesConnectCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Connect the sandboxed local file directory to LMA over an outbound tunnel",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			cfg, _, err := files.LoadEffectiveConfig(cfgPath, buildFilesFlagOverrides(cmd), os.Getenv)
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
			flagServer, _ := cmd.Flags().GetString("server")
			serverURL, profile, err := resolveServerURL(flagServer, os.Getenv("LMA_SERVER_URL"), cfg.Profile, profiles)
			if err != nil {
				return err
			}
			cred, err := loadBoundCredential(credPath, profile, serverURL)
			if err != nil {
				return err
			}

			sb, err := files.NewSandbox(cfg, nil)
			if err != nil {
				return err
			}
			defer sb.Close()

			deviceName := cfg.Label
			if deviceName == "" {
				deviceName, _ = os.Hostname()
			}

			agent, err := connector.NewAgent(connector.AgentConfig{
				ServerURL:     serverURL,
				ConnectorID:   cred.ConnectorID,
				Token:         cred.AccessToken,
				DeviceName:    deviceName,
				ClientVersion: Version,
				FileSandbox:   sb,
				Logger:        slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil)),
			})
			if err != nil {
				return err
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			fmt.Fprintf(cmd.OutOrStdout(), "Connecting sandboxed files (%s) to %s (profile=%s, execute=%s)...\n", sb.FriendlyName(), serverURL, profile, cfg.ExecuteMode)
			return agent.Run(ctx)
		},
	}
	cmd.Flags().String("config", "", "path to files.yaml")
	cmd.Flags().String("server", "", "LMA server URL override")
	cmd.Flags().String("profile", "", "named server profile from config.yaml")
	cmd.Flags().String("label", "", "friendly connector name shown in browser")
	cmd.Flags().String("dir", "", "absolute path to expose")
	cmd.Flags().String("audit-log", "", "path for local append-only audit log")
	cmd.Flags().Int64("max-bytes", 0, "total quota in bytes")
	cmd.Flags().Int64("max-file-bytes", 0, "per-file size limit in bytes")
	cmd.Flags().StringSlice("allow-type", nil, "allowed MIME types")
	cmd.Flags().String("execute", "", "isolated execution mode: none|docker|kubernetes")
	return cmd
}

func newFilesStatusCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show local file sandbox policy, quota usage, and audit integrity",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			cfg, usedPath, err := files.LoadEffectiveConfig(cfgPath, buildFilesFlagOverrides(cmd), os.Getenv)
			if err != nil {
				return err
			}
			sb, err := files.NewSandbox(cfg, nil)
			if err != nil {
				return err
			}
			defer sb.Close()
			q, err := sb.QuotaStatus()
			if err != nil {
				return err
			}
			auditCount, auditErr := sb.Audit().VerifyIntegrity()
			fmt.Fprintf(cmd.OutOrStdout(), "Config file     : %s\n", usedPath)
			fmt.Fprintf(cmd.OutOrStdout(), "Friendly name   : %s\n", q.FriendlyRootName)
			fmt.Fprintf(cmd.OutOrStdout(), "Usage           : %d / %d bytes (%d / %d files)\n", q.UsedBytes, q.MaxTotalBytes, q.FileCount, q.MaxFileCount)
			fmt.Fprintf(cmd.OutOrStdout(), "Execute mode    : %s\n", cfg.ExecuteMode)
			if auditErr != nil {
				fmt.Fprintf(cmd.OutOrStdout(), "Audit integrity : FAILED (%v)\n", auditErr)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Audit integrity : OK (%d chained entries)\n", auditCount)
			}
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to files.yaml")
	cmd.Flags().String("dir", "", "absolute path override")
	return cmd
}

func newFilesAuditCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Inspect, search, verify, or export the local CLI file audit log",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			cfg, _, err := files.LoadEffectiveConfig(cfgPath, buildFilesFlagOverrides(cmd), os.Getenv)
			if err != nil {
				return err
			}
			logger, err := files.NewAuditLogger(cfg.AuditLogPath)
			if err != nil {
				return err
			}
			verify, _ := cmd.Flags().GetBool("verify")
			if verify {
				n, verr := logger.VerifyIntegrity()
				if verr != nil {
					return fmt.Errorf("audit integrity verification failed: %w", verr)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Audit log integrity verified (%d entries).\n", n)
				return nil
			}
			search, _ := cmd.Flags().GetString("search")
			limit, _ := cmd.Flags().GetInt("limit")
			exportJSON, _ := cmd.Flags().GetBool("export")
			entries, err := logger.Query(search, limit)
			if err != nil {
				return err
			}
			if exportJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(entries)
			}
			if len(entries) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No file audit entries recorded.")
				return nil
			}
			for _, e := range entries {
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %-7s  %-5s  actor=%s  path=%s  bytes=%d  %s\n",
					e.Timestamp.Format("2006-01-02T15:04:05Z"),
					e.Operation,
					e.Outcome,
					e.ActorUserID,
					e.RelativePath,
					e.Bytes,
					e.Error,
				)
			}
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to files.yaml")
	cmd.Flags().String("dir", "", "absolute path override")
	cmd.Flags().String("search", "", "filter audit entries")
	cmd.Flags().Int("limit", 100, "maximum entries to show")
	cmd.Flags().Bool("export", false, "output entries as JSON")
	cmd.Flags().Bool("verify", false, "verify SHA-256 hash chain integrity")
	return cmd
}

func newFilesConfigCommand() *cobra.Command {
	cfgCmd := &cobra.Command{
		Use:   "config",
		Short: "Validate or display the effective file connector configuration",
	}

	validateCmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate files.yaml and environment/flag overrides",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			cfg, usedPath, err := files.LoadEffectiveConfig(cfgPath, buildFilesFlagOverrides(cmd), os.Getenv)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Valid files configuration (%s): root=%s execute=%s\n", usedPath, cfg.RootDir, cfg.ExecuteMode)
			return nil
		},
	}
	validateCmd.Flags().String("config", "", "path to files.yaml")
	validateCmd.Flags().String("dir", "", "absolute path override")

	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Show effective file connector policy (no secrets or tokens)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			cfg, _, err := files.LoadEffectiveConfig(cfgPath, buildFilesFlagOverrides(cmd), os.Getenv)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(cfg)
		},
	}
	showCmd.Flags().String("config", "", "path to files.yaml")
	showCmd.Flags().String("dir", "", "absolute path override")
	showCmd.Flags().Bool("effective", true, "show effective merged configuration")

	cfgCmd.AddCommand(validateCmd, showCmd)
	return cfgCmd
}

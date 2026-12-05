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
		Short: "Expose one or more explicitly chosen local directories via a sandboxed file connector",
		Long:  "Configure, validate, audit, and connect sandboxed local directories (with optional labels) over LMA's outbound tunnel. Execution is disabled by default.",
	}
	cmd.AddCommand(
		newFilesSetupCommand(),
		newFilesAddCommand(),
		newFilesRemoveCommand(),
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
				abs, err := expandUserPath(dir)
				if err != nil {
					return err
				}
				cfg.RootDir = abs
			}
			if extraDirs, _ := cmd.Flags().GetStringArray("add-dir"); len(extraDirs) > 0 {
				for _, spec := range extraDirs {
					dm, err := files.ParseDirMountSpec(spec)
					if err != nil {
						return fmt.Errorf("--add-dir %q: %w", spec, err)
					}
					abs, err := expandUserPath(dm.Path)
					if err != nil {
						return err
					}
					dm.Path = abs
					cfg.Dirs = append(cfg.Dirs, dm)
				}
			}
			if maxSize, _ := cmd.Flags().GetString("max-size"); strings.TrimSpace(maxSize) != "" {
				n, err := ParseHumanBytes(maxSize)
				if err != nil {
					return fmt.Errorf("--max-size: %w", err)
				}
				cfg.MaxTotalBytes = n
			}
			if maxFileSize, _ := cmd.Flags().GetString("max-file-size"); strings.TrimSpace(maxFileSize) != "" {
				n, err := ParseHumanBytes(maxFileSize)
				if err != nil {
					return fmt.Errorf("--max-file-size: %w", err)
				}
				cfg.MaxFileBytes = n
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

			useTUI, _ := cmd.Flags().GetBool("tui")
			if !nonInteractive && ((cfg.RootDir == "" && len(cfg.Dirs) == 0) || useTUI) {
				if isInteractiveTTY(cmd.InOrStdin(), cmd.OutOrStdout()) {
					fields := []wizardField{
						{
							Key:         "dir",
							Title:       "Directory to expose",
							Description: "Path to the local folder you want to share with LMA (~ and relative paths are expanded).",
							Placeholder: "~/Documents/lma-files",
							Default:     cfg.RootDir,
							Kind:        wizardFieldText,
							Validate: func(v string, _ map[string]string) error {
								if strings.TrimSpace(v) == "" {
									return fmt.Errorf("a directory path is required")
								}
								abs, err := expandUserPath(v)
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
							Key:         "label",
							Title:       "Friendly name",
							Description: "Shown in the LMA web UI instead of your full local path.",
							Placeholder: "my-files",
							Kind:        wizardFieldText,
							DynamicDefault: func(answers map[string]string) string {
								if abs, err := expandUserPath(answers["dir"]); err == nil && abs != "" {
									return filepath.Base(filepath.Clean(abs))
								}
								return "files"
							},
						},
						{
							Key:         "max_total",
							Title:       "Max total storage quota",
							Description: "Supports units like 512MB, 2GB, 10GB (or raw bytes).",
							Placeholder: "2GB",
							Default:     FormatHumanBytes(cfg.MaxTotalBytes),
							Kind:        wizardFieldText,
							Validate: func(v string, _ map[string]string) error {
								_, err := ParseHumanBytes(v)
								return err
							},
						},
						{
							Key:         "max_file",
							Title:       "Max single-file size",
							Description: "Must be less than or equal to the total storage quota (e.g. 25MB, 100MB).",
							Placeholder: "25MB",
							Kind:        wizardFieldText,
							DynamicDefault: func(answers map[string]string) string {
								total, err := ParseHumanBytes(answers["max_total"])
								if err == nil && total > 0 && cfg.MaxFileBytes > total {
									return FormatHumanBytes(total)
								}
								return FormatHumanBytes(cfg.MaxFileBytes)
							},
							Validate: func(v string, answers map[string]string) error {
								n, err := ParseHumanBytes(v)
								if err != nil {
									return err
								}
								if total, terr := ParseHumanBytes(answers["max_total"]); terr == nil && n > total {
									return fmt.Errorf("cannot exceed total quota (%s)", FormatHumanBytes(total))
								}
								return nil
							},
						},
						{
							Key:         "execute",
							Title:       "Sandboxed code execution (Go & Python)",
							Description: "Allows Chat models to run Go/Python in ephemeral containers with per-run user approval.",
							Default:     cfg.ExecuteMode,
							Kind:        wizardFieldSelect,
							Options: []wizardOption{
								{Value: "none", Label: "None (File read/write only)", Description: "Disable code execution"},
								{Value: "docker", Label: "Docker (Recommended for code running)", Description: "Run Go & Python (uv) in hardened ephemeral containers"},
								{Value: "kubernetes", Label: "Kubernetes", Description: "Run allowed workloads as isolated Jobs"},
							},
						},
						{
							Key:         "exec_memory",
							Title:       "Sandbox memory limit",
							Description: "Max RAM per container run (e.g. 512MB, 1GB; 512MB+ recommended for Go).",
							Placeholder: "512MB",
							Default: func() string {
								mb := cfg.ExecLimits.MemoryMB
								if mb < 512 {
									mb = 512
								}
								return FormatHumanBytes(int64(mb) * 1024 * 1024)
							}(),
							Kind: wizardFieldText,
							SkipWhen: func(answers map[string]string) bool {
								ex := strings.ToLower(strings.TrimSpace(answers["execute"]))
								return ex == "" || ex == "none"
							},
							Validate: func(v string, _ map[string]string) error {
								b, err := ParseHumanBytes(v)
								if err != nil {
									return err
								}
								mb := b / (1024 * 1024)
								if mb < 64 || mb > 16384 {
									return fmt.Errorf("must be between 64MB and 16GB")
								}
								return nil
							},
						},
						{
							Key:         "exec_cpu",
							Title:       "Sandbox CPU limit (cores)",
							Description: "Max CPU cores per container run (e.g. 0.5, 1.0, 2.0).",
							Placeholder: "1.0",
							Default: func() string {
								mc := cfg.ExecLimits.CPUMillicores
								if mc < 1000 {
									mc = 1000
								}
								return fmt.Sprintf("%.1f", float64(mc)/1000.0)
							}(),
							Kind: wizardFieldText,
							SkipWhen: func(answers map[string]string) bool {
								ex := strings.ToLower(strings.TrimSpace(answers["execute"]))
								return ex == "" || ex == "none"
							},
							Validate: func(v string, _ map[string]string) error {
								f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
								if err != nil || f < 0.1 || f > 16 {
									return fmt.Errorf("enter a number between 0.1 and 16")
								}
								return nil
							},
						},
						{
							Key:         "exec_timeout",
							Title:       "Sandbox timeout (seconds)",
							Description: "Max runtime per execution before the container is killed (5–300s).",
							Placeholder: "60",
							Default: func() string {
								t := cfg.ExecLimits.TimeoutSeconds
								if t < 60 {
									t = 60
								}
								return strconv.Itoa(t)
							}(),
							Kind: wizardFieldText,
							SkipWhen: func(answers map[string]string) bool {
								ex := strings.ToLower(strings.TrimSpace(answers["execute"]))
								return ex == "" || ex == "none"
							},
							Validate: func(v string, _ map[string]string) error {
								n, err := strconv.Atoi(strings.TrimSpace(v))
								if err != nil || n < 5 || n > 300 {
									return fmt.Errorf("enter seconds between 5 and 300")
								}
								return nil
							},
						},
						{
							Key:         "exec_network",
							Title:       "Allow container network access",
							Description: "Offline by default. Enable only if you want `go get` or `uv --with` package installs.",
							Default: func() string {
								if cfg.ExecLimits.AllowNetwork {
									return "yes"
								}
								return "no"
							}(),
							Kind: wizardFieldSelect,
							SkipWhen: func(answers map[string]string) bool {
								ex := strings.ToLower(strings.TrimSpace(answers["execute"]))
								return ex == "" || ex == "none"
							},
							Options: []wizardOption{
								{Value: "no", Label: "Offline only (Recommended)", Description: "Containers run with --network=none"},
								{Value: "yes", Label: "Allow on per-run approval", Description: "Allow outbound network when explicitly requested"},
							},
						},
					}

					answers, err := runWizard(
						cmd.Context(),
						cmd.InOrStdin(),
						cmd.OutOrStdout(),
						"Local Model Anywhere · File Connector Setup",
						"Configure ~/.config/lma/files.yaml",
						fields,
					)
					if err != nil {
						return err
					}
					abs, err := expandUserPath(answers["dir"])
					if err != nil {
						return err
					}
					cfg.RootDir = abs
					cfg.Label = strings.TrimSpace(answers["label"])
					if totalB, err := ParseHumanBytes(answers["max_total"]); err == nil {
						cfg.MaxTotalBytes = totalB
					}
					if fileB, err := ParseHumanBytes(answers["max_file"]); err == nil {
						cfg.MaxFileBytes = fileB
					}
					cfg.ExecuteMode = strings.ToLower(strings.TrimSpace(answers["execute"]))
					if cfg.ExecuteMode != "" && cfg.ExecuteMode != "none" {
						if memB, err := ParseHumanBytes(answers["exec_memory"]); err == nil && memB > 0 {
							cfg.ExecLimits.MemoryMB = memB / (1024 * 1024)
						}
						if cpuF, err := strconv.ParseFloat(strings.TrimSpace(answers["exec_cpu"]), 64); err == nil && cpuF > 0 {
							cfg.ExecLimits.CPUMillicores = int64(cpuF * 1000)
						}
						if sec, err := strconv.Atoi(strings.TrimSpace(answers["exec_timeout"])); err == nil && sec > 0 {
							cfg.ExecLimits.TimeoutSeconds = sec
						}
						cfg.ExecLimits.AllowNetwork = strings.EqualFold(strings.TrimSpace(answers["exec_network"]), "yes")
					}
				} else {
					reader := bufio.NewReader(cmd.InOrStdin())
					fmt.Fprintln(cmd.OutOrStdout(), "Guided file connector setup (press Ctrl+C or enter 'q' to cancel).")
					line, err := promptLine(cmd.Context(), reader, cmd.OutOrStdout(), "Directory path to expose (required): ")
					if err != nil {
						return err
					}
					if line != "" {
						abs, err := expandUserPath(line)
						if err != nil {
							return err
						}
						cfg.RootDir = abs
					}
					szLine, err := promptLine(cmd.Context(), reader, cmd.OutOrStdout(), fmt.Sprintf("Max total size [%s]: ", FormatHumanBytes(cfg.MaxTotalBytes)))
					if err != nil {
						return err
					}
					if szLine != "" {
						n, err := ParseHumanBytes(szLine)
						if err != nil {
							return err
						}
						cfg.MaxTotalBytes = n
					}
					exLine, err := promptLine(cmd.Context(), reader, cmd.OutOrStdout(), fmt.Sprintf("Execution mode (none|docker|kubernetes) [%s]: ", cfg.ExecuteMode))
					if err != nil {
						return err
					}
					if exLine != "" {
						cfg.ExecuteMode = strings.ToLower(exLine)
					}
				}
			}

			if cfg.MaxFileBytes > cfg.MaxTotalBytes && cfg.MaxTotalBytes > 0 {
				cfg.MaxFileBytes = cfg.MaxTotalBytes
			}

			if cfg.Label == "" && cfg.RootDir != "" {
				cfg.Label = filepath.Base(filepath.Clean(cfg.RootDir))
			}
			if err := cfg.Validate(); err != nil {
				return fmt.Errorf("invalid files policy: %w", err)
			}

			// Preview exact effective policy before writing.
			fmt.Fprintln(cmd.OutOrStdout(), "Effective file connector policy preview:")
			for _, m := range cfg.EffectiveDirs() {
				fmt.Fprintf(cmd.OutOrStdout(), "  Directory      : [%s] %s\n", m.Label, m.Path)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "  Permissions    : read=%v write=%v delete=%v rename=%v execute=%s\n", cfg.AllowRead, cfg.AllowWrite, cfg.AllowDelete, cfg.AllowRename, cfg.ExecuteMode)
			if cfg.ExecuteMode != "" && cfg.ExecuteMode != "none" {
				fmt.Fprintf(cmd.OutOrStdout(), "  Sandbox limits : memory=%dMB cpu=%.1f timeout=%ds network=%v\n",
					cfg.ExecLimits.MemoryMB, float64(cfg.ExecLimits.CPUMillicores)/1000.0, cfg.ExecLimits.TimeoutSeconds, cfg.ExecLimits.AllowNetwork)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "  Quotas         : max_total=%s max_file=%s max_count=%d\n", FormatHumanBytes(cfg.MaxTotalBytes), FormatHumanBytes(cfg.MaxFileBytes), cfg.MaxFileCount)
			fmt.Fprintf(cmd.OutOrStdout(), "  Allowed types  : %s\n", strings.Join(cfg.AllowedTypes, ", "))
			fmt.Fprintf(cmd.OutOrStdout(), "  Audit log      : %s\n", cfg.AuditLogPath)

			if err := files.SaveConfig(cfgPath, cfg); err != nil {
				return err
			}
			if cfg.ExecuteMode == "docker" {
				fmt.Fprintf(cmd.OutOrStdout(), "\nTip: pre-pull sandbox images so the first run is instant:\n  docker pull %s\n  docker pull %s\n",
					files.DefaultGoSandboxImage, files.DefaultPythonUVImage)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved %s (mode 0600, no tokens stored).\n", cfgPath)
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to files.yaml")
	cmd.Flags().String("profile", "", "named server profile from config.yaml")
	cmd.Flags().String("dir", "", "directory path to expose")
	cmd.Flags().StringArray("add-dir", nil, "additional labeled directory to expose (repeatable, format: label=/path or /path)")
	cmd.Flags().String("audit-log", "", "path for local append-only audit log (must be outside --dir)")
	cmd.Flags().String("max-size", "", "total directory quota with units (e.g. 512MB, 2GB, 10GB)")
	cmd.Flags().String("max-file-size", "", "per-file size limit with units (e.g. 25MB, 100MB)")
	cmd.Flags().Int64("max-bytes", 0, "total directory quota in raw bytes")
	cmd.Flags().Int64("max-file-bytes", 0, "per-file size limit in raw bytes")
	cmd.Flags().StringSlice("allow-type", nil, "allowed MIME types")
	cmd.Flags().String("execute", "none", "isolated execution mode: none|docker|kubernetes")
	cmd.Flags().Bool("non-interactive", false, "disable interactive prompts")
	cmd.Flags().Bool("tui", false, "launch the interactive Bubble Tea setup wizard")
	return cmd
}

func newFilesAddCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add a labeled directory to files.yaml",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			cfg, usedPath, err := files.LoadEffectiveConfig(cfgPath, files.FlagOverrides{}, os.Getenv)
			if err != nil {
				return err
			}
			rawDir, _ := cmd.Flags().GetString("dir")
			if strings.TrimSpace(rawDir) == "" {
				return errors.New("--dir is required")
			}
			abs, err := expandUserPath(rawDir)
			if err != nil {
				return err
			}
			label, _ := cmd.Flags().GetString("label")
			label = strings.TrimSpace(label)
			if label == "" {
				label = filepath.Base(filepath.Clean(abs))
			}
			if err := files.ValidateMountLabel(label); err != nil {
				return err
			}

			// Migrate existing single RootDir into Dirs so all mounts live cleanly in Dirs.
			mounts := cfg.EffectiveDirs()
			for _, m := range mounts {
				if strings.EqualFold(m.Label, label) {
					return fmt.Errorf("a directory with label %q already exists (%s)", m.Label, m.Path)
				}
				if filepath.Clean(m.Path) == filepath.Clean(abs) {
					return fmt.Errorf("directory %s is already configured under label %q", abs, m.Label)
				}
			}
			cfg.Dirs = append(mounts, files.DirMount{Label: label, Path: abs})
			cfg.RootDir = ""

			if err := files.SaveConfig(usedPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added [%s] %s to %s (%d total directories).\n", label, abs, usedPath, len(cfg.Dirs))
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to files.yaml")
	cmd.Flags().String("dir", "", "directory path to add (required)")
	cmd.Flags().String("label", "", "friendly label for this directory (defaults to folder name)")
	return cmd
}

func newFilesRemoveCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove a labeled directory from files.yaml",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, _ := cmd.Flags().GetString("config")
			cfg, usedPath, err := files.LoadEffectiveConfig(cfgPath, files.FlagOverrides{}, os.Getenv)
			if err != nil {
				return err
			}
			label, _ := cmd.Flags().GetString("label")
			label = strings.TrimSpace(label)
			if label == "" {
				return errors.New("--label is required")
			}

			mounts := cfg.EffectiveDirs()
			var remaining []files.DirMount
			removed := false
			for _, m := range mounts {
				if strings.EqualFold(m.Label, label) {
					removed = true
					continue
				}
				remaining = append(remaining, m)
			}
			if !removed {
				return fmt.Errorf("no configured directory with label %q", label)
			}
			if len(remaining) == 0 {
				return errors.New("cannot remove the last remaining directory; keep at least one directory or delete files.yaml")
			}
			cfg.Dirs = remaining
			cfg.RootDir = ""

			if err := files.SaveConfig(usedPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed [%s] from %s (%d remaining).\n", label, usedPath, len(cfg.Dirs))
			return nil
		},
	}
	cmd.Flags().String("config", "", "path to files.yaml")
	cmd.Flags().String("label", "", "label of the directory to remove (required)")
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
			for _, m := range cfg.EffectiveDirs() {
				fmt.Fprintf(cmd.OutOrStdout(), "Directory       : [%s] %s\n", m.Label, m.Path)
			}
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

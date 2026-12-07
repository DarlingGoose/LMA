package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
)

const connectorUnitName = "lma-connect.service"

func newServiceCommand() *cobra.Command {
	service := &cobra.Command{Use: "service", Short: "Manage the Linux user service for the local connector"}
	var profile string
	var capacity int
	install := &cobra.Command{
		Use: "install", Short: "Install and start lma connect at user login",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireLinuxSystemd(); err != nil {
				return err
			}
			binary, err := os.Executable()
			if err != nil {
				return err
			}
			binary, err = filepath.Abs(binary)
			if err != nil {
				return err
			}
			unit, err := connectorUnit(binary, profile, capacity)
			if err != nil {
				return err
			}
			path, err := connectorUnitPath()
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return err
			}
			if err := atomicPrivateFile(path, []byte(unit)); err != nil {
				return err
			}
			if err := runUserSystemctl("daemon-reload"); err != nil {
				return fmt.Errorf("service file installed at %s, but reload failed: %w", path, err)
			}
			if err := runUserSystemctl("enable", connectorUnitName); err != nil {
				return fmt.Errorf("service file installed at %s, but start failed: %w", path, err)
			}
			if err := runUserSystemctl("restart", connectorUnitName); err != nil {
				return fmt.Errorf("service enabled at %s, but start failed: %w", path, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Installed and started %s at %s\n", connectorUnitName, path)
			return nil
		},
	}
	install.Flags().StringVar(&profile, "profile", "", "use a named LMA login profile")
	install.Flags().IntVar(&capacity, "capacity", 4, "maximum concurrent connector requests (same as lma connect --capacity)")
	remove := &cobra.Command{
		Use: "remove", Short: "Stop and remove the LMA connector user service",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireLinuxSystemd(); err != nil {
				return err
			}
			path, err := connectorUnitPath()
			if err != nil {
				return err
			}
			if _, err := os.Stat(path); err != nil {
				return err
			}
			if err := runUserSystemctl("disable", "--now", connectorUnitName); err != nil {
				return err
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			if err := runUserSystemctl("daemon-reload"); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Removed", connectorUnitName)
			return nil
		},
	}
	service.AddCommand(install, remove)
	return service
}

func requireLinuxSystemd() error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("user services are supported on Linux with systemd only")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return fmt.Errorf("systemctl is required: %w", err)
	}
	return nil
}

func connectorUnitPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "systemd", "user", connectorUnitName), nil
}

func systemdQuote(value string) (string, error) {
	if value == "" || strings.ContainsAny(value, "\n\r\x00") {
		return "", fmt.Errorf("invalid systemd argument")
	}
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	value = strings.ReplaceAll(value, "%", "%%")
	return "\"" + value + "\"", nil
}

func connectorUnit(binary, profile string, capacity int) (string, error) {
	if !filepath.IsAbs(binary) {
		return "", fmt.Errorf("binary path must be absolute")
	}
	if capacity < 1 || capacity > 64 {
		return "", fmt.Errorf("capacity must be between 1 and 64")
	}
	quotedBinary, err := systemdQuote(binary)
	if err != nil {
		return "", err
	}
	execStart := fmt.Sprintf("%s connect --capacity %d", quotedBinary, capacity)
	if profile != "" {
		quotedProfile, err := systemdQuote(profile)
		if err != nil {
			return "", err
		}
		execStart += " --profile " + quotedProfile
	}
	return "[Unit]\nDescription=LMA local connector\n\n[Service]\nType=simple\nExecStart=" + execStart + "\nRestart=on-failure\nRestartSec=5s\n\n[Install]\nWantedBy=default.target\n", nil
}

func runUserSystemctl(args ...string) error {
	command := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}

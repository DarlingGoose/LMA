package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/DarlingGoose/lma/internal/buildinfo"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/spf13/cobra"
)

var (
	Version   = "dev"
	Commit    = "none"
	BuildDate = "unknown"
)

func effectiveCLIVersion() string {
	if v := strings.TrimSpace(Version); v != "" && v != "dev" {
		return v
	}
	return buildinfo.EffectiveVersion()
}

func effectiveCLICommit() string {
	if c := strings.TrimSpace(Commit); c != "" && c != "none" {
		return c
	}
	return buildinfo.EffectiveCommit()
}

func effectiveCLIBuildDate() string {
	if d := strings.TrimSpace(BuildDate); d != "" && d != "unknown" {
		return d
	}
	return buildinfo.EffectiveBuildDate()
}

// checkAndPrintCLIUpdate queries <serverURL>/v1/info/version and prints a
// friendly upgrade banner when the running LMA server advertises a newer tag.
// Errors are silently ignored unless verbose is true so offline/dev runs are
// never disrupted.
func checkAndPrintCLIUpdate(ctx context.Context, w io.Writer, serverURL string, verbose bool) {
	if w == nil || strings.TrimSpace(serverURL) == "" {
		return
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("LMA_NO_UPDATE_CHECK")), "1") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("LMA_NO_UPDATE_CHECK")), "true") {
		return
	}
	cur := effectiveCLIVersion()
	res, err := buildinfo.CheckForUpdate(ctx, nil, serverURL, cur)
	if err != nil {
		if verbose {
			fmt.Fprintf(w, "Update check failed: %v\n", err)
		}
		return
	}
	if res.UpdateRequired {
		fmt.Fprintf(w, "\n[REQUIRED UPDATE] Your lma CLI (%s) is below the minimum supported version (%s) for %s.\n", res.Current, res.MinSupported, serverURL)
		fmt.Fprintf(w, "  Upgrade now: %s\n", res.InstallCmd)
		fmt.Fprintf(w, "  Or download: %s\n\n", res.ReleasesURL)
		return
	}
	if res.UpdateAvailable {
		fmt.Fprintf(w, "\nA newer version of lma is available: %s (current: %s)\n", res.Latest, res.Current)
		fmt.Fprintf(w, "  Upgrade via Go: %s\n", res.InstallCmd)
		fmt.Fprintf(w, "  Or download:    %s\n\n", res.ReleasesURL)
		return
	}
	if verbose {
		fmt.Fprintf(w, "Up to date (local=%s, server=%s).\n", res.Current, res.ServerVersion)
	}
}

func newVersionCommand() *cobra.Command {
	var (
		checkFlag   bool
		serverFlag  string
		profileFlag string
	)
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print LMA version, build metadata, and connector protocol version",
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "lma %s (commit=%s built=%s os=%s/%s protocol=v%d)\n",
				effectiveCLIVersion(), effectiveCLICommit(), effectiveCLIBuildDate(), runtime.GOOS, runtime.GOARCH, tunnel.ProtocolVersion)
			if checkFlag {
				target := strings.TrimSpace(serverFlag)
				if target == "" {
					if cfgPath, _, err := configFiles(); err == nil {
						if profiles, err := loadProfiles(cfgPath); err == nil {
							if u, _, err := resolveServerURL("", os.Getenv("LMA_SERVER_URL"), profileFlag, profiles); err == nil {
								target = u
							}
						}
					}
				}
				if target == "" {
					fmt.Fprintln(cmd.ErrOrStderr(), "No server URL configured; pass --server <url> to check for updates.")
					return
				}
				checkAndPrintCLIUpdate(cmd.Context(), cmd.OutOrStdout(), target, true)
			}
		},
	}
	cmd.Flags().BoolVar(&checkFlag, "check", false, "check the configured LMA server for a newer CLI version")
	cmd.Flags().StringVar(&serverFlag, "server", "", "LMA server URL to check against")
	cmd.Flags().StringVar(&profileFlag, "profile", "", "profile name for resolving the server URL")
	return cmd
}

package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/DarlingGoose/lma/internal/buildinfo"
	"github.com/DarlingGoose/lma/internal/selfupdate"
	"github.com/spf13/cobra"
)

func newUpdateCommand() *cobra.Command {
	var (
		versionFlag string
		serverFlag  string
		profileFlag string
	)
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update the local lma binary to the latest (or server-advertised) release",
		Long:  "Downloads the SHA-256 verified GitHub release binary (or falls back to `go install`) and atomically replaces the running `lma` binary.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			target := strings.TrimSpace(versionFlag)
			if target == "" {
				// Try asking the configured server for its advertised CLI tag.
				srvURL := strings.TrimSpace(serverFlag)
				if srvURL == "" {
					if cfgPath, _, err := configFiles(); err == nil {
						if profiles, err := loadProfiles(cfgPath); err == nil {
							if u, _, err := resolveServerURL("", os.Getenv("LMA_SERVER_URL"), profileFlag, profiles); err == nil {
								srvURL = u
							}
						}
					}
				}
				if srvURL != "" {
					if check, err := buildinfo.CheckForUpdate(cmd.Context(), nil, srvURL, effectiveCLIVersion()); err == nil && strings.TrimSpace(check.Latest) != "" {
						target = check.Latest
					}
				}
			}
			if target == "" {
				target = "latest"
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Updating lma (%s -> %s)...\n", effectiveCLIVersion(), target)
			res, err := selfupdate.Update(cmd.Context(), selfupdate.Options{
				TargetVersion:  target,
				CurrentVersion: effectiveCLIVersion(),
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\nBinary: %s\n", res.Message, res.ExecutablePath)
			return nil
		},
	}
	cmd.Flags().StringVar(&versionFlag, "version", "", "target semver tag (e.g. v1.4.2) or 'latest'")
	cmd.Flags().StringVar(&serverFlag, "server", "", "LMA server URL to query for the recommended CLI tag")
	cmd.Flags().StringVar(&profileFlag, "profile", "", "profile name for resolving the server URL")
	return cmd
}

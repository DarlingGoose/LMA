package cmd

import (
	"fmt"
	"runtime"

	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/spf13/cobra"
)

var (
	Version   = "dev"
	Commit    = "none"
	BuildDate = "unknown"
)

func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print LMA version, build metadata, and connector protocol version",
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "lma %s (commit=%s built=%s os=%s/%s protocol=v%d)\n",
				Version, Commit, BuildDate, runtime.GOOS, runtime.GOARCH, tunnel.ProtocolVersion)
		},
	}
}

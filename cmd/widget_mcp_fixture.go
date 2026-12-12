package cmd

import (
	"github.com/DarlingGoose/lma/internal/widgetdata"
	"github.com/spf13/cobra"
)

func newWidgetMCPFixtureCommand() *cobra.Command {
	return &cobra.Command{Use: "widget-mcp-fixture", Hidden: true, Short: "Run the bounded reference MCP widget provider", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return widgetdata.ServeMCPFixture(cmd.InOrStdin(), cmd.OutOrStdout())
	}}
}

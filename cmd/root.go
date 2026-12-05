package cmd

import (
	"io"

	"github.com/spf13/cobra"
)

// NewRootCommand creates an independent command tree for the LMA server and CLI.
func NewRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "lma",
		Short:         "Local Model Anywhere server and connector",
		Long:          "LMA connects local Ollama models and MCP servers to an authenticated remote service. The same binary runs the service and its local connectors.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newServeCommand())
	root.AddCommand(newSetupCommand())
	root.AddCommand(newAuthCommand())
	root.AddCommand(newOllamaCommand())
	root.AddCommand(newMCPCommand())
	root.AddCommand(newDataCommand())
	root.AddCommand(newFilesCommand())
	root.AddCommand(newPluginCommand())
	root.AddCommand(newOpenCodeCommand())
	root.AddCommand(newWebCommand())
	root.AddCommand(newSpeechCommand())
	root.AddCommand(newDoctorCommand())
	root.AddCommand(newConnectCommand())
	root.AddCommand(newVersionCommand())
	return root
}

// Execute runs the command tree and returns errors to the caller.
func Execute() error { return NewRootCommand().Execute() }

// ExecuteWithIO is useful to hosts that embed the CLI or capture help output.
func ExecuteWithIO(args []string, out, errOut io.Writer) error {
	cmd := NewRootCommand()
	cmd.SetArgs(args)
	cmd.SetOut(out)
	cmd.SetErr(errOut)
	return cmd.Execute()
}

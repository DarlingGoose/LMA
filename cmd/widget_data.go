package cmd

import (
	"fmt"
	"github.com/DarlingGoose/lma/internal/widgetdata"
	"github.com/spf13/cobra"
)

func newWidgetDataCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "widget-data <kind> [arguments...]",
		Short:  "Emit bounded JSON data for local reference widgets",
		Hidden: true,
		Args:   cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := widgetdata.Collect(cmd.Context(), args[0], args[1:]...)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(result))
			return err
		},
	}
}

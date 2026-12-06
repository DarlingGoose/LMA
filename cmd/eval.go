package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/spf13/cobra"
)

func newEvalCommand() *cobra.Command {
	var (
		split      string
		mode       string
		includeRaw bool
		jsonOut    bool
	)

	evalCmd := &cobra.Command{
		Use:   "eval",
		Short: "Run reproducible reliability evaluation fixtures",
	}

	runCmd := &cobra.Command{
		Use:   "run",
		Short: "Score versioned labeled fixtures under deterministic or managed reliability policies",
		RunE: func(cmd *cobra.Command, _ []string) error {
			relMode := reliability.Mode(mode)
			pol, err := reliability.PresetPolicy(relMode)
			if err != nil {
				return err
			}
			fixtures := reliability.BuiltinEvalFixtures(reliability.EvalSplit(split))
			record, err := reliability.RunEvaluation(context.Background(), reliability.EvalRunConfig{
				DatasetVersion:     reliability.EvalDatasetVersion,
				Split:              reliability.EvalSplit(split),
				Policy:             pol,
				IncludeRawBaseline: includeRaw,
			}, fixtures, nil, nil)
			if err != nil {
				return err
			}
			if jsonOut {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(record)
			}
			fmt.Fprintf(os.Stdout, "Dataset: %s (split=%s, mode=%s, samples=%d)\n",
				record.DatasetVersion, split, record.Mode, record.ManagedMetrics.SampleCount)
			if record.RawMetrics != nil {
				fmt.Fprintf(os.Stdout, "Raw baseline:  false_accept=%.2f false_reject=%.2f accepted=%d/%d\n",
					record.RawMetrics.FalseAcceptRate, record.RawMetrics.FalseRejectRate,
					record.RawMetrics.AcceptedCount, record.RawMetrics.SampleCount)
			}
			fmt.Fprintf(os.Stdout, "Managed (%s): false_accept=%.2f false_reject=%.2f abstention=%.2f coverage=%.2f accepted=%d/%d\n",
				record.Mode, record.ManagedMetrics.FalseAcceptRate, record.ManagedMetrics.FalseRejectRate,
				record.ManagedMetrics.AbstentionRate, record.ManagedMetrics.CoverageRate,
				record.ManagedMetrics.AcceptedCount, record.ManagedMetrics.SampleCount)
			return nil
		},
	}

	runCmd.Flags().StringVar(&split, "split", "", "fixture split: calibration, held_out, or empty for all")
	runCmd.Flags().StringVar(&mode, "mode", "fast", "reliability mode: off, fast, balanced, strict")
	runCmd.Flags().BoolVar(&includeRaw, "compare-raw", true, "include raw (off) baseline comparison on identical fixtures")
	runCmd.Flags().BoolVar(&jsonOut, "json", false, "emit full EvalRunRecord as JSON")

	evalCmd.AddCommand(runCmd)
	return evalCmd
}

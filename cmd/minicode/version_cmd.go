package main

import (
	"encoding/json"
	"fmt"

	"github.com/HeShen-1/minicode/internal/buildinfo"
	"github.com/spf13/cobra"
)

func newVersionCommand() *cobra.Command {
	var shortOutput, jsonOutput bool
	cmd := &cobra.Command{
		Use:          "version",
		Short:        "Print build version and platform information",
		SilenceUsage: true,
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.NoArgs(cmd, args); err != nil {
				return cliError{2, err}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if shortOutput && jsonOutput {
				return usageError("--short conflicts with --json")
			}
			info := buildinfo.Current()
			switch {
			case shortOutput:
				_, err := fmt.Fprintln(cmd.OutOrStdout(), info.Version)
				return err
			case jsonOutput:
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(info)
			default:
				_, err := fmt.Fprintln(cmd.OutOrStdout(), info.String())
				return err
			}
		},
	}
	cmd.Flags().BoolVar(&shortOutput, "short", false, "Print only the version string")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Write build version metadata as JSON")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cliError{2, err} })
	return cmd
}

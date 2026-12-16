package main

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/spf13/cobra"
)

func newTrustCommand() *cobra.Command {
	var list bool
	cmd := &cobra.Command{
		Use:          "trust [path]",
		Short:        "Trust a project directory so its .minicode.toml can configure providers and tools",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := config.UserTrustStore()
			if err != nil {
				return err
			}
			if list {
				if len(args) > 0 {
					return usageError("--list does not take a path argument")
				}
				paths, err := store.Projects()
				if err != nil {
					return err
				}
				if len(paths) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "No trusted projects.")
					return nil
				}
				for _, p := range paths {
					fmt.Fprintln(cmd.OutOrStdout(), p)
				}
				return nil
			}
			target := config.BaseDir()
			if len(args) == 1 {
				target = args[0]
			}
			canonical, err := config.CanonicalProject(target)
			if err != nil {
				return err
			}
			if err := store.Set(canonical, true); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Trusted: %s\n", canonical)
			return nil
		},
	}
	cmd.Flags().BoolVar(&list, "list", false, "List trusted project directories")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cliError{2, err} })
	return cmd
}

func newUntrustCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "untrust [path]",
		Short:        "Remove a project directory from the trusted projects store",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := config.UserTrustStore()
			if err != nil {
				return err
			}
			target := config.BaseDir()
			if len(args) == 1 {
				target = args[0]
			}
			canonical, err := config.CanonicalProject(target)
			if err != nil {
				return err
			}
			if err := store.Set(canonical, false); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Untrusted: %s\n", canonical)
			return nil
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cliError{2, err} })
	return cmd
}

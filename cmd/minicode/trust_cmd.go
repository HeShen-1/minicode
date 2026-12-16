package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unicode"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/spf13/cobra"
)

func newTrustCommand() *cobra.Command {
	var list bool
	cmd := &cobra.Command{
		Use:          "trust [path]",
		Short:        "Trust a project directory so its .minicode.toml can configure providers and tools",
		Args:         maxOnePathArg,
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
					fmt.Fprintln(cmd.OutOrStdout(), safeDisplayPath(p))
				}
				return nil
			}
			canonical, err := resolveTrustTarget(args)
			if err != nil {
				return err
			}
			if err := store.Set(canonical, true); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Trusted: %s\n", safeDisplayPath(canonical))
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
		Args:         maxOnePathArg,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := config.UserTrustStore()
			if err != nil {
				return err
			}
			canonical, err := resolveTrustTarget(args)
			if err != nil {
				return err
			}
			if err := store.Set(canonical, false); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Untrusted: %s\n", safeDisplayPath(canonical))
			return nil
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cliError{2, err} })
	return cmd
}

func maxOnePathArg(_ *cobra.Command, args []string) error {
	if len(args) > 1 {
		return usageError("expected at most 1 path argument, got %d", len(args))
	}
	return nil
}

func resolveTrustTarget(args []string) (string, error) {
	target := config.BaseDir()
	if len(args) == 1 {
		if strings.TrimSpace(args[0]) == "" {
			return "", usageError("project path must not be empty")
		}
		target = args[0]
	}
	canonical, err := config.CanonicalProject(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) ||
			strings.Contains(err.Error(), "not a directory") || strings.Contains(err.Error(), "empty") {
			return "", usageError("invalid project path %q: %s", target, safeDisplayPath(err.Error()))
		}
		return "", errors.New(safeDisplayPath(err.Error()))
	}
	return canonical, nil
}

func safeDisplayPath(path string) string {
	for _, r := range path {
		if isControlOrBidi(r) {
			var b strings.Builder
			b.Grow(len(path))
			for _, ch := range path {
				if isControlOrBidi(ch) {
					q := strconv.QuoteRuneToASCII(ch)
					b.WriteString(q[1 : len(q)-1])
				} else {
					b.WriteRune(ch)
				}
			}
			return b.String()
		}
	}
	return path
}

func isControlOrBidi(r rune) bool {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return true
	}
	if (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
		return true
	}
	return unicode.Is(unicode.Cc, r)
}

package main

import (
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/HeShen-1/minicode/internal/buildinfo"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/eval"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/ui"
)

func main() {
	if err := newRoot().Execute(); err != nil {
		os.Exit(cliExitCode(err))
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "minicode",
		Short: "Minimal, transparent CLI coding agent",
		RunE: func(cmd *cobra.Command, args []string) error {
			if ver, _ := cmd.Flags().GetBool("version"); ver {
				cmd.SilenceUsage = true
				if len(args) > 0 || cmd.Flags().NFlag() > 1 {
					return usageError("--version cannot be combined with other flags or arguments")
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), buildinfo.Current().String())
				return err
			}
			if cmd.Flags().Changed("print") {
				return runPrint(cmd, args)
			}
			if term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) {
				return runNewUI(cmd)
			}
			cmd.SilenceUsage = true
			return usageError("interactive mode requires a TTY; use -p/--print <prompt> for non-interactive execution")
		},
	}
	// 显式在子命令分发前注册 -v/--version，避免 Cobra 延迟注册导致 --version -p <subcmd> 路由分叉。
	root.Flags().BoolP("version", "v", false, "Print build version and platform information")
	root.Flags().String("mode", "default", "Permission mode: default|work|plan|yolo")
	root.Flags().StringP("resume", "r", "", "Resume a previous session (see minicode sessions)")
	root.Flags().BoolP("continue", "c", false, "Continue the latest session in this project")
	root.Flags().String("lang", "", "Interactive UI language: en|zh (default: configured language or en)")
	addPrintFlags(root)

	root.AddCommand(&cobra.Command{
		Use:   "eval",
		Short: "Run the 25-task evaluation suite",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return eval.Run(cmd.OutOrStdout())
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "sessions",
		Short: "List previous sessions for the current project",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return listSessions(cmd.OutOrStdout())
		},
	})
	statsCmd := &cobra.Command{
		Use:   "stats",
		Short: "Summarize session and token usage over the last N days",
		RunE: func(cmd *cobra.Command, _ []string) error {
			days, _ := cmd.Flags().GetInt("days")
			return runStats(cmd.OutOrStdout(), days)
		},
	}
	statsCmd.Flags().Int("days", 30, "Number of recent calendar days to include")
	statsCmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cliError{2, err} })
	root.AddCommand(statsCmd)
	root.AddCommand(newInspectCommand())
	root.AddCommand(newSetupCommand())
	root.AddCommand(newTrustCommand())
	root.AddCommand(newUntrustCommand())
	root.AddCommand(newVersionCommand())
	return root
}

func listSessions(out io.Writer) error {
	rows, err := sessions.List(sessions.Dir(), config.BaseDir())
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "本项目还没有历史会话(正常聊一场就有了)。")
		return nil
	}
	for _, r := range rows {
		ts := r.StartedAt.Format("2006-01-02 15:04:05")
		if r.StartedAt.IsZero() {
			ts = "-"
		}
		shown := r.Summary
		if r.Name != "" { // #58:重命名优先显示
			shown = r.Name
		}
		fmt.Fprintf(out, "%s  %s  %s\n", ts, ui.SanitizeInline(r.ID), displaySummary(shown))
		if r.Name != "" { // 原首问降级为次行
			fmt.Fprintf(out, "    (原首问: %s)\n", displaySummary(r.Summary))
		}
	}
	return nil
}

// displaySummary 摘要限长显示(#26):先净化 ANSI/换行,再按 40 rune 截断加 …。
// 只限显示层,List 返回的数据不截断;完整首问在会话文件本体里。
func displaySummary(s string) string {
	const max = 40
	clean := ui.SanitizeInline(s)
	rs := []rune(clean)
	if len(rs) <= max {
		return clean
	}
	return string(rs[:max]) + "…"
}

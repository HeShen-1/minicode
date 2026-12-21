package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/ui"
	"github.com/spf13/cobra"
)

func newInspectCommand() *cobra.Command {
	var turn int
	var jsonOutput, latest bool
	var export string
	cmd := &cobra.Command{
		Use:          "inspect [session-id]",
		Short:        "Inspect recorded model requests, tools, compaction and usage",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 || latest && len(args) != 0 {
				return usageError("choose either a session ID or --latest")
			}
			if cmd.Flags().Changed("turn") && turn < 1 {
				return usageError("--turn must be at least 1")
			}
			if cmd.Flags().Changed("export") && export == "" {
				return usageError("--export needs an output path")
			}
			id := ""
			if len(args) == 1 {
				id = strings.TrimSuffix(args[0], ".jsonl")
				if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
					return usageError("invalid session ID")
				}
			}
			report, err := readInspection(sessions.Dir(), config.BaseDir(), id, turn)
			if err != nil {
				return err
			}
			if export != "" {
				if err := exportInspection(export, report); err != nil {
					return err
				}
			}
			if jsonOutput {
				return sessions.WriteAuditJSON(cmd.OutOrStdout(), report)
			}
			return writeInspection(cmd.OutOrStdout(), report)
		},
	}
	cmd.Flags().IntVar(&turn, "turn", 0, "Filter by user turn (1-based)")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Write structured JSON")
	cmd.Flags().StringVar(&export, "export", "", "Write a redacted JSON report to a new file")
	cmd.Flags().BoolVar(&latest, "latest", false, "Inspect the latest session in this project (the default)")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cliError{2, err} })
	return cmd
}

func readInspection(root, base, id string, turn int) (sessions.AuditReport, error) {
	path, err := sessions.FindAuditSession(root, base, id)
	if err != nil {
		return sessions.AuditReport{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return sessions.AuditReport{}, err
	}
	defer f.Close()
	return sessions.ReadAudit(f, strings.TrimSuffix(filepath.Base(path), ".jsonl"), turn)
}

func exportInspection(path string, report sessions.AuditReport) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := errors.Join(sessions.ExportRedacted(f, report), f.Close()); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

func writeInspection(w io.Writer, report sessions.AuditReport) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Session %s", report.SessionID)
	if report.UserTurn != 0 {
		fmt.Fprintf(&b, " · user turn %d", report.UserTurn)
	}
	fmt.Fprintf(&b, "\n%d requests · %d compactions · %d tools · %d usage records", len(report.Requests), len(report.Compactions), len(report.Tools), len(report.Usage))
	if len(report.Undos) > 0 {
		fmt.Fprintf(&b, " · %d undos", len(report.Undos))
	}
	b.WriteByte('\n')
	for _, warning := range report.Warnings {
		fmt.Fprintf(&b, "Warning: %s\n", warning)
	}
	for _, r := range report.Requests {
		fmt.Fprintf(&b, "\nRequest %s  model=%q endpoint=%q capture=%s", auditPosition(r.AuditPosition), r.Model, r.RedactedEndpoint, r.CaptureMode)
		if r.CallKind != "" {
			fmt.Fprintf(&b, " kind=%s", ui.SanitizeInline(string(r.CallKind)))
		}
		if r.SubagentCallID != "" {
			fmt.Fprintf(&b, " subagent=%q", ui.SanitizeInline(r.SubagentCallID))
		}
		b.WriteByte('\n')
		if r.PrivateCaptureRef != "" {
			fmt.Fprintf(&b, "  Private capture %q\n", r.PrivateCaptureRef)
		}
		fmt.Fprintf(&b, "  Config %q · instructions %q\n", r.ConfigSources, r.InstructionSources)
		fmt.Fprintf(&b, "  System prompt %d bytes SHA-256 %s\n  Tools %q SHA-256 %s\n", r.SystemPromptBytes, r.SystemPromptDigest, r.ToolSchemaNames, r.ToolSchemaDigest)
		fmt.Fprintf(&b, "  Messages %q · attachment sizes %v bytes\n", r.MessageOrder, r.AttachmentBytes)
	}
	for _, c := range report.Compactions {
		replaced := "none"
		if c.Replaced != nil {
			replaced = fmt.Sprintf("[%d,%d)", c.Replaced.From, c.Replaced.To)
		}
		fmt.Fprintf(&b, "\nCompaction %s  reason=%q threshold=%d tokens=%d→%d (%s) replaced=%s preserved=%q summary=%s fallback=%q\n",
			auditPosition(c.AuditPosition), c.TriggerReason, c.ThresholdTokens, c.TokensBefore, c.TokensAfter,
			c.TokenCountSource, replaced, c.PreservedToolCallGroups, c.SummaryStatus, c.Fallback)
	}
	for _, t := range report.Tools {
		start, raw := "not dispatched", "unknown"
		if t.StartedAt != nil {
			start = t.StartedAt.Format("15:04:05.000Z07:00")
		}
		if t.RawBytesKnown {
			raw = fmt.Sprint(t.RawBytes)
		}
		fmt.Fprintf(&b, "\nTool %s/%q %q  %s · %s→%s · %d ms\n", auditPosition(t.AuditPosition), t.CallID, t.ToolName,
			t.TerminalStatus, start, t.FinishedAt.Format("15:04:05.000Z07:00"), t.DurationMS)
		fmt.Fprintf(&b, "  Bytes raw=%s model=%d preview=%d · mode=%q rule=%q grant=%q persisted=%t",
			raw, t.TruncatedBytes, t.PreviewBytes, t.PermissionMode, t.MatchedRule, t.GrantScope, t.Persisted)
		if t.PersistErr != "" {
			fmt.Fprintf(&b, " error=%q", t.PersistErr)
		}
		b.WriteByte('\n')
	}
	if len(report.Undos) > 0 {
		fmt.Fprintf(&b, "\nUndos (%d)\n", len(report.Undos))
		for _, u := range report.Undos {
			fmt.Fprintf(&b, "  %s target_turn=%d outcome=%s · %s · had_commands=%t\n",
				auditPosition(u.AuditPosition), u.TargetTurn, ui.SanitizeInline(u.Outcome),
				u.FinishedAt.Format("15:04:05.000Z07:00"), u.HadCommands)
			if len(u.Restored) > 0 {
				fmt.Fprintf(&b, "    Restored %q\n", sanitizeInspectSlice(u.Restored))
			}
			if len(u.Removed) > 0 {
				fmt.Fprintf(&b, "    Removed %q\n", sanitizeInspectSlice(u.Removed))
			}
			if len(u.Conflicts) > 0 {
				fmt.Fprintf(&b, "    Conflicts %q\n", sanitizeInspectSlice(u.Conflicts))
			}
		}
	}
	fmt.Fprintf(&b, "\nUsage · %s\n", report.UsageNote)
	for _, u := range report.UsageByKind {
		if u.Calls > 1 {
			fmt.Fprintf(&b, "  %s total (%d calls) · input=%s output=%s cache read=%s cache write=%s\n",
				ui.SanitizeInline(string(u.CallKind)), u.Calls, countLabel(u.Input), countLabel(u.Output), countLabel(u.CacheRead), countLabel(u.CacheWrite))
		}
	}
	for _, u := range report.Usage {
		cost := string(u.Cost.Status)
		if u.Cost.Amount != nil {
			cost = fmt.Sprintf("%g %s (%s, %v)", *u.Cost.Amount, u.Cost.Currency, u.Cost.Source, u.Cost.RateTime)
		}
		subagent := ""
		if u.SubagentCallID != "" {
			subagent = fmt.Sprintf(" subagent=%q", ui.SanitizeInline(u.SubagentCallID))
		}
		fmt.Fprintf(&b, "  %s %s%s %s · input=%s output=%s cache read=%s cache write=%s cost=%s\n",
			auditPosition(u.AuditPosition), ui.SanitizeInline(string(u.CallKind)), subagent, u.Outcome, countLabel(u.Input), countLabel(u.Output), countLabel(u.CacheRead), countLabel(u.CacheWrite), cost)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func auditPosition(p sessions.AuditPosition) string {
	return fmt.Sprintf("%d/%d/%d", p.UserTurn, p.ModelTurn, p.Attempt)
}

func countLabel(n *int) string {
	if n == nil {
		return "unknown"
	}
	return fmt.Sprint(*n)
}

func sanitizeInspectSlice(items []string) []string {
	clean := make([]string, len(items))
	for i, item := range items {
		clean[i] = ui.SanitizeInline(item)
	}
	return clean
}

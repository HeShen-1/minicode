package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

const (
	maxInlineDiffLines    = 16
	maxToolPreviewLines   = 6
	maxApprovalDiffLines  = 6
	maxActiveToolsVisible = 4
)

// RenderHeader 渲染会话启动时一次性提交的单行极简头：minicode · <model> · <mode> · <cwd>。
func RenderHeader(modelName, mode, cwd string, width int, pal Palette) string {
	modelName = SanitizeInline(modelName)
	if modelName == "" {
		modelName = "default"
	}
	mode = SanitizeInline(mode)
	if mode == "" {
		mode = string(permission.ModeDefault)
	}
	sep := pal.Muted.Render(" · ")
	left := pal.Brand.Render("minicode") + sep + pal.Muted.Render(modelName) + sep + pal.Muted.Render(mode)
	if cwd == "" {
		return FitWidth(left, width)
	}
	if width <= 0 {
		return left + sep + pal.Muted.Render(SanitizeInline(cwd))
	}
	leftW := ansi.StringWidth(left) + ansi.StringWidth(" · ")
	remain := width - leftW
	if remain < 8 {
		return FitWidth(left, width)
	}
	return left + sep + pal.Muted.Render(FitPathLeft(cwd, remain))
}

// RenderUserPrompt 渲染已提交的用户提问，一次性落入原生 scrollback。
func RenderUserPrompt(prompt string, width int, pal Palette) string {
	clean := SanitizeBlock(strings.TrimSpace(prompt))
	if clean == "" {
		return ""
	}
	bodyW := max(4, width-2)
	lines := WrapLines(clean, bodyW)
	out := make([]string, 0, len(lines))
	for i, l := range lines {
		if i == 0 {
			out = append(out, pal.Prompt.Render("› ")+l)
		} else {
			out = append(out, "  "+l)
		}
	}
	return strings.Join(out, "\n")
}

// RenderToolCommit 渲染已定稿的工具执行行，含紧凑头、有界红绿 Diff 与输出预览。
func RenderToolCommit(ev runner.ToolEvent, width int, pal Palette, msg i18n.Messages) string {
	marker, markerStyle := toolStatusMarker(ev.Status, pal)
	name := ToolDisplayName(ev.Name)

	summary := ""
	if ev.Diff != nil && ev.Diff.Path != "" {
		summary = SanitizeInline(ev.Diff.Path)
	} else if ev.Text != "" {
		firstLine := strings.SplitN(SanitizeBlock(ev.Text), "\n", 2)[0]
		summary = strings.TrimSpace(firstLine)
	}

	statsSuffix := ""
	if ev.Diff != nil {
		if ev.Diff.Stats.CountsKnown {
			statsSuffix = fmt.Sprintf(" (%s %s)",
				pal.Added.Render(fmt.Sprintf("+%d", ev.Diff.Stats.Added)),
				pal.Removed.Render(fmt.Sprintf("-%d", ev.Diff.Stats.Removed)),
			)
		} else if ev.Diff.Stats.Changed {
			statsSuffix = pal.Muted.Render(" (" + msg.DiffModified + ")")
		}
	}

	header := markerStyle.Render(marker) + " " + pal.Heading.Render(name)
	if summary != "" {
		header += " " + summary
	}
	header += statsSuffix
	out := []string{FitWidth(header, width)}

	if ev.Diff != nil && len(ev.Diff.Lines) > 0 {
		out = append(out, renderDiffLines(ev.Diff.Lines, maxInlineDiffLines, width, pal, msg)...)
		return strings.Join(out, "\n")
	}

	// 非 Diff 输出（如 Bash 输出、报错明细）保留紧凑预览，超限提示隐藏行数。
	if ev.Text != "" {
		rawLines := strings.Split(strings.TrimRight(SanitizeBlock(ev.Text), "\n"), "\n")
		// 首行已在头部摘要展示且只有一行时，不必重复打印。
		if len(rawLines) > 1 || ev.Status == sessions.ToolFailed || ev.Status == sessions.ToolDenied {
			start := 0
			if len(rawLines) > 1 && strings.TrimSpace(rawLines[0]) == summary {
				start = 1
			}
			body := rawLines[start:]
			shown := min(len(body), maxToolPreviewLines)
			gutter := pal.Gutter.Render("  │ ")
			lineW := max(4, width-4)
			for i := 0; i < shown; i++ {
				text := FitWidth(body[i], lineW)
				if ev.Status == sessions.ToolFailed || ev.Status == sessions.ToolDenied {
					out = append(out, gutter+pal.Err.Render(text))
				} else {
					out = append(out, gutter+pal.Muted.Render(text))
				}
			}
			if hidden := len(body) - shown; hidden > 0 {
				out = append(out, pal.Muted.Render("  "+FitWidth(fmt.Sprintf(msg.HiddenLinesFmt, hidden), max(4, width-2))))
			}
		}
	}

	return strings.Join(out, "\n")
}

func toolStatusMarker(status sessions.ToolTerminalStatus, pal Palette) (string, anyStyle) {
	switch status {
	case sessions.ToolFailed, sessions.ToolDenied:
		return "✗", pal.Err
	case sessions.ToolInterrupted:
		return "▸", pal.Warn
	case sessions.ToolOK:
		return "●", pal.OK
	default:
		return "●", pal.Muted
	}
}

// anyStyle 避免把 lipgloss.Style 暴露到未导出的渲染辅助签名之外。
type anyStyle interface {
	Render(...string) string
}

func renderDiffLines(lines []diff.Line, maxLines, width int, pal Palette, msg i18n.Messages) []string {
	shown := min(len(lines), maxLines)
	out := make([]string, 0, shown+1)
	lineW := max(6, width-2)
	for i := 0; i < shown; i++ {
		l := lines[i]
		text := SanitizeInline(l.Text)
		switch l.Kind {
		case '+':
			row := fmt.Sprintf("  %s", formatDiffRow('+', l.NewNo, text, lineW))
			out = append(out, pal.Added.Render(row))
		case '-':
			row := fmt.Sprintf("  %s", formatDiffRow('-', l.OldNo, text, lineW))
			out = append(out, pal.Removed.Render(row))
		case '@':
			out = append(out, "  "+pal.Hunk.Render(FitWidth(text, lineW)))
		case '~':
			out = append(out, "  "+pal.Muted.Render(FitWidth(text, lineW)))
		default:
			no := l.NewNo
			if no == 0 {
				no = l.OldNo
			}
			row := fmt.Sprintf("  %s", formatDiffRow(' ', no, text, lineW))
			out = append(out, pal.Muted.Render(row))
		}
	}
	if hidden := len(lines) - shown; hidden > 0 {
		out = append(out, "  "+pal.Muted.Render(FitWidth(fmt.Sprintf(msg.HiddenLinesFmt, hidden), lineW)))
	}
	return out
}

func formatDiffRow(prefix byte, lineNo int, text string, width int) string {
	var head string
	if lineNo > 0 {
		head = fmt.Sprintf("%4d %c ", lineNo, prefix)
	} else {
		head = fmt.Sprintf("     %c ", prefix)
	}
	avail := max(1, width-len(head))
	return head + FitWidth(text, avail)
}

// RenderCompaction 渲染上下文压缩留证行。
func RenderCompaction(ev *sessions.CompactionAuditEvent, width int, pal Palette, msg i18n.Messages) string {
	if ev == nil {
		return ""
	}
	line := fmt.Sprintf("▸ "+msg.CompactedFmt, ev.TokensBefore, ev.TokensAfter)
	if ev.TriggerReason != "" {
		line += " (" + SanitizeInline(ev.TriggerReason) + ")"
	}
	return pal.Muted.Render(FitWidth(line, width))
}

// RenderTurnFooter 渲染回合结束时的紧凑终态摘要（仅对非正常终态或有用量时显示）。
func RenderTurnFooter(res *runner.TurnResult, width int, pal Palette, msg i18n.Messages) string {
	if res == nil {
		return ""
	}
	switch res.Outcome {
	case runner.TurnInterrupted:
		return pal.Warn.Render(FitWidth("▸ "+msg.TurnInterrupted, width))
	case runner.TurnPermissionDenied:
		return pal.Err.Render(FitWidth("✗ "+msg.TurnDenied, width))
	case runner.TurnBudgetExceeded:
		return pal.Warn.Render(FitWidth("▸ "+msg.TurnBudgetExceeded, width))
	case runner.TurnFailed:
		errText := "unknown error"
		if res.Err != nil {
			errText = SanitizeInline(res.Err.Error())
		}
		return pal.Err.Render(FitWidth("✗ "+fmt.Sprintf(msg.TurnFailedFmt, errText), width))
	default:
		if res.Usage.Input > 0 || res.Usage.Output > 0 {
			summary := fmt.Sprintf("✓ in %d · out %d", res.Usage.Input, res.Usage.Output)
			return pal.Muted.Render(FitWidth(summary, width))
		}
		return ""
	}
}

// RenderApprovalBar 渲染位于底部受控区内的 4 态内联权限审批条（蓝图 §5.1）。
func RenderApprovalBar(ap *approvalState, width int, pal Palette, msg i18n.Messages) string {
	if ap == nil {
		return ""
	}
	toolName := ToolDisplayName(ap.Req.Request.Tool)
	target := ap.Req.Request.Command
	if target == "" {
		target = ap.Req.Request.RelPath
	}
	if target == "" {
		target = ap.Req.Request.AbsPath
	}
	target = SanitizeInline(target)

	var lines []string
	head := pal.Warn.Render("▸ "+msg.PermTitle) + pal.Muted.Render(" · ") + pal.Heading.Render(toolName)
	if strings.TrimSpace(ap.FrozenDraft) != "" {
		head += pal.Muted.Render(" · " + msg.PermDraftPreserved)
	}
	lines = append(lines, FitWidth(head, width))

	if target != "" {
		lines = append(lines, "  "+pal.Code.Render(FitWidth(target, max(4, width-2))))
	}
	if reason := SanitizeInline(ap.Req.Reason); reason != "" {
		lines = append(lines, "  "+pal.Muted.Render(FitWidth(reason, max(4, width-2))))
	}
	if ap.Req.Request.Diff != "" {
		diffLines := diff.ParseText(ap.Req.Request.Diff)
		if len(diffLines) > 0 {
			lines = append(lines, renderDiffLines(diffLines, maxApprovalDiffLines, width, pal, msg)...)
		}
	}

	// 仅展示可用项；不可记忆命令明确提示并置灰/省略 Session 与 Always。
	var opts []string
	for i, c := range ap.Choices {
		if !c.Enabled {
			continue
		}
		label := fmt.Sprintf("[%s] %s", c.Shortcut, c.Label)
		if i == ap.Selected {
			opts = append(opts, pal.Select.Render(label))
		} else {
			opts = append(opts, pal.Option.Render(label))
		}
	}
	lines = append(lines, FitWidth("  "+strings.Join(opts, " "), width))

	if !ap.CanSession && !ap.CanAlways {
		lines = append(lines, "  "+pal.Muted.Render(FitWidth(msg.PermCannotRemember, max(4, width-2))))
	}
	return strings.Join(lines, "\n")
}

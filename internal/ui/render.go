package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

const (
	maxInlineDiffLines      = 16
	maxToolPreviewLines     = 6
	maxApprovalDiffLines    = 6
	maxActiveToolsVisible   = 4
	maxThinkingPreviewLines = 4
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

// RenderUserPrompt 渲染已提交的用户提问，前导保留 1 个空行与启动头或上轮输出呼吸留白。
func RenderUserPrompt(prompt string, width int, pal Palette) string {
	clean := SanitizeBlock(strings.TrimSpace(prompt))
	if clean == "" {
		return ""
	}
	bodyW := max(4, width-2)
	lines := WrapLines(clean, bodyW)
	out := make([]string, 0, len(lines)+1)
	out = append(out, "")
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
	ordered := normalizeDiffOrder(lines)
	shown := min(len(ordered), maxLines)
	out := make([]string, 0, shown+1)
	lineW := max(6, width-2)
	for i := 0; i < shown; i++ {
		l := ordered[i]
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
	if hidden := len(ordered) - shown; hidden > 0 {
		out = append(out, "  "+pal.Muted.Render(FitWidth(fmt.Sprintf(msg.HiddenLinesFmt, hidden), lineW)))
	}
	return out
}

// normalizeDiffOrder 保证每个连续变更块内删除行 (-) 先于新增行 (+) 显示，符合标准 unified diff 阅读习惯。
func normalizeDiffOrder(lines []diff.Line) []diff.Line {
	if len(lines) == 0 {
		return nil
	}
	out := make([]diff.Line, 0, len(lines))
	for i := 0; i < len(lines); {
		if lines[i].Kind != '+' && lines[i].Kind != '-' {
			out = append(out, lines[i])
			i++
			continue
		}
		j := i
		for j < len(lines) && (lines[j].Kind == '+' || lines[j].Kind == '-') {
			j++
		}
		for k := i; k < j; k++ {
			if lines[k].Kind == '-' {
				out = append(out, lines[k])
			}
		}
		for k := i; k < j; k++ {
			if lines[k].Kind == '+' {
				out = append(out, lines[k])
			}
		}
		i = j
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

// formatThinkingDuration 将思考耗时格式化为克制紧凑的秒/分秒串（如 0.4s、1.5s、1m02s）。
func formatThinkingDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < 60*time.Second {
		tenths := (d + 50*time.Millisecond) / (100 * time.Millisecond)
		if tenths < 600 {
			return fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
		}
		d = 60 * time.Second
	}
	totalSecs := int(d.Round(time.Second) / time.Second)
	hours := totalSecs / 3600
	mins := (totalSecs % 3600) / 60
	secs := totalSecs % 60
	if hours > 0 {
		return fmt.Sprintf("%dh%02dm%02ds", hours, mins, secs)
	}
	return fmt.Sprintf("%dm%02ds", mins, secs)
}

// RenderThinkingCommit 渲染思考完成后的单行静默留证，并附带 Ctrl+O 展开提示。
func RenderThinkingCommit(durationMS int64, width int, pal Palette, msg i18n.Messages) string {
	dur := time.Duration(max(0, durationMS)) * time.Millisecond
	line := "▸ " + fmt.Sprintf(msg.ThoughtDoneFmt, formatThinkingDuration(dur)) + " · " + msg.ThoughtExpandHint
	return pal.Muted.Render(FitWidth(line, width))
}

// RenderTurnFooter 仅在非正常终态（中断/失败/拒绝/超预算）时渲染紧凑终态行；
// 正常 TurnOK 的用量已并入底部单行状态栏，避免相邻行重复显示同一 token 统计。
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
		return renderTurnFailed(fmt.Sprintf(msg.TurnFailedFmt, errText), width, pal)
	default:
		return ""
	}
}

func renderTurnFailed(full string, width int, pal Palette) string {
	const maxLines = 4
	if width <= 0 {
		return pal.Err.Render("✗ " + full)
	}
	bodyW := max(1, width-2)
	lines := WrapLines(full, bodyW)
	if len(lines) == 0 {
		lines = []string{""}
	}
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		lines[maxLines-1] = FitWidth(lines[maxLines-1]+"…", bodyW)
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		prefix := "  "
		if i == 0 {
			prefix = "✗ "
		}
		out[i] = pal.Err.Render(FitWidth(prefix+l, width))
	}
	return strings.Join(out, "\n")
}

// RenderApprovalBar 渲染位于底部受控区内的 4 态内联权限审批条（蓝图 §5.1）。
// 按垂直预算严格保底：目标信息与全部可选按钮永远完整可见（窄屏自动折行、绝不右截断隐藏），
// 选中项始终携带非颜色前缀标记 ▸，理由与 Diff 预览仅在剩余高度内展示。
func RenderApprovalBar(ap *approvalState, width, maxHeight int, pal Palette, msg i18n.Messages) string {
	if ap == nil {
		return ""
	}
	if width < 10 {
		width = 10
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

	head := pal.Warn.Render("▸ "+msg.PermTitle) + pal.Muted.Render(" · ") + pal.Heading.Render(toolName)
	if strings.TrimSpace(ap.FrozenDraft) != "" {
		head += pal.Muted.Render(" · " + msg.PermDraftPreserved)
	}
	mustHead := []string{FitWidth(head, width)}
	if target != "" {
		mustHead = append(mustHead, "  "+pal.Code.Render(FitWidth(target, max(4, width-2))))
	}

	// 全部可选按钮按宽度自动换行，保证窄屏（40 列等）绝不隐藏任何可被确认的选项。
	optRows := renderApprovalOptions(ap, width, pal)
	mustCount := len(mustHead) + len(optRows)

	var optional []string
	availExtra := maxHeight - mustCount
	if maxHeight <= 0 {
		availExtra = 100
	}
	if availExtra > 0 && !ap.CanSession && !ap.CanAlways {
		optional = append(optional, "  "+pal.Muted.Render(FitWidth(msg.PermCannotRemember, max(4, width-2))))
		availExtra--
	}
	if availExtra > 0 {
		if reason := SanitizeInline(ap.Req.Reason); reason != "" {
			optional = append(optional, "  "+pal.Muted.Render(FitWidth(reason, max(4, width-2))))
			availExtra--
		}
	}
	if availExtra > 0 && ap.Req.Request.Diff != "" {
		diffLines := diff.ParseText(ap.Req.Request.Diff)
		if len(diffLines) > 0 {
			limit := min(maxApprovalDiffLines, availExtra)
			// 如果会追加隐藏行提示，为该提示留出 1 行，避免总行数越界。
			if len(diffLines) > limit {
				if limit <= 1 {
					optional = append(optional, "  "+pal.Muted.Render(FitWidth(fmt.Sprintf(msg.HiddenLinesFmt, len(diffLines)), max(4, width-2))))
				} else {
					optional = append(optional, renderDiffLines(diffLines, limit-1, width, pal, msg)...)
				}
			} else {
				optional = append(optional, renderDiffLines(diffLines, limit, width, pal, msg)...)
			}
		}
	}

	out := make([]string, 0, len(mustHead)+len(optional)+len(optRows))
	out = append(out, mustHead...)
	out = append(out, optional...)
	out = append(out, optRows...)
	return strings.Join(out, "\n")
}

// renderApprovalOptions 将全部可用审批按钮按宽度换行，并为选中项附加无色可见标记 ▸。
func renderApprovalOptions(ap *approvalState, width int, pal Palette) []string {
	var tokens []string
	for i, c := range ap.Choices {
		if !c.Enabled {
			continue
		}
		marker := " "
		if i == ap.Selected {
			marker = "▸"
		}
		label := fmt.Sprintf("%s[%s] %s", marker, c.Shortcut, c.Label)
		var rendered string
		if i == ap.Selected {
			rendered = pal.Select.Render(label)
		} else {
			rendered = pal.Option.Render(label)
		}
		// 极窄终端退化为紧凑快捷键标记，保证仍可见且不溢出行宽。
		if ansi.StringWidth(rendered)+2 > width {
			compact := fmt.Sprintf("%s[%s]", marker, c.Shortcut)
			if i == ap.Selected {
				rendered = pal.Select.Render(compact)
			} else {
				rendered = pal.Option.Render(compact)
			}
		}
		tokens = append(tokens, rendered)
	}
	if len(tokens) == 0 {
		return nil
	}

	const indent = "  "
	var rows []string
	cur := indent
	curW := ansi.StringWidth(indent)
	for _, tok := range tokens {
		tw := ansi.StringWidth(tok)
		if curW > ansi.StringWidth(indent) && curW+1+tw > width {
			rows = append(rows, cur)
			cur = indent + tok
			curW = ansi.StringWidth(indent) + tw
			continue
		}
		if curW > ansi.StringWidth(indent) {
			cur += " " + tok
			curW += 1 + tw
		} else {
			cur += tok
			curW += tw
		}
	}
	if curW > ansi.StringWidth(indent) {
		rows = append(rows, cur)
	}
	return rows
}

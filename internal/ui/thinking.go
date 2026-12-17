package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
)

// renderThinkingBodyLines 对思考正文做净化折行并附加柔和 │ 边线；
// tailLimit > 0 时仅保留末尾若干行（供实时预览复用），<= 0 时返回全部行。
func renderThinkingBodyLines(text string, width, tailLimit int, pal Palette) []string {
	clean := strings.TrimSpace(SanitizeBlock(text))
	if clean == "" {
		return nil
	}
	const gutterPlain = "  │ "
	bodyW := max(4, width-ansi.StringWidth(gutterPlain))
	wrapped := WrapLines(clean, bodyW)
	if len(wrapped) == 0 {
		return nil
	}
	if tailLimit > 0 && len(wrapped) > tailLimit {
		wrapped = wrapped[len(wrapped)-tailLimit:]
	}
	gutter := pal.Gutter.Render(gutterPlain)
	lines := make([]string, 0, len(wrapped))
	for _, l := range wrapped {
		if l == "" {
			lines = append(lines, FitWidth(gutter, width))
			continue
		}
		lines = append(lines, FitWidth(gutter+pal.Muted.Render(l), width))
	}
	return lines
}

// RenderThinkingExpanded 渲染展开后的思考正文：▾ 标题行 + 全路径净化折行 + 柔和 │ 边线。
func RenderThinkingExpanded(text string, durationMS int64, width int, pal Palette, msg i18n.Messages) string {
	dur := time.Duration(max(0, durationMS)) * time.Millisecond
	head := "▾ " + fmt.Sprintf(msg.ThoughtDoneFmt, formatThinkingDuration(dur))
	lines := []string{pal.Muted.Render(FitWidth(head, width))}
	lines = append(lines, renderThinkingBodyLines(text, width, 0, pal)...)
	return strings.Join(lines, "\n")
}

func (m *Model) clearRetainedThinking() {
	m.lastThinkingText = ""
	m.lastThinkingDurMS = 0
	m.lastThinkingExpanded = false
}

// expandLastThinking 将最近一次已定稿的思考正文以柔和样式打印到原生 scrollback。
func (m *Model) expandLastThinking() tea.Cmd {
	if strings.TrimSpace(m.lastThinkingText) == "" {
		return m.printLine(m.pal.Muted, "▸ "+m.msg.ThoughtExpandEmpty)
	}
	m.lastThinkingExpanded = true
	rendered := RenderThinkingExpanded(m.lastThinkingText, m.lastThinkingDurMS, m.width, m.pal, m.msg)
	if m.lastCommitted == commitProse || m.lastCommitted == commitTool {
		rendered = "\n" + rendered
	}
	m.lastCommitted = commitThinking
	return m.commitPrintln(rendered)
}

func (m *Model) handleThinkingSlash(arg string) tea.Cmd {
	trimmed := strings.ToLower(strings.TrimSpace(arg))
	switch trimmed {
	case "":
		return m.openThinkingPicker()
	case "on":
		m.expandThinking = true
		return m.printLine(m.pal.OK, "✓ "+m.msg.SlashThinkingOn)
	case "off":
		m.expandThinking = false
		return m.printLine(m.pal.OK, "✓ "+m.msg.SlashThinkingOff)
	default:
		return m.printLine(m.pal.Err, "✗ "+m.msg.SlashThinkingUsage)
	}
}

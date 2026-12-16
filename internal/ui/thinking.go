package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
)

// RenderThinkingExpanded 渲染展开后的思考正文：▾ 标题行 + 全路径净化折行 + 柔和 │ 边线。
func RenderThinkingExpanded(text string, durationMS int64, width int, pal Palette, msg i18n.Messages) string {
	dur := time.Duration(max(0, durationMS)) * time.Millisecond
	head := "▾ " + fmt.Sprintf(msg.ThoughtDoneFmt, formatThinkingDuration(dur))
	lines := []string{pal.Muted.Render(FitWidth(head, width))}

	clean := strings.TrimSpace(SanitizeBlock(text))
	if clean == "" {
		return lines[0]
	}
	const gutterPlain = "  │ "
	bodyW := max(4, width-ansi.StringWidth(gutterPlain))
	gutter := pal.Gutter.Render(gutterPlain)
	for _, l := range WrapLines(clean, bodyW) {
		if l == "" {
			lines = append(lines, FitWidth(gutter, width))
			continue
		}
		lines = append(lines, FitWidth(gutter+pal.Muted.Render(l), width))
	}
	return strings.Join(lines, "\n")
}

func isCtrlO(k tea.Key) bool {
	return k.Code == 'o' && k.Mod == tea.ModCtrl && k.Text == ""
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
		if strings.TrimSpace(m.lastThinkingText) != "" {
			return m.expandLastThinking()
		}
		mode := "off"
		if m.expandThinking {
			mode = "on"
		}
		return m.printLine(m.pal.Muted, fmt.Sprintf("thinking=%s · %s", mode, m.msg.SlashThinkingUsage))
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

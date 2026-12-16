package statusbar

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/theme"
)

// ctxPercent 是 ctx 条的百分比(#39):只用最近一轮 prompt(CtxUsed)/窗口,
// 夹在 100;窗口未知返回 0(调用方据此走 k 记法,不显示百分比)。
func ctxPercent(s State) int {
	if s.CtxWindow <= 0 {
		return 0
	}
	pct := s.CtxUsed * 100 / s.CtxWindow
	if pct > 100 {
		pct = 100
	}
	return pct
}

// ctxBarWidth 矩形进度条的格数(用户 2026-11-23:▰▱ 五格 → 矩形条)。
const ctxBarWidth = 10

// ctxBarColor 进度条分段色:0–40% 绿(ok)/ 41–60% 黄(warn)/ 61–100% 红(err)。
// 主题没配对应色时返回空串(调用方不上色)。
func ctxBarColor(pct int, t theme.Theme) string {
	switch {
	case pct <= 40:
		return t.Colors.Ok
	case pct <= 60:
		return t.Colors.Warn
	default:
		return t.Colors.Err
	}
}

// ctxBars 矩形进度条,与百分比同源:pct 映射到 ctxBarWidth 格,已用格 █、余格 ░。
// 纯文本、不带 SGR——上色由 ctxBarStyled 负责(非 TTY 字节契约不带色)。
func ctxBars(pct int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	fill := (pct*ctxBarWidth + 99) / 100 // 向上取整:1% 起就亮一格,让"刚开始用"可见
	if fill > ctxBarWidth {
		fill = ctxBarWidth
	}
	return strings.Repeat("█", fill) + strings.Repeat("░", ctxBarWidth-fill)
}

// ctxBarStyled 进度条的上色出口:只在 TTY 且主题配了分段色时套 SGR,
// 非 TTY 直接返回纯文本(管道/评测逐字节稳定,AGENTS.md 非交互确定性)。
// 非 plain 主题用长方形块 █/░，已用格按阈值着色、空余格走 Faint 灰，浅/深底均清晰。
func ctxBarStyled(pct int, t theme.Theme, tty bool) string {
	if !tty {
		return ctxBars(pct)
	}
	c := ctxBarColor(pct, t)
	if c == "" {
		return ctxBars(pct)
	}
	if t.InputFrame == "rule" {
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		fill := (pct*ctxBarWidth + 99) / 100
		if fill > ctxBarWidth {
			fill = ctxBarWidth
		}
		used := ""
		if fill > 0 {
			used = lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render(strings.Repeat("█", fill))
		}
		rest := strings.Repeat("░", ctxBarWidth-fill)
		if t.Colors.Faint != "" && rest != "" {
			rest = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Colors.Faint)).Render(rest)
		}
		return used + rest
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render(ctxBars(pct))
}

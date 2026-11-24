// permission_render.go — alt-screen 权限模态的纯渲染层(v3)。
//
// 9 行底部保留区内的固定结构:顶边(标题)/ 命令或路径 / 原因 / diff(≤3 行)/
// 三枚选项 / 键位提示 / 底边。颜色只从主题令牌取;行模式不走这里,
// 退回文本三段式(见 lineSource.AskPermission)。
package main

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
)

// 权限模态最多占用的底部行数(altFooterRows=9):顶/底边 + 7 行内容。
const permModalRows = 9

// renderPermission 生成权限模态的行。sel:0 允许一次 / 1 总是允许 / 2 拒绝。
// sessionOnlyAlways:当前档位不持久化「总是允许」(default):a 只落会话 grant,
// 键位提示行改为事先说明生效范围。
func renderPermission(th theme.Theme, width int, req permission.Request, reason string, sel int, sessionOnlyAlways bool) []string {
	cs := roundFrame
	if th.InputFrame == "double" {
		cs = doubleFrame
	}
	inner := width - 4
	if inner < 8 {
		inner = 8
	}
	border := fgStyle(th.Colors.Faint)

	// 顶边:⚠ 需要确认 · 工具名(与输入框同构:两侧各一枚横线包住标签)
	title := "⚠ 需要确认 · " + req.Tool
	if uniseg.StringWidth(title) > inner-2 {
		title = fitHead(title, inner-2)
	}
	label := " " + title + " "
	topLen := 1 + uniseg.StringWidth(label) + 1
	fill := inner + 2 - topLen
	if fill < 0 {
		fill = 0
	}
	rows := []string{
		border.Render(cs.topL+cs.h) + warnStyle(th).Render(label) +
			border.Render(cs.h+strings.Repeat(cs.h, fill)+cs.topR),
	}

	// 目标:命令用 $,文件用 ✎;单行,掐尾保头。
	detail := req.Command
	glyph := "$ "
	if detail == "" {
		detail = req.RelPath
		if detail == "" {
			detail = req.AbsPath
		}
		glyph = "✎ "
	}
	if detail != "" {
		head := "  " + glyph
		line := fgStyle(th.Colors.Accent).Render(head) + " " + fitHead(detail, inner-uniseg.StringWidth(head)-2)
		rows = append(rows, modalRow(th, line, inner))
	}
	if reason != "" {
		rows = append(rows, modalRow(th, dim(th).Render("  "+fitHead(reason, inner-4)), inner))
	}

	// diff:第一处变更前后各带一点上下文,最多 3 行。
	rows = append(rows, permissionDiffRows(th, req.Diff, inner, 3)...)

	// 选项:三枚 + 有 diff 时追加「查看完整 diff」(#50),选中反色 + 语义色。
	labels := []string{"允许一次", "总是允许", "拒绝"}
	colors := []string{th.Colors.Ok, th.Colors.Warn, th.Colors.Err}
	if req.Diff != "" {
		labels = append(labels, "查看完整 diff")
		colors = append(colors, th.Colors.Dim)
	}
	var segs []string
	for i, label := range labels {
		st := dim(th)
		if i == sel {
			st = lipgloss.NewStyle().Reverse(true)
			if colors[i] != "" {
				st = st.Foreground(lipgloss.Color(colors[i]))
			}
		}
		segs = append(segs, st.Render(" "+label+" "))
	}
	optRow := centeredJoin(segs, "  ", inner)
	rows = append(rows, modalRow(th, optRow, inner))

	hint := dim(th).Render("↑↓ 选择 · ⏎ 确认 · y/a/N 直按 · Esc 拒绝")
	if sessionOnlyAlways {
		// default 档不持久化授权:a 只落会话 grant(见 Gate.grant / askDecision),
		// 事先说清生效范围,免得用户以为写进了配置。
		hint = warnStyle(th).Render("default 档「总是允许」仅本会话生效 · Shift+Tab 切 work 可写入配置 · Esc 拒绝")
	}
	rows = append(rows, modalRow(th, centerRow(hint, inner), inner))

	// 结构上限 9 行:目标/原因/diff 都各占一行,天然放得下;内容行
	// 再多也只在极窄屏发生,保留顶/底边与选项优先。
	if len(rows) >= permModalRows {
		rows = append(rows[:permModalRows-1], border.Render(cs.botL+strings.Repeat(cs.h, inner+2)+cs.botR))
		return rows
	}

	botFill := inner + 2
	rows = append(rows, border.Render(cs.botL+strings.Repeat(cs.h, botFill)+cs.botR))
	return rows
}

// permissionDiffRows 渲染 diff 片段:第一处变更前后各带一行上下文,最多 max 行。
// 大文件摘要(以 「(」 开头)只显示一行,暗色。
func permissionDiffRows(th theme.Theme, diff string, inner, max int) []string {
	if diff == "" || max <= 0 {
		return nil
	}
	lines := strings.Split(diff, "\n")
	if len(lines) == 0 {
		return nil
	}
	if strings.HasPrefix(lines[0], "(") || strings.HasPrefix(lines[0], "（") {
		return []string{modalRow(th, dim(th).Render("  "+fitHead(lines[0], inner-4)), inner)}
	}
	first := -1
	for i, ln := range lines {
		if strings.HasPrefix(ln, "+") || strings.HasPrefix(ln, "-") {
			first = i
			break
		}
	}
	if first < 0 {
		return nil
	}
	start := first - 1
	if start < 0 {
		start = 0
	}
	var out []string
	for i := start; i < len(lines) && len(out) < max; i++ {
		ln := lines[i]
		text := fitHead(ln, inner-4)
		var styled string
		switch {
		case strings.HasPrefix(ln, "+"):
			styled = fgStyle(th.Colors.Ok).Render("  " + text)
		case strings.HasPrefix(ln, "-"):
			styled = fgStyle(th.Colors.Err).Render("  " + text)
		default:
			styled = dim(th).Render("  " + text)
		}
		out = append(out, modalRow(th, styled, inner))
	}
	return out
}

// modalRow 给模态内容行套上左右边框并补齐宽。
func modalRow(th theme.Theme, content string, inner int) string {
	cs := roundFrame
	if th.InputFrame == "double" {
		cs = doubleFrame
	}
	border := fgStyle(th.Colors.Faint)
	return border.Render(cs.v) + " " + fitTail(content, inner) + " " + border.Render(cs.v)
}

// fgStyle 空颜色 = 无样式(自定义主题可以只设部分令牌)。
func fgStyle(c string) lipgloss.Style {
	if c == "" {
		return lipgloss.NewStyle()
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(c))
}

// warnStyle 权限模态标题的警示色;空则退回无样式。
func warnStyle(th theme.Theme) lipgloss.Style {
	if th.Colors.Warn != "" {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(th.Colors.Warn))
	}
	return lipgloss.NewStyle()
}

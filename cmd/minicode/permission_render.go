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
	"github.com/HeShen-1/minicode/internal/tui"
)

// 权限模态最多占用的底部行数(altFooterRows=9):顶/底边 + 7 行内容。
const permModalRows = 9

// permAlwaysLabel 「总是允许」选项带上生效范围(#65):同一个 a,在 default 档
// 只在本会话免问、在 work 档写进项目配置、撞上危险黑名单只放行这一次——
// 落槌之前就得知道自己在批什么。
func permAlwaysLabel(scope permission.GrantScope) string {
	switch scope {
	case permission.GrantConfig:
		return "总是允许 · 写入配置"
	case permission.GrantOnce:
		return "总是允许 · 仅此一次"
	default:
		return "总是允许 · 仅本会话"
	}
}

// permModalInfo 权限模态要展示的一次问询:请求、原因,以及「总是允许」的
// 生效范围(随档位与请求变化,Shift+Tab 换档时重算)。
type permModalInfo struct {
	req    permission.Request
	reason string
	scope  permission.GrantScope
	// inDefault:当前是 default 档,键位提示顺手指路「切档可写入配置」。
	inDefault bool
}

// permHintRow 键位提示。default 档补一句指路:以前这句话把整行键位提示
// 顶掉了,80 列下还被掐掉开头(#65)。
func permHintRow(info permModalInfo) string {
	hint := "←→ 选择 · ⏎ 确认 · y/a/N 直按 · Esc 拒绝"
	if info.inDefault {
		hint += " · Shift+Tab 切档可写入配置"
	}
	return hint
}

// renderPermission 生成权限模态的行(最多 maxRows 行,≤0 = permModalRows)。
// sel:0 允许一次 / 1 总是允许 / 2 拒绝(/ 3 查看完整 diff)。
//
// 行预算不够时按重要性让位:diff 先缩,再是原因,最后键位提示;标题、目标、
// 选项、底边永远在——它们才是做决定要看的。
func renderPermission(th theme.Theme, width int, info permModalInfo, sel int, maxRows int) []string {
	req, reason, scope := info.req, info.reason, info.scope
	if maxRows <= 0 {
		maxRows = permModalRows
	}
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
		title = tui.FitHead(title, inner-2)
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
	target := ""
	if detail != "" {
		head := "  " + glyph
		target = fgStyle(th.Colors.Accent).Render(head) + " " + tui.FitHead(detail, inner-uniseg.StringWidth(head)-2)
	}
	why := ""
	if reason != "" {
		why = dim(th).Render("  " + tui.FitHead(reason, inner-4))
	}

	// 选项:三枚 + 有 diff 时追加「查看完整 diff」(#50),选中反色 + 语义色。
	labels := []string{"允许一次", permAlwaysLabel(scope), "拒绝"}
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
	options := modalRow(th, centeredJoin(segs, "  ", inner), inner)

	// 行预算(#65):顶边、目标、选项、底边是做决定必看的,永远在。余下的行
	// 按重要性分给原因(为什么问)、键位提示、diff(最多 3 行);底栏再矮也
	// 不会像以前那样把标题和命令整行掐掉。
	budget := maxRows - 3 // 顶边 + 选项 + 底边
	if target != "" {
		budget--
	}
	showReason := why != "" && budget >= 1
	if showReason {
		budget--
	}
	showHint := budget >= 1
	if showHint {
		budget--
	}
	diffMax := 0
	if req.Diff != "" && budget > 0 {
		diffMax = min(3, budget)
	}

	if target != "" {
		rows = append(rows, modalRow(th, target, inner))
	}
	if showReason {
		rows = append(rows, modalRow(th, why, inner))
	}
	rows = append(rows, permissionDiffRows(th, req.Diff, inner, diffMax)...)
	rows = append(rows, options)
	if showHint {
		rows = append(rows, modalRow(th, tui.FitHead(permHintRow(info), inner), inner))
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
		return []string{modalRow(th, dim(th).Render("  "+tui.FitHead(lines[0], inner-4)), inner)}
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
		text := tui.FitHead(ln, inner-4)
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

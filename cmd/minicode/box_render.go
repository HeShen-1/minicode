// box_render.go — 输入框的纯渲染层(theme + 宽度 + 缓冲 → 行切片),无光标控制、无状态。
// 从 box.go 拆出,输出零变化(#v2 C 阶段前置重构)。
package main

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 框形字符集:round(CC 形态)与 double(磷光 CRT)。
type frameCharset struct {
	topL, topR, botL, botR, v, h string
}

var (
	roundFrame  = frameCharset{"╭", "╮", "╰", "╯", "│", "─"}
	doubleFrame = frameCharset{"╔", "╗", "╚", "╝", "║", "═"}
)

// renderBoxRows 画输入框的全部行:[顶边, 内容行…, 底边]。
// width 是终端总宽;内容区 = width-4(左右边框+内边距各一)。内容超宽时
// 尾部对齐保留(prompt 在行首,长文本掐头留尾,打字位置永远可见)。
// 空缓冲显示 Placeholder(暗色);InputLabel 嵌在顶边(磷光的段落标签)。
func renderBoxRows(th theme.Theme, width int, buffer string, menu menuState, menuVis int, picker pickerState, gauge gaugeState) []string {
	cs := roundFrame
	if th.InputFrame == "double" {
		cs = doubleFrame
	}
	inner := width - 4
	if inner < 8 {
		inner = 8
	}

	border := lipgloss.NewStyle()
	if th.Colors.Faint != "" {
		border = border.Foreground(lipgloss.Color(th.Colors.Faint))
	}
	faint := lipgloss.NewStyle()
	if th.Colors.Faint != "" {
		faint = faint.Foreground(lipgloss.Color(th.Colors.Faint))
	}
	accent := lipgloss.NewStyle()
	if th.Colors.Accent != "" {
		accent = accent.Foreground(lipgloss.Color(th.Colors.Accent))
	}

	// 顶边(可嵌标签)
	top := cs.h
	topLen := 1
	if th.InputLabel != "" {
		label := " " + th.InputLabel + " "
		top = cs.h + label + cs.h
		topLen = 1 + len([]rune(label)) + 1
	}
	fill := inner + 2 - topLen
	if fill < 0 {
		fill = 0
	}
	topRow := border.Render(cs.topL + top + strings.Repeat(cs.h, fill) + cs.topR)

	// 内容行:一行缓冲一行物理行(多行粘贴自然展开);prompt 令牌自带
	// 尾随空格,不再额外补(与 replPrompt 同形)
	var lines []string
	if buffer == "" {
		lines = []string{""}
	} else {
		lines = strings.Split(buffer, "\n")
	}
	rows := make([]string, 0, len(lines)+6)
	rows = append(rows, topRow)
	for _, ln := range lines {
		var content string
		if buffer == "" {
			ph := faint
			if th.FaintAttr && th.StatusValueColor != "" { // plain: faint attr reads as bright text on some terminals, use solid gray instead
				ph = lipgloss.NewStyle().Foreground(lipgloss.Color(th.StatusValueColor))
			}
			content = ph.Render(th.Placeholder)
		} else {
			content = accent.Render(displayPrompt(th)) + ln
		}
		rows = append(rows, border.Render(cs.v)+" "+fitTail(content, inner)+" "+border.Render(cs.v))
	}
	// 命令菜单(#33 反馈:命令必须全部可达):"/" 开头且未带参数时渲染
	// 滚动窗口(选中行尽量居中,↑↓ 可达每一条),随前缀过滤逐键收窄。
	entries := slashMenuEntries(buffer)
	if menu.closed || picker.open || gauge.open {
		entries = nil // 子框/数轴开着时不叠 slash 菜单
	}
	ms, me := menuWindow(menu.sel, len(entries), menuVis)
	for i := ms; i < me; i++ {
		c := entries[i]
		text := c.Name + " " + c.Short
		var row string
		if i == menu.sel {
			row = reverseStyle(th).Render(text)
			// v2:主题给了键位色就在选中行右侧补一枚 ⏎;plain 不设,字节不变。
			if th.MenuKeycapColor != "" {
				pad := inner - uniseg.StringWidth(text) - 1
				if pad < 1 {
					pad = 1
				}
				key := lipgloss.NewStyle().Foreground(lipgloss.Color(th.MenuKeycapColor)).Render("⏎")
				row += strings.Repeat(" ", pad) + key
			}
		} else {
			row = faint.Render(c.Name) + " " + dim(th).Render(c.Short)
		}
		rows = append(rows, border.Render(cs.v)+" "+fitTail(row, inner)+" "+border.Render(cs.v))
	}
	// effort 横版数轴(#33 反馈:居中+视觉增强,键位提示行删掉):
	// 档位一字排开、整行在框内水平居中;当前档反色+语义色+旋转帧,
	// 其余档暗色;两端夹取(数轴不回绕)。帧号读全局 effortTick(ticker 驱动重画)。
	if gauge.open && len(gauge.items) > 0 {
		var segs []string
		w := 0
		for i, it := range gauge.items {
			if i == gauge.sel {
				st := lipgloss.NewStyle().Reverse(true)
				if c := effortColor(it); c != "" {
					st = st.Foreground(lipgloss.Color(c))
				}
				segs = append(segs, st.Render(" "+effortFrame(effortTick)+it+" "))
				continue
			}
			segs = append(segs, dim(th).Render(it))
		}
		for _, seg := range segs {
			w += uniseg.StringWidth(ansiStrip(seg))
		}
		// 自适应(#33 反馈:数轴贴界面宽):宽裕用 " ─── ",收窄逐级缩到 "─",
		// 还放不下交给 fitTail 截断(末位保真)。
		sep := " ─── "
		if w+(len(segs)-1)*5 > inner {
			sep = " ─ "
		}
		if w+(len(segs)-1)*3 > inner {
			sep = "─"
		}
		row := centeredJoin(segs, sep, inner)
		rows = append(rows, border.Render(cs.v)+" "+fitTail(row, inner)+" "+border.Render(cs.v))
		// 选中档预算说明行:居中暗色(off 说明关闭,未知档不渲染)。
		if label := effortBudgetLabel(gauge.items[gauge.sel]); label != "" {
			rows = append(rows, border.Render(cs.v)+" "+fitTail(centerRow(dim(th).Render(label), inner), inner)+" "+border.Render(cs.v))
		}
	}

	// 候选子框(#33 /resume):滚动窗口,选中行反色;行数自适应屏高
	if picker.open && len(picker.items) > 0 {
		start, end := menuWindow(picker.sel, len(picker.items), menuVis)
		for i := start; i < end; i++ {
			row := dim(th).Render(picker.items[i])
			if i == picker.sel {
				row = reverseStyle(th).Render(picker.items[i])
			}
			rows = append(rows, border.Render(cs.v)+" "+fitTail(row, inner)+" "+border.Render(cs.v))
		}
	}
	rows = append(rows, border.Render(cs.botL+strings.Repeat(cs.h, inner+2)+cs.botR))
	return rows
}

// centeredJoin 拼接数轴段并整行居中:按显示宽算左缩进,放不下(pad≤0)
// 就左对齐交给 fitTail 截断。
func centeredJoin(segs []string, sep string, inner int) string {
	joined := strings.Join(segs, sep)
	pad := (inner - uniseg.StringWidth(ansiStrip(joined))) / 2
	if pad < 0 {
		pad = 0
	}
	return strings.Repeat(" ", pad) + joined
}

// centerRow 单行文本在内容区居中(带 SGR 安全)。
func centerRow(s string, inner int) string {
	pad := (inner - uniseg.StringWidth(ansiStrip(s))) / 2
	if pad < 0 {
		pad = 0
	}
	return strings.Repeat(" ", pad) + s
}

// reverseStyle 反色强调统一出口:个性主题再叠 Accent 前景,plain 空色 → 原样。
func reverseStyle(th theme.Theme) lipgloss.Style {
	st := lipgloss.NewStyle().Reverse(true)
	if th.Colors.Accent != "" {
		st = st.Foreground(lipgloss.Color(th.Colors.Accent))
	}
	return st
}

// dim 取主题的次级色样式(菜单说明行用)。
func dim(th theme.Theme) lipgloss.Style {
	if th.Colors.Dim != "" {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(th.Colors.Dim))
	}
	return lipgloss.NewStyle()
}

// fitTail 把(可能带 SGR 的)内容裁进 inner 显示宽:超宽掐头留尾加 …;
// 不超宽右侧补空格,让右边框落在固定列。宽度按剥色后的显示宽计。
func fitTail(s string, inner int) string {
	plain := ansiStrip(s)
	w := uniseg.StringWidth(plain)
	switch {
	case w <= inner:
		return s + strings.Repeat(" ", inner-w)
	case w > inner:
		keep := inner - 1 // 给前导 … 留一格
		// 从尾前切:找最大的尾前缀使其显示宽 ≤ keep(整 rune 推进)
		rs := []rune(s)
		var rev []rune
		acc := 0
		i := len(rs)
		for acc < keep && i > 0 {
			rw := uniseg.StringWidth(string(rs[i-1]))
			if acc+rw > keep {
				break
			}
			acc += rw
			rev = append([]rune{rs[i-1]}, rev...)
			i--
		}
		return "…" + string(rev) + strings.Repeat(" ", keep-acc)
	}
	return s
}

// cursorCol 内容行上打字点的列号(0 基,含左边框与内边距):
// 空缓冲落在行首(col 2,压在占位符首字上——CC/fzf 同款语义,
// 不再落进占位符中间);非空 = 2 + prompt 与最后一行文本的显示宽;
// 截断时贴右(2+inner)。
func cursorCol(th theme.Theme, buffer string, inner int) int {
	if buffer == "" {
		return 2
	}
	ps := strings.Split(buffer, "\n")
	last := ps[len(ps)-1]
	w := uniseg.StringWidth(displayPrompt(th)) + uniseg.StringWidth(last)
	if w > inner {
		return 2 + inner
	}
	return 2 + w
}

// box_render.go — 输入框的纯渲染层(theme + 宽度 + 缓冲 + 光标 → 行切片),
// 无光标控制、无状态。
//
// v3 输入编辑器:内容先经 layoutEdit 软换行,渲染层按物理行画框;光标
// (curRow, curCol) 跟着布局走,不再假设「永远在最后一行末尾」。框内容
// 超过底部保留区时围绕光标开窗,顶/底边用 … 提示还有内容。
package main

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// 框形字符集:round(CC 形态)与 double(磷光 CRT)。
type frameCharset struct {
	topL, topR, botL, botR, v, h string
}

var (
	roundFrame  = frameCharset{"╭", "╮", "╰", "╯", "│", "─"}
	doubleFrame = frameCharset{"╔", "╗", "╚", "╝", "║", "═"}
)

// searchState Ctrl-R 反向搜索的展示态。
type searchState struct {
	open  bool
	query string
	found bool
}

// boxInput 是一次输入框渲染的全部输入。
type boxInput struct {
	buffer     string
	cursor     int // rune 下标
	menu       menuState
	menuVis    int
	picker     pickerState
	gauge      gaugeState
	search     searchState
	atMenu     atMenuState // #44A:@ 文件补全菜单
	maxContent int         // >0:内容行上限(围绕光标开窗);0 = 不限制
	hints      []string    // 底边框键位提示(#71);nil = 纯横线底边框
	drawCursor bool        // 自画覆盖格光标(仅 alt-screen:终端光标已藏),见 box_cursor.go
}

// boxView 是渲染结果 + 光标在内容区里的位置。
type boxView struct {
	rows         []string
	curRow       int // 内容行下标(0 基,已扣窗口起点)
	curCol       int // 行内显示列(含提示词/缩进),0 基
	contentRows  int // 实际画出的内容行数
	totalContent int // 布局后的内容行总数
}

// boxLeftPad 输入内容区左侧占用的列数：rule 无左竖边仅 1 格内边距，round/double 为「│ 」占 2 列。
func boxLeftPad(th theme.Theme) int {
	if th.InputFrame == "rule" {
		return 1
	}
	return 2
}

// renderBox 画输入框的全部行:[顶边, 内容行…, 菜单/搜索/子框/数轴…, 底边]。
// width 是终端总宽;round/double 内容区 = width-4, rule(方案 A 无左右竖边) = width-2。
func renderBox(th theme.Theme, width int, in boxInput) boxView {
	isRule := th.InputFrame == "rule"
	cs := roundFrame
	if th.InputFrame == "double" {
		cs = doubleFrame
	}
	inner := width - 4
	if isRule {
		inner = width - 2
	}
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
	wrapRow := func(s string) string {
		if isRule {
			return " " + clipTail(s, inner)
		}
		return border.Render(cs.v) + " " + fitTail(s, inner) + " " + border.Render(cs.v)
	}

	lay := layoutEdit(th, inner, in.buffer, in.cursor)
	start, end := 0, len(lay.rows)
	if in.maxContent > 0 && len(lay.rows) > in.maxContent {
		start = lay.curRow - in.maxContent/2
		if start < 0 {
			start = 0
		}
		if start+in.maxContent > len(lay.rows) {
			start = len(lay.rows) - in.maxContent
		}
		end = start + in.maxContent
	}

	// 顶边(可嵌标签 + 上滚提示)
	topExtra := ""
	if start > 0 {
		topExtra = "…"
	}
	var topRow string
	if isRule {
		topRow = border.Render(topRule(inner+2, th.InputLabel, topExtra))
	} else {
		top := cs.h
		topLen := 1
		if th.InputLabel != "" {
			label := " " + th.InputLabel + " "
			top = cs.h + label + cs.h
			topLen = 1 + uniseg.StringWidth(label) + 1
		}
		fill := inner + 2 - topLen - len([]rune(topExtra))
		if fill < 0 {
			fill = 0
		}
		topRow = border.Render(cs.topL + top + strings.Repeat(cs.h, fill) + topExtra + cs.topR)
	}

	rows := make([]string, 0, len(lay.rows)+8)
	rows = append(rows, topRow)
	contentRows := 0
	prompt := displayPrompt(th)
	cursorSt := cursorStyleFor(th)
	cursorRow, cursorCol := lay.curRow, lay.curCol
	// line-mode:软换行恰好填满一行时布局把光标记在行尾(curCol == inner),
	// 定位到下一条物理行行首。自画光标(覆盖格)不走这条:满行回退覆盖
	// 前一个 grapheme,见 box_cursor.go。
	if !in.drawCursor && cursorCol >= inner && cursorRow < len(lay.rows)-1 {
		cursorRow++
		cursorCol = 0
	}
	// 空缓冲 + 自画光标:覆盖格画在提示符之后(下面拼行内容),布局记的
	// (0,0) 却是提示符之前。隐藏的终端光标要跟着覆盖格走——输入法候选框
	// 锚的是终端光标(#70 实测:空缓冲时候选框停在提示符上,与覆盖格分家)。
	if in.drawCursor && in.buffer == "" && !in.picker.open && !in.gauge.open {
		cursorCol = uniseg.StringWidth(prompt)
	}
	for i := start; i < end; i++ {
		row := lay.rows[i]
		var content string
		if in.buffer == "" {
			ph := faint
			if th.FaintAttr && th.StatusValueColor != "" { // plain: faint attr 在部分终端读成亮色,用实心灰
				ph = lipgloss.NewStyle().Foreground(lipgloss.Color(th.StatusValueColor))
			}
			content = ph.Render(th.Placeholder)
			// 空缓冲 + 自画光标:补上提示符并把覆盖格(一个反色空格)放在
			// 提示符与占位符之间(屏幕形态 `❯ █ 想做什么?`);line-mode
			// 不画光标,形态不变。
			if in.drawCursor && !in.picker.open && !in.gauge.open {
				content = accent.Render(prompt) + cursorSt.Render(" ") + " " + content
			}
		} else if row.prompt {
			content = accent.Render(prompt) + strings.TrimPrefix(row.text, prompt)
		} else {
			content = row.text
		}
		// 先给 chip 标签着色再叠光标:覆盖格自己管理格前/格后的 SGR 接回,
		// 反过来让着色层去渲染一个中间夹着覆盖格的标签会把样式搅乱。
		content = styleChipLabels(content, th)
		// 自画光标(box_cursor.go)只在 alt-screen 启用(终端光标已藏);
		// line-mode 终端光标可见,再画一个会重影。候选子框/数轴开着时
		// 输入行不是焦点,不画。覆盖格可能回退到前一个 grapheme,落列
		// 以实际为准,隐藏的终端光标跟着走。
		if in.drawCursor && in.buffer != "" && i-start == cursorRow && !in.picker.open && !in.gauge.open {
			content, cursorCol = overlayCursor(content, cursorCol, cursorSt, inner)
		}
		rows = append(rows, wrapRow(content))
		contentRows++
	}

	// 命令菜单(#33 反馈:命令必须全部可达):"/" 开头且未带参数时渲染
	// 滚动窗口(选中行尽量居中,↑↓ 可达每一条),随前缀过滤逐键收窄。
	entries := slashMenuEntries(in.buffer)
	if in.menu.closed || in.picker.open || in.gauge.open || in.search.open {
		entries = nil // 子框/数轴/搜索开着时不叠 slash 菜单
	}
	ms, me := menuWindow(in.menu.sel, len(entries), in.menuVis)
	for i := ms; i < me; i++ {
		c := entries[i]
		text := c.Name + " " + c.Short
		var row string
		if i == in.menu.sel {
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
		rows = append(rows, wrapRow(row))
	}

	// @ 文件补全菜单(#44A):与 slash 菜单同款滚动窗口,选中行反色 + ⏎。
	if in.atMenu.open && len(in.atMenu.items) > 0 && !in.picker.open && !in.gauge.open && !in.search.open {
		ms, me := menuWindow(in.atMenu.sel, len(in.atMenu.items), in.menuVis)
		for i := ms; i < me; i++ {
			text := "@" + in.atMenu.items[i]
			var row string
			if i == in.atMenu.sel {
				row = reverseStyle(th).Render(text)
				if th.MenuKeycapColor != "" {
					pad := inner - uniseg.StringWidth(text) - 1
					if pad < 1 {
						pad = 1
					}
					key := lipgloss.NewStyle().Foreground(lipgloss.Color(th.MenuKeycapColor)).Render("⏎")
					row += strings.Repeat(" ", pad) + key
				}
			} else {
				row = dim(th).Render(text)
			}
			rows = append(rows, wrapRow(row))
		}
	}

	// Ctrl-R 搜索行(v3):查询词 Accent,提示 Dim。
	if in.search.open {
		var row string
		switch {
		case in.search.query == "":
			row = accent.Render("⌕ ") + dim(th).Render("输入搜索词  ·  Ctrl-R 上一个 · ⏎ 采用 · Esc 取消")
		case in.search.found:
			row = accent.Render("⌕ "+in.search.query) + dim(th).Render("  ·  Ctrl-R 上一个 · ⏎ 采用 · Esc 取消")
		default:
			row = accent.Render("⌕ "+in.search.query) + dim(th).Render("  (无匹配)  ·  Esc 取消")
		}
		rows = append(rows, wrapRow(row))
	}

	// effort 横版数轴(#33 反馈:居中+视觉增强,键位提示行删掉):
	// 档位一字排开、整行在框内水平居中;当前档反色+语义色+旋转帧,
	// 其余档暗色;两端夹取(数轴不回绕)。帧号读全局 effortTick(ticker 驱动重画)。
	if in.gauge.open && len(in.gauge.items) > 0 {
		var segs []string
		w := 0
		for i, it := range in.gauge.items {
			if i == in.gauge.sel {
				st := lipgloss.NewStyle().Reverse(true)
				if c := statusbar.EffortColor(it); c != "" {
					st = st.Foreground(lipgloss.Color(c))
				}
				segs = append(segs, st.Render(" "+statusbar.EffortFrame(effortTick)+it+" "))
				continue
			}
			segs = append(segs, dim(th).Render(it))
		}
		for _, seg := range segs {
			w += uniseg.StringWidth(tui.Strip(seg))
		}
		sep := " ─── "
		if w+(len(segs)-1)*5 > inner {
			sep = " ─ "
		}
		if w+(len(segs)-1)*3 > inner {
			sep = "─"
		}
		row := centeredJoin(segs, sep, inner)
		rows = append(rows, wrapRow(row))
		if label := effortDepthLabel(in.gauge.items[in.gauge.sel]); label != "" {
			rows = append(rows, wrapRow(centerRow(dim(th).Render(label), inner)))
		}
	}

	// 候选子框(#33 /resume):滚动窗口,选中行反色;行数自适应屏高
	if in.picker.open && len(in.picker.items) > 0 {
		pStart, pEnd := menuWindow(in.picker.sel, len(in.picker.items), in.menuVis)
		for i := pStart; i < pEnd; i++ {
			row := dim(th).Render(in.picker.items[i])
			if i == in.picker.sel {
				row = reverseStyle(th).Render(in.picker.items[i])
			}
			rows = append(rows, wrapRow(row))
		}
	}

	// #52:选中项预览(最多 3 行):/resume 的首问/近问/轮数时间模型。
	for _, l := range in.picker.preview {
		rows = append(rows, wrapRow(dim(th).Render(fitTail(l, inner))))
	}

	// 框下独立键位行已移除(用户 2026-11-23);#71 翻案:固定几条提示嵌进
	// 底边框右端(box_keyhints.go),不占行。
	botExtra := ""
	if end < len(lay.rows) {
		botExtra = "…"
	}
	if isRule {
		rows = append(rows, border.Render(bottomRule(inner+2, in.hints, botExtra)))
	} else {
		rows = append(rows, border.Render(bottomBorder(cs, inner, in.hints, botExtra)))
	}

	// 光标行/列回报给调用方定位(隐藏的)终端光标:与自画光标同一位置,
	// 这样 alt 退出瞬间(?25h)终端光标正好落在覆盖格光标处,不跳。
	curRow := cursorRow - start
	if curRow < 0 {
		curRow = 0
	}
	if curRow >= contentRows && contentRows > 0 {
		curRow = contentRows - 1
	}
	curCol := cursorCol
	if curCol > inner {
		curCol = inner
	}
	return boxView{
		rows:         rows,
		curRow:       curRow,
		curCol:       curCol,
		contentRows:  contentRows,
		totalContent: len(lay.rows),
	}
}

// centeredJoin 拼接数轴段并整行居中:按显示宽算左缩进,放不下(pad≤0)
// 就左对齐交给 fitTail 截断。
func centeredJoin(segs []string, sep string, inner int) string {
	joined := strings.Join(segs, sep)
	pad := (inner - uniseg.StringWidth(tui.Strip(joined))) / 2
	if pad < 0 {
		pad = 0
	}
	return strings.Repeat(" ", pad) + joined
}

// centerRow 单行文本在内容区居中(带 SGR 安全)。
func centerRow(s string, inner int) string {
	pad := (inner - uniseg.StringWidth(tui.Strip(s))) / 2
	if pad < 0 {
		pad = 0
	}
	return strings.Repeat(" ", pad) + s
}

// reverseStyle 反色强调统一出口:个性主题再叠 Accent 前景,plain 空色 → 原样。
func reverseStyle(th theme.Theme) lipgloss.Style {
	st := lipgloss.NewStyle().Reverse(true)
	// #56:selection 令牌优先(选中/焦点行);未配置回落 Accent,plain 两者皆空。
	fg := th.Colors.Accent
	if th.Selection != "" {
		fg = th.Selection
	}
	if fg != "" {
		st = st.Foreground(lipgloss.Color(fg))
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
// 软换行后内容行通常已 ≤ inner,这里只兜底单字符超宽/极端窄屏。
func fitTail(s string, inner int) string {
	plain := tui.Strip(s)
	w := uniseg.StringWidth(plain)
	switch {
	case w <= inner:
		return s + strings.Repeat(" ", inner-w)
	case w > inner:
		keep := inner - 1 // 给前导 … 留一格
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

// renderBoxRows 兼容包装(旧测试/旧调用):光标在缓冲末尾,不限制内容行数。
func renderBoxRows(th theme.Theme, width int, buffer string, menu menuState, menuVis int, picker pickerState, gauge gaugeState) []string {
	return renderBox(th, width, boxInput{
		buffer:  buffer,
		cursor:  len([]rune(buffer)),
		menu:    menu,
		menuVis: menuVis,
		picker:  picker,
		gauge:   gauge,
	}).rows
}

// clipTail 同 fitTail 但不右侧补空格：供 rule 无右竖边形态使用，不输出无意义尾随空格。
func clipTail(s string, inner int) string {
	if uniseg.StringWidth(tui.Strip(s)) <= inner {
		return s
	}
	return strings.TrimRight(fitTail(s, inner), " ")
}

// cursorCol 内容行上打字点的列号(0 基,含左侧留白/边框),兼容旧测试:
// 等价于「光标在缓冲末尾」时的布局列。
func cursorCol(th theme.Theme, buffer string, inner int) int {
	lay := layoutEdit(th, inner, buffer, len([]rune(buffer)))
	return boxLeftPad(th) + lay.curCol
}

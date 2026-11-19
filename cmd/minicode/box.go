// 边框输入框(#31):CC 形态的行式输入区——顶边、内容行、底边,逐键原地重绘。
// 不引 bubbletea:全部动作就是「光标上移 N 行 + 逐行清行重画 + 光标归位」,
// REPL 的 select 循环与既有回显路径都不动。
//
// 分层:
//   - renderBoxRows:纯函数(theme + 宽度 + 缓冲 → 行切片),不带光标控制,
//     行内可带主题 SGR;测试不需要终端。
//   - redrawSeq/collapseSeq/clearSeq:纯函数(物理行 → ANSI 序列),同样可测。
//   - inputBox:有状态壳,唯一职责是记住屏上现有物理行数(height),
//     让下一次重画知道从哪里开始清;读写各一 goroutine,自带锁。
//
// 竞态纪律:主题快照只由主 goroutine 在 DrawPrompt 时换入(锁内);读循环的
// Redraw/Collapse/Clear 用快照渲染,绝不直接摸包级 statusTheme——/theme 热切
// 与逐键重绘并发时,换装在下一个 DrawPrompt 生效,永远无数据竞争。
package main

import (
	"fmt"
	"io"
	"strings"
	"sync"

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
			row = lipgloss.NewStyle().Reverse(true).Render(text)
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
				row = lipgloss.NewStyle().Reverse(true).Render(picker.items[i])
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

// redrawSeq 原地重画:先回到 prevH 行的顶(prevH>1 时上移),逐行清行写新行,
// 最后把光标放回内容行打字点(从底边行上移 upFromBottom 行——底边与
// 命令菜单都算在内——再定位列)。
func redrawSeq(rows []string, prevH, prevUp, cursorCol, upFromBottom int) string {
	var b strings.Builder
	// 光标停在上次渲染的内容行:回到框顶只需 contentRows = prevH-1-prevUp,
	// 不是 prevH-1(多走 prevUp 行会整框逐键漂移,屏上叠幽灵帧)。
	if n := prevH - 1 - prevUp; n > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", n)
	}
	for i, r := range rows {
		b.WriteString("\r\x1b[2K")
		b.WriteString(r)
		if i < len(rows)-1 {
			b.WriteString("\r\n")
		}
	}
	// 高度收缩(菜单收窄/关闭):旧渲染多出的尾部行整段清掉。
	if prevH > len(rows) {
		b.WriteString("\x1b[J")
	}
	// 光标归位:离开底边回到最后一行内容,再定位列
	if upFromBottom < 1 {
		upFromBottom = 1
	}
	fmt.Fprintf(&b, "\x1b[%dA\r", upFromBottom)
	if cursorCol > 0 {
		fmt.Fprintf(&b, "\x1b[%dC", cursorCol)
	}
	return b.String()
}

// collapseSeq 提交时收框:把框区域改写成回显文本(首行带 prompt,续行对齐
// 缩进),多余物理行整段抹除(ED),光标落在最后一行文本末尾——后续
// answerPrefix 的 "\n" 语义与旧路径完全一致。
func collapseSeq(textRows []string, prevH, prevUp int) string {
	var b strings.Builder
	if n := prevH - 1 - prevUp; n > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", n)
	}
	n := prevH
	if len(textRows) > n {
		n = len(textRows)
	}
	for i := 0; i < n; i++ {
		b.WriteString("\r\x1b[2K")
		if i < len(textRows) {
			b.WriteString(textRows[i])
		}
		if i < n-1 {
			b.WriteString("\r\n")
		}
	}
	// 先从底部行首 ED 抹掉全部残留,再落到回显末行的下一行行首——
	// 收框自带行分隔:斜杠提交不走 answerPrefix,后续输出从回显下一行
	// 开始,绝不盖掉回显(旧实现两条路都把光标留在回显行上)。
	b.WriteString("\x1b[J")
	if n > len(textRows) {
		fmt.Fprintf(&b, "\x1b[%dA", n-len(textRows))
	}
	b.WriteString("\r\n")
	return b.String()
}

// clearSeq 整框消失(EOF 退场):清掉全部物理行并把光标送回框顶,
// 后续退出语落在框原来的位置,不留三行空白。
func clearSeq(prevH, prevUp int) string {
	var b strings.Builder
	if n := prevH - 1 - prevUp; n > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", n)
	}
	for i := 0; i < prevH; i++ {
		b.WriteString("\r\x1b[2K")
		if i < prevH-1 {
			b.WriteString("\r\n")
		}
	}
	if prevH > 1 {
		fmt.Fprintf(&b, "\x1b[%dA", prevH-1)
	}
	b.WriteString("\x1b[J")
	return b.String()
}

// ansiStrip 剥掉 SGR 等 CSI 序列,取纯文本(宽度计算用)。
func ansiStrip(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				i = j + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// inputBox 有状态壳:记住屏上物理行数,串行化读/主两个 goroutine 的画框动作。
type inputBox struct {
	mu           sync.Mutex
	out          io.Writer
	width        func() int  // 终端宽探测(测试注入假实现)
	vis          int         // 可视行数预算(菜单/子框窗口高度,#33);0=未探测
	statusText   string      // 状态行快照(#33):主 goroutine 算好文本存这,读 goroutine 只读(闭包直读 statusState 有数据竞争)
	statusSnap   statusState // 渲染 statusText 时的状态快照(effort 动效 ticker 复算用,#33)
	snapW        int
	th           theme.Theme
	height       int
	active       bool
	prevUp       int  // cursor rest rows above last row (redraw pre-move math)
	menuSel      int  // slash menu selection (#33)
	menuClosed   bool // menu collapsed by Esc (#33)
	pickerOpen   bool
	pickerSel    int
	pickerItems  []string // 候选行(展示用)
	pickerVals   []string // 与候选行同序的取值
	pickerPrefix string   // 选中后拼命令的前缀(/theme | /resume )
	gaugeOpen    bool     // effort 横版数轴(#33)
	gaugeSel     int
	gaugeItems   []string
	gaugePrefix  string
}

func newInputBox(out io.Writer, width func() int) *inputBox {
	return &inputBox{out: out, width: width}
}

// DrawPrompt 主 goroutine 专用:等待输入态的入场画(刷新主题快照)。
func (b *inputBox) DrawPrompt(th theme.Theme, buffer string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.th = th
	b.draw(buffer) // 首落位的贴底/换行由 draw 内处理(shift+tab 回环是纯重画)
	b.active = true
}

// Redraw 读循环专用:逐键重画(用快照主题)。
func (b *inputBox) Redraw(buffer string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active {
		return
	}
	b.draw(buffer)
}

// Collapse 提交:框收成回显文本行,活动态复位。
func (b *inputBox) Collapse(text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active {
		return
	}
	indent := strings.Repeat(" ", uniseg.StringWidth(displayPrompt(b.th)))
	var rows []string
	for i, ln := range strings.Split(text, "\n") {
		if i == 0 {
			rows = append(rows, displayPrompt(b.th)+ln)
			continue
		}
		rows = append(rows, indent+ln)
	}
	if b.th.EchoBar { // 提交回显反色条(Claude Code 同款,#33)
		bar := lipgloss.NewStyle().Reverse(true)
		for i := range rows {
			rows[i] = bar.Render(rows[i])
		}
	}
	fmt.Fprint(b.out, collapseSeq(rows, b.height, b.prevUp))
	b.height, b.active = 0, false
}

// Clear 整框消失(EOF)。
func (b *inputBox) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.height > 0 {
		fmt.Fprint(b.out, clearSeq(b.height, b.prevUp))
	}
	b.height, b.active = 0, false
}

// IsActive 报告框是否在屏上(读循环据此决定 echo 走框重画还是旧行回显)。
func (b *inputBox) IsActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.active
}

// draw 无锁本体:渲染 + 原地重画 + 记录新高度。
// 宽度留一格余量(usable = 探测宽 - 1,封顶 100):行宽恰好贴满终端时,
// 最后一列的 pending-wrap 状态会让逐行重画每次漂移一行,屏上叠出一列
// 幽灵边框(2026-11-18 实机截图实锤);留白一格彻底避开,封顶守住阅读宽度。
func (b *inputBox) draw(buffer string) {
	w := 80
	if b.width != nil {
		if got := b.width(); got > 0 {
			w = got
		}
	}
	// 全宽自适应(#33 反馈:全屏没变化)——去掉 100 列封顶,框随终端宽走;
	// 仍留 1 列余量防 pending-wrap 漂移(实机教训)。
	usable := w - 1
	if usable < 40 {
		usable = 40
	}
	menuVis := b.vis - 6 // 顶底边+键位行+内容行的固定预算,余量给菜单/子框
	if menuVis < 3 {
		menuVis = 3
	}
	rows := renderBoxRows(b.th, usable, buffer, b.menuStateOf(buffer), menuVis, b.pickerStateOf(), b.gaugeStateOf())
	if b.statusText != "" { // 状态行钉在框底边之下(随框起落,#33 反馈)
		rows = append(rows, b.statusText)
	}
	if !b.active {
		// 随文流落位(#33 反馈轮 11:贴底绝对定位在历史不满屏时留下大段
		// 空隙,回显被钉在屏底、内容零散)。框永远落在最新一行正下方——
		// 历史写满一屏后自然贴底随滚,所有内容从上到下连续无洞。
		fmt.Fprint(b.out, "\n")
	}
	contentRows := 1
	if buffer != "" {
		contentRows = len(strings.Split(buffer, "\n"))
	}
	up := len(rows) - 1 - contentRows // 底边 + 菜单行都在内容行下方
	fmt.Fprint(b.out, redrawSeq(rows, b.height, b.prevUp, cursorCol(b.th, buffer, usable-4), up))
	b.height = len(rows)
	b.prevUp = up
}

// pickerState 候选子框状态:传给 renderBoxRows(纯渲染)。
type pickerState struct {
	open  bool
	sel   int
	items []string
}

// menuWindow 滚动窗口(菜单与子框共用,#33):选中行尽量居中,按总数与
// 可视行数夹取,返回 [start, end)。
func menuWindow(sel, total, vis int) (int, int) {
	if vis <= 0 {
		vis = 3
	}
	if total <= vis {
		return 0, total
	}
	start := sel - vis/2
	if start < 0 {
		start = 0
	}
	if maxStart := total - vis; start > maxStart {
		start = maxStart
	}
	return start, start + vis
}

// gaugeState 横版数轴状态:传给 renderBoxRows(纯渲染)。
type gaugeState struct {
	open  bool
	sel   int
	items []string
}

// menuState 菜单状态:传给 renderBoxRows。
type menuState struct {
	sel    int
	closed bool
}

// MenuOpen 报告缓冲处于斜杠菜单上下文(纯函数,不加锁)。
func (b *inputBox) MenuOpen(buffer string) bool {
	return len(slashMenuEntries(buffer)) > 0
}

// MoveSel 移动菜单选中(↑↓),按过滤结果夹取。
func (b *inputBox) MoveSel(buffer string, d int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	entries := slashMenuEntries(buffer)
	if len(entries) == 0 {
		b.menuSel = 0
		return
	}
	b.menuSel = ((b.menuSel+d)%len(entries) + len(entries)) % len(entries) // 回绕(#33 反馈:首尾相接)
}

// TakeSelected 取选中命令名并复位;菜单收起或无上下文 ok=false。
func (b *inputBox) TakeSelected(buffer string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	entries := slashMenuEntries(buffer)
	if b.menuClosed || len(entries) == 0 || b.menuSel >= len(entries) {
		b.menuSel = 0
		return "", false
	}
	name := entries[b.menuSel].Name
	b.menuSel = 0
	return name, true
}

// CloseMenu Esc 收起菜单(留文本)。
func (b *inputBox) CloseMenu() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.menuClosed = true
	b.menuSel = 0
}

// ReopenMenu 输入变化后重开菜单。
func (b *inputBox) ReopenMenu() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.menuClosed = false
}

// menuStateOf 汇总菜单状态(draw 锁内专用,不再加锁)。
func (b *inputBox) menuStateOf(buffer string) menuState {
	entries := slashMenuEntries(buffer)
	if len(entries) == 0 {
		b.menuSel = 0
		return menuState{}
	}
	if b.menuSel >= len(entries) {
		b.menuSel = len(entries) - 1
	}
	return menuState{sel: b.menuSel, closed: b.menuClosed}
}

// displayPrompt TTY 显示字形:PromptGlyph 空则退回 Prompt(管道口径不变)。
func displayPrompt(th theme.Theme) string {
	if th.PromptGlyph != "" {
		return th.PromptGlyph
	}
	return th.Prompt
}

// SetStatusSnapshot 连快照一起存(effort ticker 换帧复算用,#33)。
func (b *inputBox) SetStatusSnapshot(s statusState, w int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.statusSnap, b.snapW = s, w
}

// StatusSnapshot 读回快照与宽(ticker 用)。
func (b *inputBox) StatusSnapshot() (statusState, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statusSnap, b.snapW
}

// SetStatusText 主 goroutine 专用:换入状态行快照(宽按当前终端)。
func (b *inputBox) SetStatusText(text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.statusText = text
}

// OpenPicker 打开候选子框(#33 /resume、/theme):Enter 取 prefix+val 成完整命令。
func (b *inputBox) OpenPicker(items, vals []string, prefix string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(items) == 0 || len(items) != len(vals) {
		return // 校验失败不动旧子框(评审:防新 prefix 配旧候选拼错命令)
	}
	b.pickerPrefix = prefix // 锁内写、校验后写(评审两轮意见)
	b.pickerOpen, b.pickerSel, b.pickerItems, b.pickerVals = true, 0, items, vals
}

// ClosePicker 收掉子框(Esc 取消/开始打字)。
func (b *inputBox) ClosePicker() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pickerOpen = false
}

// PickerActive 报告子框是否开着。
func (b *inputBox) PickerActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pickerOpen
}

// PickerMove 子框选中移动(↑↓),按候选数夹取。
func (b *inputBox) PickerMove(d int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(b.pickerItems)
	if n == 0 {
		return
	}
	b.pickerSel = ((b.pickerSel+d)%n + n) % n // 回绕(#33 反馈)
}

// PickerPick 取选中值并收框;子框没开 ok=false。
func (b *inputBox) PickerPick() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.pickerOpen || len(b.pickerItems) == 0 {
		return "", false
	}
	v := b.pickerPrefix + b.pickerVals[b.pickerSel]
	b.pickerOpen = false
	return v, true
}

// pickerStateOf 汇总子框状态(draw 锁内专用)。
func (b *inputBox) pickerStateOf() pickerState {
	if !b.pickerOpen || len(b.pickerItems) == 0 {
		return pickerState{}
	}
	if b.pickerSel >= len(b.pickerItems) {
		b.pickerSel = len(b.pickerItems) - 1
	}
	return pickerState{open: true, sel: b.pickerSel, items: b.pickerItems}
}

// CycleSel Tab cycles through candidates(#33): selection wraps and returns the selected full name.
// When the common prefix already equals the buffer, continuing to Tab no longer "looks unresponsive".
func (b *inputBox) CycleSel(buffer string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	entries := slashMenuEntries(buffer)
	if len(entries) == 0 {
		return "", false
	}
	b.menuSel = (b.menuSel + 1) % len(entries) // 回绕(#33 反馈:Tab 首尾相接)
	return entries[b.menuSel].Name, true
}

// OpenGauge 打开横版数轴(#33 /effort):items 即档位序列,⏎ 取 prefix+item。
func (b *inputBox) OpenGauge(items []string, prefix string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(items) == 0 {
		return
	}
	b.gaugePrefix = prefix
	b.gaugeOpen, b.gaugeSel, b.gaugeItems = true, 0, items
}

// GaugeActive 报告数轴是否开着。
func (b *inputBox) GaugeActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gaugeOpen
}

// GaugeMove 数轴移动(←→/↑↓):两端夹取——数轴是刻度,不回绕(#33)。
func (b *inputBox) GaugeMove(d int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(b.gaugeItems)
	if n == 0 {
		return
	}
	b.gaugeSel += d
	if b.gaugeSel < 0 {
		b.gaugeSel = 0
	}
	if b.gaugeSel >= n {
		b.gaugeSel = n - 1
	}
}

// GaugePick 取当前档位拼命令并收轴;没开 ok=false。
func (b *inputBox) GaugePick() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.gaugeOpen || len(b.gaugeItems) == 0 {
		return "", false
	}
	v := b.gaugePrefix + b.gaugeItems[b.gaugeSel]
	b.gaugeOpen = false
	return v, true
}

// CloseGauge 收掉数轴(Esc 取消/开始打字)。
func (b *inputBox) CloseGauge() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gaugeOpen = false
}

// gaugeStateOf 汇总数轴状态(draw 锁内专用)。
func (b *inputBox) gaugeStateOf() gaugeState {
	if !b.gaugeOpen || len(b.gaugeItems) == 0 {
		return gaugeState{}
	}
	return gaugeState{open: true, sel: b.gaugeSel, items: b.gaugeItems}
}

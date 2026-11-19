// box.go 的骨架(inputBox 有状态壳):记住屏上物理行数,串行化读/主两个 goroutine 的画框动作。
// 唯一职责是记住屏上现有物理行数(height),让下一次重画知道从哪里开始清。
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
	// alt-screen 固定布局(用户 2026-11-19 选 C):非 nil 时输入框绝对定位在
	// 底部保留区,输出走滚动区;nil = 老 line-mode 相对光标序列。
	alt    *altLayout
	topRow int         // alt 模式下框顶的绝对行号(1 基)
	trans  *transcript // 下一段输出该落的行(alt 模式)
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
	if b.alt != nil {
		var sb strings.Builder
		sb.WriteString(b.clearFooter())
		// 回显打在 transcript 当前行(从 header 下方起),不是区底——
		// 否则历史不满屏时输出被推到屏幕中段,留出一大片空白。
		sb.WriteString(b.trans.seek())
		fmt.Fprint(b.out, sb.String())
		b.trans.writeLines(rows) // 经 writer 写出并记录,回看能看到自己发的问题
		b.height, b.active = 0, false
		return
	}
	fmt.Fprint(b.out, collapseSeq(rows, b.height, b.prevUp))
	b.height, b.active = 0, false
}

// CollapseQuiet 收框但不回显命令文本:给 picker / gauge 的二次确认用——
// 用户已经回显过 "/model" 了,选完模型不该再打一行 "/model glm-5.3"。
func (b *inputBox) CollapseQuiet() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active {
		return
	}
	if b.alt != nil {
		var sb strings.Builder
		sb.WriteString(b.clearFooter())
		sb.WriteString(b.trans.seek()) // 光标回到 transcript 当前行,不推进
		fmt.Fprint(b.out, sb.String())
	} else {
		fmt.Fprint(b.out, clearSeq(b.height, b.prevUp)+"\r\n")
	}
	b.height, b.active = 0, false
}

// Clear 整框消失(EOF)。
func (b *inputBox) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt != nil {
		fmt.Fprint(b.out, b.clearFooter())
	} else if b.height > 0 {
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
func (b *inputBox) termWidth() int {
	w := 80
	if b.width != nil {
		if got := b.width(); got > 0 {
			w = got
		}
	}
	return w
}

func (b *inputBox) draw(buffer string) {
	w := b.termWidth()
	// 全宽自适应(#33 反馈:全屏没变化)——去掉 100 列封顶,框随终端宽走;
	// 仍留 1 列余量防 pending-wrap 漂移(实机教训)。
	usable := w - 1
	if usable < 40 {
		usable = 40
	}
	menuVis := b.vis - 6 // 顶底边+键位行+内容行的固定预算,余量给菜单/子框
	if menuVis < 5 {
		menuVis = 5 // 菜单/子框至少 5 行(用户 2026-11-19 要求)
	}
	rows := renderBoxRows(b.th, usable, buffer, b.menuStateOf(buffer), menuVis, b.pickerStateOf(), b.gaugeStateOf())
	if b.statusText != "" { // 状态行钉在框底边之下(随框起落,#33 反馈)
		rows = append(rows, b.statusText)
	}
	if b.alt != nil {
		b.drawAlt(rows, buffer, usable-4)
		return
	}
	if !b.active && b.vis > len(rows)+1 {
		// 首落位默认贴底(用户 2026-11-19 要求):光标下沉到屏幕底行
		// (CSI B 触底自停、不进 scrollback),再上移框高回到框顶行。
		// 不滚屏、不覆盖历史,历史不满屏时下方留空由终端自然处理。
		fmt.Fprintf(b.out, "\x1b[%dB\x1b[%dA", b.vis-1, len(rows)-1)
	} else if !b.active {
		fmt.Fprint(b.out, "\n") // 屏太矮贴不了底:退回换行分隔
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

// Scroll 在固定布局里回看 transcript(delta<0 上翻 / >0 下翻),随后重绘
// 滚动区与输入框。任何打字都会调 Live() 回到底部。
func (b *inputBox) Scroll(delta int, buffer string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil || b.trans == nil || !b.active {
		return
	}
	b.trans.scrollBy(delta)
	b.paintScrollLocked(buffer)
}

// Live 回到实时位置(有新输出/用户打字时),重绘回最新。
func (b *inputBox) Live(buffer string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil || b.trans == nil || !b.active || b.trans.offset == 0 {
		return
	}
	b.trans.live()
	b.paintScrollLocked(buffer)
}

// paintScrollLocked 重绘滚动区(transcript 视图)+ 底部输入框。调用方持锁。
func (b *inputBox) paintScrollLocked(buffer string) {
	usable := b.termWidth() - 1
	if usable < 40 {
		usable = 40
	}
	var sb strings.Builder
	for i, r := range b.trans.view(usable) {
		sb.WriteString(clearRow(b.alt.regionTop() + i))
		sb.WriteString(r)
	}
	fmt.Fprint(b.out, sb.String())

	menuVis := b.vis - 6
	if menuVis < 5 {
		menuVis = 5
	}
	rows := renderBoxRows(b.th, usable, buffer, b.menuStateOf(buffer), menuVis, b.pickerStateOf(), b.gaugeStateOf())
	if b.statusText != "" {
		rows = append(rows, b.statusText)
	}
	b.drawAlt(rows, buffer, usable-4)
}

// clearFooter 清空整个底部保留区(框 + 状态行):重绘、收框、退出都用它,
// 防止菜单从 5 行缩到 1 行时残留旧行。
func (b *inputBox) clearFooter() string {
	var sb strings.Builder
	for r := b.alt.regionBottom() + 1; r <= b.alt.height; r++ {
		sb.WriteString(clearRow(r))
	}
	return sb.String()
}

// drawAlt 固定布局的画框:逐行绝对定位到底部保留区,不依赖 prevH 相对位移。
// 每次都重画全部行,光标最后落在内容行打字点;滚动区里的 transcript 不受影响。
func (b *inputBox) drawAlt(rows []string, buffer string, inner int) {
	top := b.alt.height - len(rows) + 1 // 底对齐:框底贴终端最后一行
	if top <= b.alt.regionBottom() {
		top = b.alt.regionBottom() + 1 // 框太高时不许压进滚动区
	}
	var sb strings.Builder
	// 先清整个底部保留区:上一次菜单/子框更高时,多出的行必须抹掉,
	// 否则删掉 "/" 收起菜单后会留下 /compact 之类的残影。
	for r := b.alt.regionBottom() + 1; r <= b.alt.height; r++ {
		sb.WriteString(clearRow(r))
	}
	for i, r := range rows {
		sb.WriteString(at(top+i, 1))
		sb.WriteString(r)
	}
	contentRows := 1
	if buffer != "" {
		contentRows = len(strings.Split(buffer, "\n"))
	}
	// rows[0] 是顶边;内容从 top+1 起,最后一行内容在 top+contentRows。
	sb.WriteString(at(top+contentRows, cursorCol(b.th, buffer, inner)+1))
	fmt.Fprint(b.out, sb.String())
	b.height, b.topRow = len(rows), top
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

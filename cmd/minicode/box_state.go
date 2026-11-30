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

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// SetLayout 换固定布局快照(#35/#38):主 goroutine 改窗时整体替换,读循环
// 在自己的锁内读,不再直接摸 alt/trans 字段。alt 指针一旦发布就不再改字段。
func (b *inputBox) SetLayout(alt *altLayout, trans *transcript, vis int) {
	b.mu.Lock()
	b.alt, b.trans, b.vis = alt, trans, vis
	if b.permOpen { // #65:问询挂着时布局变了,模态与文本三段式互换,问询不断
		switch {
		case alt == nil && !b.permText:
			// 模态随 alt-screen 一起消失。按键仍由权限路由收,但得让人看见
			// 该答什么:补出文本三段式。
			b.permText = true
			fmt.Fprint(b.out, permPromptText(b.permReq, b.permReason))
		case alt != nil && b.permText:
			// 布局回来(或 line-mode 期间长出固定布局):文本形态换成模态。
			b.permText = false
			b.drawPermissionLocked()
		}
	}
	b.mu.Unlock()
}

// ResetBodyBottom 别处重发 DECSTBM 后同步缓存与正文账本的滚动区底边(#65 N2/N3)。
// 只改缓存不够:控件若在重画框之前已经消失(查看器/面板退出、候选框收起),
// drawAlt 会因 desired==cache 不再下发也不再 reflow,账本就停在收缩值,
// 而终端已恢复整段正文——之后每轮输出都写在同一行。这里按同一几何一并 reflow,
// 锁序仍是 inputBox.mu → transcript.mu,与 drawAlt 一致。
func (b *inputBox) ResetBodyBottom(top, bottom int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bodyBottom = bottom
	if b.trans != nil && top > 0 && bottom >= top {
		b.trans.reflow(b.termWidth(), top, bottom)
	}
}

// SetBanner 记下欢迎字标占用的块(#65):横幅只在欢迎态展示,首问提交即收起。
func (b *inputBox) SetBanner(ids []blockID) {
	b.mu.Lock()
	b.bannerIDs = ids
	b.mu.Unlock()
}

// CollapseBanner 首问提交后删掉字标块(#65)。removeBlocks 会在实时态重画
// 滚动区;回看中只改账本(offset>0 的既有保护),回实时自然不见字标。
// line-mode 字标是直接打到屏幕的历史字节,这里 no-op,plain 契约不动。
func (b *inputBox) CollapseBanner() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil || b.trans == nil || len(b.bannerIDs) == 0 {
		return
	}
	ids := b.bannerIDs
	b.bannerIDs = nil
	b.trans.removeBlocks(ids)
}

// inputBox 有状态壳:记住屏上物理行数,串行化读/主两个 goroutine 的画框动作。
type inputBox struct {
	mu            sync.Mutex
	out           io.Writer
	width         func() int      // 终端宽探测(测试注入假实现)
	vis           int             // 可视行数预算(菜单/子框窗口高度,#33);0=未探测
	statusText    string          // 状态行快照(#33):主 goroutine 算好文本存这,读 goroutine 只读(闭包直读 statusbar.State 有数据竞争)
	hint          string          // 一次性提示(#41):两段式 Ctrl-C 的「再按退出」,随框重画,超时清空
	statusSnap    statusbar.State // 渲染 statusText 时的状态快照(effort 动效 ticker 复算用,#33)
	snapW         int
	th            theme.Theme
	height        int
	active        bool
	prevUp        int  // cursor rest rows above last row (redraw pre-move math)
	menuSel       int  // slash menu selection (#33)
	menuClosed    bool // menu collapsed by Esc (#33)
	pickerOpen    bool
	pickerSel     int
	pickerItems   []string           // 候选行(展示用)
	pickerVals    []string           // 与候选行同序的取值
	pickerPreview func(int) []string // #52:/resume 选中项 3 行预览回调
	pickerPrefix  string             // 选中后拼命令的前缀(/theme | /resume )
	gaugeOpen     bool               // effort 横版数轴(#33)
	gaugeSel      int
	gaugeItems    []string
	gaugePrefix   string
	// alt-screen 固定布局(用户 2026-11-19 选 C):非 nil 时输入框绝对定位在
	// 底部保留区,输出走滚动区;nil = 老 line-mode 相对光标序列。
	alt        *altLayout
	topRow     int         // alt 模式下框顶的绝对行号(1 基)
	drawnTop   int         // 最近一次实际画到的最顶行(#65):收起时据此清理/还原正文
	trans      *transcript // 下一段输出该落的行(alt 模式)
	bannerIDs  []blockID   // #65 欢迎字标块;首问提交后收起
	keyHints   bool        // #71:[ui].show_key_hints;只在 alt(带框布局)下生效
	bodyBottom int         // 当前实际下发的滚动区下边界(#65 控件占正文时收缩)
	frame      *screen     // 单一输出管线的帧同步(#37);回看整屏重绘时加帧
	draftOn    bool        // 底部是否已有预打字草稿行(#38)
	busy       bool        // agent 忙(#42):原驱动框底键位行切打断键;键位行已移除,字段保留供状态查询
	queueOn    bool        // 底部是否已有队列预览行(#44C)

	queueItems []string // 队列预览快照(随框重画,框常驻后不被整区清行抹掉)
	queueSel   int

	// #44A @ 文件补全:files 是启动扫好的沙箱文件索引(逐键只做内存 fuzzy)。
	files []string
	atSel int

	// v3 输入编辑器:最近一次渲染的缓冲/光标(权限模态关闭后恢复输入框)。
	lastBuffer string
	lastCursor int

	// v3 Ctrl-R 搜索展示态。
	searchOpen  bool
	searchQuery string
	searchFound bool

	// v3 权限模态:打开时不改 active(agent 干活时框本来就不在),关闭后
	// 按 permWasActive 决定是否恢复输入框。
	permOpen      bool
	permSel       int
	permReq       permission.Request
	permReason    string
	permWasActive bool
	// permScope / permInDefault:「总是允许」的生效范围与「当前是 default 档」
	// (#65),模态的选项与键位提示据此措辞;开模态/换档时刷新。
	permScope     permission.GrantScope
	permInDefault bool
	// permText:挂起的问询此刻以文本三段式示人(没有固定布局,或模态开着时
	// 布局没了)。permOpen 只表示「问询挂着」,不表示模态在屏上(#65)。
	permText bool
}

func newInputBox(out io.Writer, width func() int) *inputBox {
	return &inputBox{out: out, width: width}
}

// DrawPrompt 主 goroutine 专用:等待输入态的入场画(刷新主题快照)。
// cursor 缺省 = 缓冲末尾(旧测试/旧调用零改动)。
func (b *inputBox) DrawPrompt(th theme.Theme, buffer string, cursor ...int) {
	cur := len([]rune(buffer))
	if len(cursor) > 0 {
		cur = cursor[0]
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.th = th
	b.draw(buffer, cur) // 首落位的贴底/换行由 draw 内处理(shift+tab 回环是纯重画)
	b.active = true
}

// Redraw 读循环专用:逐键重画(用快照主题)。
func (b *inputBox) Redraw(buffer string, cursor ...int) {
	cur := len([]rune(buffer))
	if len(cursor) > 0 {
		cur = cursor[0]
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active || b.permOpen {
		return
	}
	b.draw(buffer, cur)
}

// KeepBox 提交但框留在屏上(用户 2026-11-24 定:agent 干活期间保留输入框,
// 可预打字;与 Claude Code 同形态)。alt-screen 下回显进 transcript、框原地
// 清空重画;line-mode 保持旧语义(Collapse)——行模式没有固定底栏,框跟光标走,
// 留着会被输出推走。
func (b *inputBox) KeepBox(text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active {
		return
	}
	if b.alt == nil {
		b.collapseLocked(text)
		return
	}
	b.searchOpen = false
	rows := b.echoRows(text)
	// 回看中(offset>0)不 seek 进滚动区:随后 gap / writeLines 只记账不写屏,
	// 框也不重画(光标不在框里,Live 会按重画路径恢复)。
	if b.trans.offset > 0 {
		b.trans.writeLines(rows)
		b.menuSel, b.menuClosed, b.atSel = 0, false, 0
		b.pickerOpen, b.gaugeOpen = false, false
		return
	}
	var sb strings.Builder
	sb.WriteString(b.clearFooter())
	sb.WriteString(b.trans.seek())
	fmt.Fprint(b.out, sb.String())
	b.restoreBodyLocked() // 提交前若有菜单/队列盖住正文,先逐行还原
	if b.th.Name != "plain" {
		b.trans.gap()
	}
	b.trans.writeLines(rows)
	// 框留场:关闭层、清草稿/队列行,用空缓冲重画(active 保持 true)
	b.menuSel, b.menuClosed, b.atSel = 0, false, 0
	b.pickerOpen, b.gaugeOpen = false, false
	b.draw("", 0)
}

// echoRows 提交回显的行(Collapse / KeepBox 共用):提示符字形 + 换行缩进 + chip 样式 + 反色条。
func (b *inputBox) echoRows(text string) []string {
	prompt := displayPrompt(b.th)
	indent := strings.Repeat(" ", uniseg.StringWidth(prompt))
	glyph := prompt
	if b.th.Name != "plain" { // 提交回显的行首字形跟框内同色;plain 保持无 SGR
		glyph = fgStyle(b.th.Colors.Accent).Render(prompt)
	}
	var rows []string
	for i, ln := range strings.Split(text, "\n") {
		ln = styleChipLabels(ln, b.th) // #40:提交回显里的 chip 同样 faint
		if i == 0 {
			rows = append(rows, glyph+ln)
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
	return rows
}

// Collapse 提交:框收成回显文本行,活动态复位。
func (b *inputBox) Collapse(text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active {
		return
	}
	b.collapseLocked(text)
}

// collapseLocked 是 Collapse 的持锁本体(KeepBox 的 line-mode 分支也走它)。调用方持锁。
func (b *inputBox) collapseLocked(text string) {
	b.searchOpen = false
	rows := b.echoRows(text)
	if b.alt != nil {
		if b.trans.offset > 0 { // 回看中:只记账回显,不 seek 进滚动区写屏
			b.trans.writeLines(rows)
			b.height, b.active = 0, false
			return
		}
		var sb strings.Builder
		sb.WriteString(b.clearFooter())
		// 回显打在 transcript 当前行(从 header 下方起),不是区底——
		// 否则历史不满屏时输出被推到屏幕中段,留出一大片空白。
		sb.WriteString(b.trans.seek())
		fmt.Fprint(b.out, sb.String())
		b.restoreBodyLocked()     // 临时控件盖住的正文先还原,再落回显
		if b.th.Name != "plain" { // 回合分块:新提问前留一个空行(plain 字节不变)
			b.trans.gap()
		}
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
		// 回看中(offset>0)不写屏;实时态归位并还原被盖住的正文(#65)。
		if b.trans.offset == 0 {
			var sb strings.Builder
			sb.WriteString(b.clearFooter())
			sb.WriteString(b.trans.seek()) // 光标回到 transcript 当前行,不推进
			fmt.Fprint(b.out, sb.String())
			b.restoreBodyLocked() // 子框收起后还原它盖住的正文
		}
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
		b.restoreBodyLocked()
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

// InAlt 报告框是否在固定布局(alt-screen)下:决定提交后收框还是留框。
func (b *inputBox) InAlt() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.alt != nil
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

func (b *inputBox) draw(buffer string, cursor int) {
	w := b.termWidth()
	// 全宽自适应(#33 反馈:全屏没变化)——去掉 100 列封顶,框随终端宽走;
	// 仍留 1 列余量防 pending-wrap 漂移(实机教训)。
	usable := w - 1
	if usable < 40 {
		usable = 40
	}
	menuVis := b.vis - 5 // 顶底边+内容行的固定预算(键位行已移除,2026-11-23),余量给菜单/子框
	if menuVis < 5 {
		menuVis = 5 // 菜单/子框至少 5 行(用户 2026-11-19 要求)
	}
	in := boxInput{
		buffer:  buffer,
		cursor:  cursor,
		menu:    b.menuStateOf(buffer),
		menuVis: menuVis,
		picker:  b.pickerStateOf(),
		gauge:   b.gaugeStateOf(),
		search:  searchState{open: b.searchOpen, query: b.searchQuery, found: b.searchFound},
		atMenu:  b.atStateOfLocked(buffer, cursor),
		// alt-screen 下终端光标已藏(?25l),由渲染层自画;line-mode 不画。
		drawCursor: b.alt != nil,
		hints:      b.borderHints(),
	}
	view := renderBox(b.th, usable, in)
	// alt-screen:底部保留区只有 9 行。内容(软换行/多行)超预算时围绕
	// 光标开窗,先把框压进保留区;线模式不限高(终端自然滚)。
	if b.alt != nil {
		view, in.menuVis = b.fitAlt(usable, in)
	}
	rows := view.rows
	if b.statusText != "" { // 状态行钉在框底边之下(随框起落,#33 反馈)
		rows = append(rows, b.statusText)
	}
	if b.hint != "" { // 一次性提示(#41):状态行之下,超时消失
		rows = append(rows, b.hintRow())
	}
	b.lastBuffer, b.lastCursor = buffer, cursor
	if b.alt != nil {
		b.drawAlt(rows, view.curRow, view.curCol)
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
	// 从最后一行(底边/状态行)上移到光标所在内容行;菜单/子框/状态行
	// 都在内容行下方,统一由 curRow 折算。
	up := len(rows) - 2 - view.curRow
	if up < 1 {
		up = 1
	}
	fmt.Fprint(b.out, redrawSeq(rows, b.height, b.prevUp, 2+view.curCol, up))
	b.height = len(rows)
	b.prevUp = up
}

// Scroll 在固定布局里回看 transcript(delta<0 上翻 / >0 下翻),随后重绘
// 滚动区与输入框。任何打字都会调 Live() 回到底部。
func (b *inputBox) Scroll(delta int, buffer string, cursor int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil || b.trans == nil || !b.active {
		return
	}
	b.trans.scrollBy(delta)
	b.paintScrollLocked(buffer, cursor)
}

// ScrollLines 是 Scroll 的按行版本(鼠标滚轮:1 格 = 3 行),上翻夹顶、
// 下翻夹底由 transcript 负责。
func (b *inputBox) ScrollLines(lines int, buffer string, cursor int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil || b.trans == nil || !b.active {
		return
	}
	b.trans.scrollLines(lines)
	b.paintScrollLocked(buffer, cursor)
}

// Live 回到实时位置(有新输出/用户打字时),重绘回最新。
func (b *inputBox) Live(buffer string, cursor int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil || b.trans == nil || !b.active || b.trans.offset == 0 {
		return
	}
	b.trans.live()
	b.paintScrollLocked(buffer, cursor)
}

// paintScrollLocked 重绘滚动区(transcript 视图)+ 底部输入框。调用方持锁。
func (b *inputBox) paintScrollLocked(buffer string, cursor int) {
	if b.frame != nil {
		b.frame.BeginFrame()
		defer b.frame.EndFrame()
	}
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
	in := boxInput{
		buffer:     buffer,
		cursor:     cursor,
		menu:       b.menuStateOf(buffer),
		menuVis:    menuVis,
		picker:     b.pickerStateOf(),
		gauge:      b.gaugeStateOf(),
		search:     searchState{open: b.searchOpen, query: b.searchQuery, found: b.searchFound},
		atMenu:     b.atStateOfLocked(buffer, cursor),
		drawCursor: true, // 只在 alt 下调用
		hints:      b.borderHints(),
	}
	view := renderBox(b.th, usable, in)
	if b.alt != nil {
		view, in.menuVis = b.fitAlt(usable, in)
	}
	rows := view.rows
	if b.statusText != "" {
		rows = append(rows, b.statusText)
	}
	if b.hint != "" {
		rows = append(rows, b.hintRow())
	}
	b.lastBuffer, b.lastCursor = buffer, cursor
	b.drawAlt(rows, view.curRow, view.curCol)
}

// clearFooter 清空整个底部保留区(框 + 状态行):重绘、收框、退出都用它,
// 防止菜单从 5 行缩到 1 行时残留旧行。#65:紧凑底栏只有 4 行,但临时扩展
// 曾盖住正文尾部,那些行也一并清掉(随后由 transcript 重画还原)。
func (b *inputBox) clearFooter() string {
	var sb strings.Builder
	from := b.alt.bodyBottom() + 1
	if b.drawnTop > 0 && b.drawnTop < from {
		from = b.drawnTop
	}
	for r := from; r <= b.alt.height; r++ {
		sb.WriteString(clearRow(r))
	}
	return sb.String()
}

// drawAlt 固定布局的画框:逐行绝对定位到底部保留区,不依赖 prevH 相对位移。
// rows = 框本体 + 状态/提示;队列预览插在框之后作为独立一行(#65),绝不
// 占用输入编辑行。绘制顺序:先还原被上一个控件盖住的正文,再只清本次要画
// 的行,最后画框并把光标放回打字点——避免清行把刚还原的正文又抹掉。
func (b *inputBox) drawAlt(rows []string, curRow, curCol int) {
	// 队列与框一起排版:顶行随队列出现上移一行,编辑行始终在 top+1。
	if b.queueOn && len(b.queueItems) > 0 {
		at := len(rows) - b.statusHintRows()
		if at < 0 {
			at = 0
		}
		rows = append(rows, "")
		copy(rows[at+1:], rows[at:])
		rows[at] = b.queueText()
	}
	top := b.alt.height - len(rows) + 1 // 底对齐:末行贴终端底边
	// 长稿/菜单/模态临时向上扩展盖住正文尾部,但绝不盖住顶栏身份行。
	if min := b.alt.regionTop() + 1; top < min {
		top = min
	}
	// 超预算兜底:截中间行、保住尾部状态/提示/队列(与 fd62ecd 同口径)。
	if excess := top + len(rows) - 1 - b.alt.height; excess > 0 {
		keep := b.footerExtra()
		cut := len(rows) - keep - excess
		if cut < 0 {
			cut = 0
		}
		rows = append(rows[:cut], rows[len(rows)-keep:]...)
		if curRow >= len(rows)-1 {
			curRow = len(rows) - 2
		}
		if curRow < 0 {
			curRow = 0
		}
	}
	// 控件顶行落进正文区(队列行/多行草稿/菜单/模态)时把滚动区收缩到
	// 顶行之上,并让 transcript 按新底边重折——这样流式追加、repaint、
	// 回看都碰不到控件行(#65)。控件收回紧凑态时恢复原底边。
	if b.trans != nil && b.alt != nil {
		desired := b.alt.bodyBottom()
		if top <= desired {
			desired = top - 1
		}
		if desired < b.alt.regionTop() {
			desired = b.alt.regionTop()
		}
		if b.bodyBottom != desired {
			oldBottom := b.bodyBottom
			fmt.Fprintf(b.out, "\x1b[%d;%dr", b.alt.regionTop(), desired)
			b.trans.reflow(b.termWidth(), b.alt.regionTop(), desired)
			b.bodyBottom = desired
			// 底边变小后第一帧就按新视图重排正文,不等下一次流式折行自愈:
			// 否则账本末行仍画在旧位置、被随后写入的控件行覆盖(#65 N1)。
			// 只在收缩时重画;恢复紧凑态由下面的 restoreBodyLocked 复原。
			if oldBottom > desired {
				b.trans.repaint(b.termWidth())
			}
		}
	}
	// 先还原正文:窗口从扩展态收起(顶行号变大)时,被盖住的行按账本重画。
	// 必须在下面的清行之前做,否则缓冲里的 clearRow 会把刚恢复的正文清空。
	if b.drawnTop > 0 && b.drawnTop < top {
		b.restoreBodyLocked()
	}
	// 清底栏(紧凑态 = bodyBottom 之下所有行);正文区永远不由这里清理。
	// 旧几何/临时扩展时框可能从底栏更上方起,从底栏顶行清起才能抹掉
	// 上次菜单留下的行,同时不会碰到刚还原的正文。
	var sb strings.Builder
	for r := b.alt.bodyBottom() + 1; r <= b.alt.height; r++ {
		sb.WriteString(clearRow(r))
	}
	for i, r := range rows {
		sb.WriteString(at(top+i, 1))
		sb.WriteString(r)
	}
	// rows[0] 是顶边;内容从 top+1 起,光标列 = 左边框 1 + 内边距 1 + 行内列。
	sb.WriteString(at(top+1+curRow, 3+curCol))
	fmt.Fprint(b.out, sb.String())
	b.height, b.topRow, b.drawnTop = len(rows), top, top
}

// menuWindow 滚动窗口(菜单与子框共用,#33):选中行尽量居中,按总数与
// 可视行数夹取,返回 [start, end)。
func menuWindow(sel, total, vis int) (int, int) {
	if vis <= 0 {
		// 2026-11-25:0 行 = 真不渲染(fitAlt 把菜单压到底)。以前兜底成 3,
		// 菜单压不掉,总高出预算,drawAlt 只好从尾部截掉状态行/提示行。
		return 0, 0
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

// menuState 菜单状态:传给 renderBoxRows。
type menuState struct {
	sel    int
	closed bool
}

// atMenuState @ 文件补全菜单(#44A):与 slash 菜单共用 ↑↓/Tab/Enter/Esc。
type atMenuState struct {
	open  bool
	sel   int
	items []string // 相对路径(不含 @)
}

// MenuOpen 报告缓冲处于斜杠菜单或 @ 补全菜单上下文(#44A)。
func (b *inputBox) MenuOpen(buffer string, cursor ...int) bool {
	cur := len([]rune(buffer))
	if len(cursor) > 0 {
		cur = cursor[0]
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(slashMenuEntries(buffer)) > 0 || b.atStateOfLocked(buffer, cur).open
}

// MenuClosed 报告菜单是否被 Esc 收起:收起后 ↑↓/Esc 不应再操作隐藏菜单,
// 要让位给历史导航与「Esc 清草稿」。
func (b *inputBox) MenuClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.menuClosed
}

// MoveSel 移动菜单选中(↑↓),按过滤结果夹取(#44A:@ 菜单优先)。
func (b *inputBox) MoveSel(buffer string, d int, cursor ...int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := len([]rune(buffer))
	if len(cursor) > 0 {
		cur = cursor[0]
	}
	if at := b.atStateOfLocked(buffer, cur); at.open {
		b.atSel = ((at.sel+d)%len(at.items) + len(at.items)) % len(at.items)
		return
	}
	entries := slashMenuEntries(buffer)
	if len(entries) == 0 {
		b.menuSel = 0
		return
	}
	b.menuSel = ((b.menuSel+d)%len(entries) + len(entries)) % len(entries) // 回绕(#33 反馈:首尾相接)
}

// TakeSelected 取选中项并复位(#44A:@ 菜单返回补全后的 "@path ")。
func (b *inputBox) TakeSelected(buffer string, cursor ...int) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := len([]rune(buffer))
	if len(cursor) > 0 {
		cur = cursor[0]
	}
	if at := b.atStateOfLocked(buffer, cur); at.open && !b.menuClosed {
		v := "@" + at.items[at.sel] + " "
		b.atSel = 0
		return v, true
	}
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
	b.atSel = 0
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
func (b *inputBox) SetStatusSnapshot(s statusbar.State, w int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.statusSnap, b.snapW = s, w
}

// StatusSnapshot 读回快照与宽(ticker 用)。
func (b *inputBox) StatusSnapshot() (statusbar.State, int) {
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

// statusHintRows 是框下方状态/提示占用的行数(随框起落)。
// 本地 main 的 footerExtra 即此函数;新 footerExtra 在其上叠加队列行。
func (b *inputBox) statusHintRows() int {
	n := 0
	if b.statusText != "" {
		n++
	}
	if b.hint != "" {
		n++
	}
	return n
}

// footerExtra 是底栏里除输入框本体外的行数(#65):状态、提示、队列预览各占
// 一行。队列与状态/提示一样插在框之后,绝不占用单行输入的编辑行。
func (b *inputBox) footerExtra() int {
	n := b.statusHintRows()
	if b.queueOn && len(b.queueItems) > 0 {
		n++
	}
	return n
}

// restoreBodyLocked 把临时控件(菜单/模态/队列)盖住的正文按账本还原(#65)。
// 只在控件顶行落进正文区时重画;回看中 repaint 保留 offset。
func (b *inputBox) restoreBodyLocked() {
	if b.alt == nil || b.trans == nil || b.drawnTop <= 0 || b.drawnTop > b.alt.bodyBottom() {
		return
	}
	b.trans.repaint(b.termWidth())
}

// SetFiles #44A:注入沙箱文件索引(启动扫一次,逐键 fuzzy 不碰磁盘)。
func (b *inputBox) CycleSel(buffer string, cursor ...int) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := len([]rune(buffer))
	if len(cursor) > 0 {
		cur = cursor[0]
	}
	if at := b.atStateOfLocked(buffer, cur); at.open {
		b.atSel = (at.sel + 1) % len(at.items)
		return "@" + at.items[b.atSel] + " ", true
	}
	entries := slashMenuEntries(buffer)
	if len(entries) == 0 {
		return "", false
	}
	b.menuSel = (b.menuSel + 1) % len(entries) // 回绕(#33 反馈:Tab 首尾相接)
	return entries[b.menuSel].Name, true
}

// OpenGauge 打开横版数轴(#33 /effort):items 即档位序列,⏎ 取 prefix+item。
func (b *inputBox) SetSearch(open bool, query string, found bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.searchOpen, b.searchQuery, b.searchFound = open, query, found
}

// OpenPermission 在底部保留区弹出权限模态(v3)。agent 干活时框本来
// 不在场;子代理在主输入态问询时先记下 active,关闭后恢复。
// 返回是否真的画成了模态(false = 无 alt-screen,调用方退回文本提示)。

// fitAlt 把框压进 alt 底部保留区(2026-11-25 Ghostty 实测:菜单 + 状态行
// + 提示挤爆 9 行,多出的行写到屏底之外把 footer 卷出屏幕)。
// 预算 = 保留区行数 - 状态行/提示行。菜单可视行数没有硬下限:屏越矮
// 菜单越短,但框永远不出屏。先用满菜单预算渲染,内容仍超时再围绕
// 光标开窗;两者都放不下时优先保内容行,菜单让位。
func (b *inputBox) fitAlt(usable int, in boxInput) (boxView, int) {
	budget := b.alt.height - b.alt.regionBottom() - b.footerExtra()
	if budget < 3 {
		budget = 3 // 顶边+底边+1 行内容,最矮的合法框
	}
	menuVis := in.menuVis
	in.maxContent = 0
	v := renderBox(b.th, usable, in)
	// 菜单/子框占的行随 menuVis 线性变化:先把它压到预算内。
	if n := len(v.rows); n > budget && menuVis > 0 && n > v.contentRows+2 {
		menuVis -= n - budget
		if menuVis < 0 {
			menuVis = 0
		}
		in.menuVis = menuVis
		v = renderBox(b.th, usable, in)
	}
	// 内容(软换行/多行)超预算:围绕光标开窗。
	if max := budget - (len(v.rows) - v.contentRows); v.totalContent > max {
		in.maxContent = max
		v = renderBox(b.th, usable, in)
	}
	return v, in.menuVis
}

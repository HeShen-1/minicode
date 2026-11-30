// transcript_viewer.go — Ctrl-O 全场 transcript 查看器(#43,#34/#37 之上)。
//
// alt-screen 下终端原生 scrollback 与 Cmd+F 都不可用。这个查看器把 transcript
// 的全部逻辑块铺成可滚动视图:工具块默认收起、Enter/Space 展开,`/` 搜索
// (命中导航见 transcript_search.go),选中 write/edit 块时 `d` 看全屏 diff,
// `[` 退出 alt-screen 把剥 SGR 的全文灌回原生 scrollback,`v` 导出到临时 md
// 交给 $EDITOR。进出全屏走 screen.BeginFullscreen/EndFullscreen(#37 同一出口)。
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// transcriptRow 查看器里的一行:text 保留原始 SGR(#69:主题色、diff 色与语法色
// 和实时画面一致),已经是按查看器宽度折好的物理行;block 指明它属于哪个逻辑块
// (Enter/Space 展开时按块找明细)。搜索、`[` 灌回与 `v` 导出一律用 tui.Strip(text)。
type transcriptRow struct {
	text  string
	block blockID
}

// buildTranscriptRows 把 transcript 的逻辑块铺成查看器行(#43):工具块默认
// 收起成一行(▸),展开后插入明细;每一行都折到查看器宽度以内(#69:折行
// SGR 感知,见 transcript_viewer_color.go)。SGR 原样保留。
func buildTranscriptRows(trans *transcript, tools []toolBlockInfo, expanded map[blockID]bool, width int) []transcriptRow {
	if width < 20 {
		width = 20
	}
	details := make(map[blockID][]string, len(tools))
	for _, t := range tools {
		details[t.ID] = t.Details
	}
	trans.mu.Lock()
	blocks := make([]*tblock, len(trans.blocks))
	copy(blocks, trans.blocks)
	trans.mu.Unlock()

	var rows []transcriptRow
	for _, b := range blocks {
		if d, ok := details[b.id]; ok {
			// 行内已经带着主题的展开箭头(task 标题还有前导 ▸);查看器自己
			// 用左侧标记表达同一件事,先剥掉旧标记,避免「▸ … ▸」双箭头。
			text := stripToolMark(b.raw)
			if len(d) == 0 {
				// 没有明细的工具块按普通行显示,不能留着旧箭头假装可展开。
				rows = append(rows, wrapViewerRows(text, "", b.id, width)...)
				continue
			}
			mark := "▸"
			if expanded[b.id] {
				mark = "▾"
			}
			rows = append(rows, wrapViewerRows(mark+" "+text, "", b.id, width)...)
			if expanded[b.id] {
				// 明细沿用 live 画面的四格缩进;缩进放在 SGR 之前,不占行色。
				for _, line := range d {
					rows = append(rows, wrapViewerRows(line, "    ", b.id, width-4)...)
				}
			}
			continue
		}
		for _, ln := range wrapDisplay(b.raw, width) {
			rows = append(rows, transcriptRow{ln, b.id})
		}
	}
	return rows
}

// transcriptViewState 查看器的交互态(纯数据,事件循环改它,渲染函数只读)。
// 搜索相关的字段与方法见 transcript_search.go。
type transcriptViewState struct {
	rows      []transcriptRow
	offset    int
	query     string
	hits      []int     // 当前命中在 rows 里的下标,随 rows 一起重建
	hitIdx    int       // 当前命中在 hits 里的下标
	anchor    hitAnchor // 当前命中的身份:命中清空后仍保留,重新展开时回到同一条
	searching bool
	expanded  map[blockID]bool
	cursor    blockID         // 当前选中的块(Enter/Space 展开)
	tools     []toolBlockInfo // 打开时的工具快照:渲染上下文提示用
}

// diffActionHint 给选中的 write/edit 块一句上下文提示:有可信快照时返回
// 可按的键(d)与说明;只有明细/预览时如实说明缺什么(key 为空),避免用户
// 按 d 没反应却不知道为什么。
func diffActionHint(st *transcriptViewState) (key, text string) {
	for _, t := range st.tools {
		if t.ID != st.cursor {
			continue
		}
		if t.Name != "write_file" && t.Name != "edit_file" {
			return "", ""
		}
		if t.DiffAvailable {
			return "d", "全屏 diff"
		}
		return "", t.DiffNote
	}
	return "", ""
}

const (
	// viewerChromeRows 是 [ 键警示行与底部图例合计的行数预算。图例有 100 列
	// 宽,80 列终端里会折成两行;折行多占的那一行从警示行里出,正文行数与
	// 图例不折行时持平。
	viewerChromeRows = 2
	// viewerMinBodyRows 是取舍顶部可选行时给正文保底的最少行数。
	viewerMinBodyRows = 3
)

// wrappedRows 一行文本在终端里实际占的物理行数:超过屏宽由终端自动折行。
func wrappedRows(text string, width int) int {
	if w := uniseg.StringWidth(tui.Strip(text)); w > 0 && width > 0 {
		return (w-1)/width + 1
	}
	return 1
}

// renderTranscriptView 渲染一屏:可选搜索行/上下文提示/警示行 + 内容窗口
// + 底部键位行。帧的物理高度恒等于 height:以前按「键位一行」算正文,图例
// 折行后整帧多出一行,靠终端滚动把首行挤出屏幕——那正是 [ 键的警示行;
// 而 alt 布局设了滚动区之后,超出的行不再被滚走,直接叠成残帧。
func renderTranscriptView(st *transcriptViewState, width, height int, th theme.Theme, tip string) string {
	if width < 20 {
		width = 20
	}
	if height < 6 {
		height = 6
	}
	dim := lipgloss.NewStyle()
	if th.Colors.Dim != "" {
		dim = dim.Foreground(lipgloss.Color(th.Colors.Dim))
	} else if th.FaintAttr {
		dim = dim.Faint(true)
	}
	cap := keycapStyle(th)

	searchLine := ""
	if st.searching || st.query != "" {
		counter := ""
		if len(st.hits) > 0 {
			counter = fmt.Sprintf("  (%d/%d)", st.hitIdx+1, len(st.hits))
		} else if st.query != "" {
			counter = "  (无匹配)"
		}
		text := st.query + counter
		if uniseg.StringWidth(text)+3 > width {
			// 查询词比一行还长:计数挪到前面,不被截断吃掉(命中数比长词尾更要紧)。
			text = strings.TrimSpace(counter) + " " + st.query
		}
		searchLine = cap.Render("/ ") + dim.Render(text)
	}
	legend := cap.Render("↑↓/PgUp/PgDn/Home/End") + dim.Render(" 滚动 · ") +
		cap.Render("Enter/Space") + dim.Render(" 展开 · ") +
		cap.Render("/ n/N") + dim.Render(" 搜索 · ") +
		cap.Render("[") + dim.Render(" 灌回 scrollback · ") +
		cap.Render("v") + dim.Render(" 编辑 · ") +
		cap.Render("q/Esc") + dim.Render(" 退出")
	legendRows := wrappedRows(legend, width)

	// 顶部可选行按重要性取舍,至少给正文留 viewerMinBodyRows 行:搜索行(用户
	// 正在输入的查询词)必留;diff 上下文提示次之——选中 write/edit 块时才出,
	// 无完整快照时是可识别的降级说明,放这里而不是加长底部图例,80 列下图例
	// 已经贴边;[ 键警示行最次要,图例折行多占一行时让出自己那一行。
	var ctx []string
	if key, text := diffActionHint(st); text != "" {
		hint := dim.Render("  " + text)
		if key != "" {
			hint = dim.Render("  ") + cap.Render(key) + dim.Render(" "+text) // 键位与图例同色
		}
		ctx = append(ctx, hint)
	}
	if tip != "" && legendRows < viewerChromeRows {
		ctx = append(ctx, dim.Render("  "+tip))
	}
	for len(ctx) > height-legendRows-viewerMinBodyRows && len(ctx) > 0 {
		ctx = ctx[:len(ctx)-1]
	}
	var top []string
	if len(ctx) == 2 {
		top = append(top, ctx[1])
	}
	if searchLine != "" {
		top = append(top, searchLine)
	}
	if len(ctx) > 0 {
		top = append(top, ctx[0])
	}
	for i := range top { // 顶部行各占一屏宽:超宽截断,不靠终端折行
		top[i] = tui.FitHeadANSI(top[i], width)
	}

	vis := height - len(top) - legendRows
	if vis < 1 {
		vis = 1
	}
	max := len(st.rows) - vis
	if max < 0 {
		max = 0
	}
	if st.offset < 0 {
		st.offset = 0
	}
	if st.offset > max {
		st.offset = max
	}
	lines := append([]string{}, top...)
	end := st.offset + vis
	if end > len(st.rows) {
		end = len(st.rows)
	}
	cursorRow := rowOfBlock(st.rows, st.cursor)
	hitRow := -1
	if len(st.hits) > 0 {
		idx := st.hitIdx
		if idx < 0 || idx >= len(st.hits) {
			idx = 0
		}
		if st.hits[idx] >= 0 && st.hits[idx] < len(st.rows) {
			hitRow = st.hits[idx]
		}
	}
	for i := st.offset; i < end; i++ {
		r := st.rows[i]
		selected := i == cursorRow && r.block == st.cursor
		text := r.text
		if !selected {
			// 选中行整行反色;若先叠搜索高亮,内层 SGR 复位会截断反色,
			// 所以选中行不再叠命中色,反色本身就是焦点提示。
			text = highlightMatch(text, st.query, th)
		}
		if hitRow == i &&
			!strings.HasPrefix(r.text, "▸ ") && !strings.HasPrefix(r.text, "▾ ") {
			text = "▸ " + text // 工具行已有展开箭头,搜索命中不再叠一个
		}
		if selected {
			// 选中块的第一行反色(Selection 令牌优先,plain 退反色):
			// 键盘浏览时用户要能一眼看出 Enter/Space 会作用在哪一块。
			// #69:手工叠反色,行自己的颜色留在反色之下,行尾复位。
			text = markRowSelected(text, th)
		}
		lines = append(lines, tui.FitHeadANSI(text, width))
	}
	for len(lines) < height-legendRows { // 补空行到图例之上:图例自己占的行数已算进 vis
		lines = append(lines, "")
	}
	lines = append(lines, legend)
	return strings.Join(lines, "\n")
}

// scrollbackDumpSeq 把剥 SGR 的全文灌回原生 scrollback(#43)。
// 前提:调用方已经 ExitAlt 写出 ?1049l —— 内容必须打印在回主屏之后,
// 才会落进原生缓冲区并滚进 scrollback;若还留在 alt-screen 就打印,
// 内容进 alt 缓冲,?1049l 切回主屏时整体作废(顺序就是语义)。
// 这里只补滚动区复位(清掉 REPL 时代的 DECSTBM)+ 全文。
func scrollbackDumpSeq(rows []transcriptRow) string {
	var b strings.Builder
	b.WriteString("\x1b[r")
	for _, r := range rows {
		b.WriteString(tui.Strip(r.text)) // #69:行带色,灌回主屏的只要文本
		b.WriteByte('\n')
	}
	return b.String()
}

// transcriptMarkdown 查看器内容的只读 md 导出(v):纯文本,不回灌。
func transcriptMarkdown(rows []transcriptRow) string {
	var b strings.Builder
	b.WriteString("# minicode transcript\n\n")
	for _, r := range rows {
		b.WriteString(tui.Strip(r.text)) // #69:导出是纯文本 md
		b.WriteByte('\n')
	}
	return b.String()
}

// openTranscriptEditor 写临时 md 并 spawn $EDITOR(#43);缺 $EDITOR 时只打印路径。
// 返回临时文件路径(供测试/提示)。
func openTranscriptEditor(rows []transcriptRow, s *screen, out string) string {
	f, err := os.CreateTemp(os.TempDir(), "minicode-transcript-*.md")
	if err != nil {
		fmt.Fprintf(s.writer(), "导出失败: %v\n", err)
		return ""
	}
	_, _ = f.WriteString(transcriptMarkdown(rows))
	_ = f.Close()
	ed := strings.TrimSpace(os.Getenv("EDITOR"))
	if ed == "" {
		fmt.Fprintf(s.writer(), "未设 $EDITOR,transcript 已导出到: %s\n", f.Name())
		return f.Name()
	}
	// 退出全屏让编辑器独占终端,退出后查看器由调用方重画。
	s.EndFullscreen()
	cmd := exec.Command(ed, f.Name())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(s.writer(), "编辑器 %s 退出异常: %v(导出仍在 %s)\n", ed, err, f.Name())
	}
	s.BeginFullscreen()
	if out != "" {
		fmt.Fprint(s.writer(), out)
	}
	return f.Name()
}

// runTranscriptViewer 全场查看器主循环(#43):overlay 路由 + 全屏进出复用查看器机制。
// 主循环阻塞在这里期间终端改窗,通知由查看器自己接(linesource_resize.go):
// 不等按键就按新尺寸重画,退出时 REPL 再按当前尺寸重排(#65)。
func runTranscriptViewer(s *screen, src *lineSource, trans *transcript, tool *toolView) {
	events := src.BeginOverlay()
	resizes := src.ResizeEvents() // 非 TTY 为 nil:select 里永不就绪
	defer src.EndOverlay()
	s.BeginFullscreen()
	skipEnd := false // [ 路径自己收全屏(顺序敏感),跳过 defer 的重复收尾
	defer func() {
		if !skipEnd {
			s.EndFullscreen()
		}
	}()

	w, h := src.Width(), src.Height()
	// 工具明细是查看器打开时的快照:展开/搜索只改本地状态,不反复复制历史。
	toolBlocks := tool.ToolBlocks()
	st := &transcriptViewState{
		expanded: make(map[blockID]bool),
		cursor:   -1,
		tools:    toolBlocks,
	}
	rebuild := func() {
		rebuildTranscriptView(st, trans, toolBlocks, w-2)
	}
	// 终端尺寸和上次铺行时不一样就按新尺寸重铺(#65)。改窗通知可能是这里
	// 消费的,也可能是嵌套的 diff 消费的,或发生在 $EDITOR 期间——不管哪条路,
	// 出帧前都对齐一次:选中块、查询词、展开态和当前命中按块 ID 保留,视口
	// 锚在原顶部那一行所在的块。
	syncSize := func() {
		nw, nh := src.Width(), src.Height()
		if nw != w || nh != h {
			w, h = nw, nh
			reflowTranscriptView(st, trans, toolBlocks, w-2)
		}
	}
	rebuild()
	draw := func() {
		syncSize()
		s.BeginFrame()
		defer s.EndFrame()
		fmt.Fprint(s.writer(), viewerFrame(renderTranscriptView(st, w, h, statusTheme,
			"[ 键会把全文灌回终端 scrollback 并退出 alt-screen,之后以行模式继续]")))
	}
	draw()

	search := func(q string) { st.search(q) }
	jump := func(d int) { st.jumpHit(d) }
	toggle := func() {
		for _, t := range toolBlocks {
			if t.ID == st.cursor && len(t.Details) > 0 {
				st.expanded[st.cursor] = !st.expanded[st.cursor]
				rebuild()
				return
			}
		}
	}

	for {
		ev, ok := inputEvent{}, false
		select {
		case ev, ok = <-events:
			if !ok {
				return
			}
		case <-resizes:
			// 改窗(#65):不等按键就按当前终端尺寸重铺重画。
			draw()
			continue
		}
		if st.searching {
			switch ev.Kind {
			case evEcho:
				search(st.query + ev.Text)
				draw()
			case evErase:
				if st.query != "" {
					q := []rune(st.query) // rune 删除:按字节切会劈开中文搜索词(评审 P1)
					search(string(q[:len(q)-1]))
				}
				draw()
			case evLine: // ⏎ 采用搜索词,留在结果态
				st.searching = false
				draw()
			case evEsc, evCtrlC:
				st.searching = false
				search("")
				draw()
			}
			continue
		}
		switch ev.Kind {
		case evEsc, evEOF, evCtrlC, evLine:
			if ev.Kind == evLine && st.cursor >= 0 { // ⏎ 展开/收起选中块
				toggle()
				draw()
				continue
			}
			return
		case evEcho:
			switch ev.Text {
			case "q", "Q":
				return
			case " ": // 空格 = 展开/收起
				toggle()
				draw()
			case "d", "D": // #50:write/edit 块 → 全屏 diff 查看器
				for _, t := range toolBlocks {
					if t.ID == st.cursor && (t.Name == "write_file" || t.Name == "edit_file") {
						if !t.DiffAvailable {
							break // 只有明细/预览:上下文提示已说明降级
						}
						// 沿用本查看器的事件通道与全屏状态:再套一层 overlay /
						// fullscreen 会关掉这里的按键路由并复位 REPL 滚动区,
						// 返回后查看器只剩画面(#65 复核实测)。改窗通知同样
						// 接着往下传,diff 开着时缩窗也不用等按键。
						runDiffViewerLoop(s, src, events, resizes, t.OldText, t.NewText, t.Path)
						draw()
						break
					}
				}
			case "/":
				st.searching = true
				st.query = ""
				st.hits = nil
				draw()
			case "n":
				jump(1)
				draw()
			case "N":
				jump(-1)
				draw()
			case "[": // #43:退出 alt-screen,全文灌回原生 scrollback
				s.EndFullscreen() // 先收查看器全屏(回到 REPL alt、复位滚动区)
				s.ExitAlt()       // 再退出 alt-screen:?1049l 必须先于内容,
				// 否则内容打印进 alt 缓冲,切回主屏时整体作废(真机上
				// 「先打印再 ?1049l」恰恰什么都灌不进去)。
				fmt.Fprint(s.writer(), scrollbackDumpSeq(st.rows))
				skipEnd = true
				select {
				case src.scrollbacks <- struct{}{}:
				default:
				}
				return
			case "v": // #43:导出临时 md + $EDITOR
				src.SuspendReader() // 编辑器独占 stdin(评审 P1),退出后收回
				// 协议让位同 Ctrl-G(评审修复):编辑器自发关 paste,回来要重开。
				src.proto.Disable()
				syncSize() // $EDITOR 期间可能缩过窗
				openTranscriptEditor(st.rows, s, renderTranscriptView(st, w, h, statusTheme, ""))
				src.proto.Enable()
				src.ResumeReader()
				draw()
			}
		case evErase:
			if st.query != "" {
				q := []rune(st.query) // 同上:rune 删除,不劈中文
				search(string(q[:len(q)-1]))
				draw()
			}
		case evUp:
			st.cursor = prevBlock(st.rows, st.cursor)
			st.offset = rowOfBlock(st.rows, st.cursor)
			draw()
		case evDown:
			st.cursor = nextBlock(st.rows, st.cursor)
			st.offset = rowOfBlock(st.rows, st.cursor)
			draw()
		case evPageUp:
			st.offset -= max(1, h-4)
			if st.offset < 0 {
				st.offset = 0
			}
			draw()
		case evPageDown:
			st.offset += max(1, h-4)
			draw()
		case evWheel: // 滚轮:按格滚行,上翻不出顶(draw 内夹到底)
			st.offset += ev.Lines
			if st.offset < 0 {
				st.offset = 0
			}
			draw()
		case evHome:
			st.offset = 0
			draw()
		case evEnd:
			st.offset = len(st.rows)
			draw()
		}
	}
}

// prevBlock / nextBlock / rowOfBlock 在查看器行里按块移动选中(#43)。
func prevBlock(rows []transcriptRow, cur blockID) blockID {
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].block < cur || cur < 0 {
			return rows[i].block
		}
	}
	return cur
}

func nextBlock(rows []transcriptRow, cur blockID) blockID {
	for _, r := range rows {
		if r.block > cur {
			return r.block
		}
	}
	return cur
}

func rowOfBlock(rows []transcriptRow, id blockID) int {
	for i, r := range rows {
		if r.block == id {
			return i
		}
	}
	return 0
}

// hasBlock 报告选中块是否还在当前行表里(展开/搜索重建后可能已消失)。
func hasBlock(rows []transcriptRow, id blockID) bool {
	for _, r := range rows {
		if r.block == id {
			return true
		}
	}
	return false
}

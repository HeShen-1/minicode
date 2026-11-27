// transcript_viewer.go — Ctrl-O 全场 transcript 查看器(#43,#34/#37 之上)。
//
// alt-screen 下终端原生 scrollback 与 Cmd+F 都不可用。这个查看器把 transcript
// 的全部逻辑块铺成可滚动视图:工具块默认收起、Enter/Space 展开,`/` 搜索,
// `[` 退出 alt-screen 把剥 SGR 的全文灌回原生 scrollback,`v` 导出到临时 md
// 交给 $EDITOR。进出全屏走 screen.BeginFullscreen/EndFullscreen(#37 同一出口)。
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/theme"
)

// transcriptRow 查看器里的一行:文本已剥 SGR,block 指明它属于哪个逻辑块
// (Enter/Space 展开时按块找明细)。
type transcriptRow struct {
	text  string
	block blockID
}

// buildTranscriptRows 把 transcript 的逻辑块铺成查看器行(#43):工具块默认
// 收起成一行(▸),展开后插入明细;普通块按当前宽度折行。SGR 全部剥掉。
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
			text := stripToolMark(ansiStrip(b.raw))
			if len(d) == 0 {
				// 没有明细的工具块按普通行显示,不能留着旧箭头假装可展开。
				rows = append(rows, transcriptRow{text, b.id})
				continue
			}
			mark := "▸"
			if expanded[b.id] {
				mark = "▾"
			}
			rows = append(rows, transcriptRow{mark + " " + text, b.id})
			if expanded[b.id] {
				for _, line := range d {
					rows = append(rows, transcriptRow{"    " + ansiStrip(line), b.id})
				}
			}
			continue
		}
		for _, ln := range wrapDisplay(b.raw, width) {
			rows = append(rows, transcriptRow{ansiStrip(ln), b.id})
		}
	}
	return rows
}

// stripToolMark 去掉工具行自身的展开标记:行尾 ▸/▾ 与 task 标题的前导 ▸。
// 只对确实可展开的工具块调用,普通正文不会经过这里。
func stripToolMark(s string) string {
	s = strings.TrimRight(s, " ")
	s = strings.TrimSuffix(s, "▸")
	s = strings.TrimSuffix(s, "▾")
	s = strings.TrimRight(s, " ")
	s = strings.TrimPrefix(s, "▸ ")
	return s
}

// searchTranscriptRows 大小写不敏感子串匹配(中文可用):返回命中行下标。
func searchTranscriptRows(rows []transcriptRow, q string) []int {
	if q == "" {
		return nil
	}
	needle := strings.ToLower(q)
	var hits []int
	for i, r := range rows {
		if strings.Contains(strings.ToLower(r.text), needle) {
			hits = append(hits, i)
		}
	}
	return hits
}

// highlightMatch 把行内命中子串用 Accent 高亮(纯函数,rune 安全)。
func highlightMatch(text, q string, th theme.Theme) string {
	if q == "" {
		return text
	}
	lower := []rune(strings.ToLower(text))
	needle := []rune(strings.ToLower(q))
	if len(needle) == 0 {
		return text
	}
	st := lipgloss.NewStyle()
	if th.Colors.Accent != "" {
		st = st.Foreground(lipgloss.Color(th.Colors.Accent))
	} else {
		st = st.Reverse(true) // plain 无色:反色高亮
	}
	runes := []rune(text)
	var b strings.Builder
	i := 0
	for i+len(needle) <= len(lower) {
		j := 0
		for j < len(needle) && lower[i+j] == needle[j] {
			j++
		}
		if j == len(needle) {
			b.WriteString(st.Render(string(runes[i : i+len(needle)])))
			i += len(needle)
			continue
		}
		b.WriteRune(runes[i])
		i++
	}
	b.WriteString(string(runes[i:]))
	return b.String()
}

// transcriptViewState 查看器的交互态(纯数据,事件循环改它,渲染函数只读)。
type transcriptViewState struct {
	rows      []transcriptRow
	offset    int
	query     string
	hits      []int
	hitIdx    int
	searching bool
	expanded  map[blockID]bool
	cursor    blockID         // 当前选中的块(Enter/Space 展开)
	tools     []toolBlockInfo // 打开时的工具快照:渲染上下文提示用
}

// hitBlock 返回当前命中行所属块;索引失效时返回 -1。
func (st *transcriptViewState) hitBlock() blockID {
	if len(st.hits) == 0 {
		return -1
	}
	i := st.hitIdx
	if i < 0 || i >= len(st.hits) {
		i = 0
	}
	r := st.hits[i]
	if r < 0 || r >= len(st.rows) {
		return -1
	}
	return st.rows[r].block
}

// syncHits 用当前可见行重算命中(#65 复核):展开/收起会替换 st.rows,
// 旧行号必须立即作废,否则 n/N 会越界或把焦点放到错误的块。
// anchor 是重建前的命中块,尽量把当前命中留在同一块;找不到就回到
// 第一条命中;全部命中随折叠消失时清空,n/N 变成无操作。
func (st *transcriptViewState) syncHits(anchor blockID) {
	if st.query == "" {
		st.hits, st.hitIdx = nil, 0
		return
	}
	st.hits = searchTranscriptRows(st.rows, st.query)
	if len(st.hits) == 0 {
		st.hitIdx = 0
		return
	}
	st.hitIdx = 0
	if anchor >= 0 {
		for j, r := range st.hits {
			if st.rows[r].block == anchor {
				st.hitIdx = j
				break
			}
		}
	}
	st.offset = st.hits[st.hitIdx]
}

// jumpHit 在 n/N 间移动;越界/陈旧命中先重算,绝不直接索引 st.rows。
func (st *transcriptViewState) jumpHit(d int) bool {
	if len(st.hits) == 0 {
		return false
	}
	if st.hitIdx < 0 || st.hitIdx >= len(st.hits) || st.hits[st.hitIdx] >= len(st.rows) {
		st.syncHits(st.cursor)
		if len(st.hits) == 0 {
			return false
		}
	}
	st.hitIdx = (st.hitIdx + d + len(st.hits)) % len(st.hits)
	st.offset = st.hits[st.hitIdx]
	st.cursor = st.rows[st.hits[st.hitIdx]].block
	return true
}

// diffActionHint 给选中的 write/edit 块一句上下文提示:有可信快照时
// 说明 d 可用;只有明细/预览时如实说明缺什么,避免用户按 d 无反应。
func diffActionHint(st *transcriptViewState) string {
	for _, t := range st.tools {
		if t.ID != st.cursor {
			continue
		}
		if t.Name != "write_file" && t.Name != "edit_file" {
			return ""
		}
		if t.DiffAvailable {
			return "d 全屏 diff"
		}
		return t.DiffNote
	}
	return ""
}

// rebuildTranscriptView 按展开态重铺行,并把搜索命中/当前焦点同步到
// 新行表;展开/收起、初始铺行都走这一条路径。
func rebuildTranscriptView(st *transcriptViewState, trans *transcript, tools []toolBlockInfo, width int) {
	anchor := st.hitBlock()
	if anchor < 0 {
		anchor = st.cursor
	}
	st.tools = tools
	st.rows = buildTranscriptRows(trans, tools, st.expanded, width)
	if len(st.rows) > 0 && !hasBlock(st.rows, st.cursor) {
		st.cursor = st.rows[0].block
	}
	st.syncHits(anchor)
}

// renderTranscriptView 渲染一屏:顶部警示行 + 可选搜索行 + 内容窗口 + 底部键位行。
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

	var top []string
	if tip != "" {
		top = append(top, dim.Render("  "+tip))
	}
	if st.searching || st.query != "" {
		searchLine := "  /" + st.query
		if len(st.hits) > 0 {
			searchLine += fmt.Sprintf("  (%d/%d)", st.hitIdx+1, len(st.hits))
		} else if st.query != "" {
			searchLine += "  (无匹配)"
		}
		top = append(top, cap.Render("/ ")+dim.Render(strings.TrimPrefix(searchLine, "  /")))
	}
	// 选中 write/edit 块时才提示 d;无完整快照时给可识别的降级说明。
	// 放上下文行而不是加长底部图例:80 列下底栏已经贴边,再长会挤正文。
	if hint := diffActionHint(st); hint != "" {
		top = append(top, dim.Render("  "+hint))
	}
	legend := cap.Render("↑↓/PgUp/PgDn/Home/End") + dim.Render(" 滚动 · ") +
		cap.Render("Enter/Space") + dim.Render(" 展开 · ") +
		cap.Render("/ n/N") + dim.Render(" 搜索 · ") +
		cap.Render("[") + dim.Render(" 灌回 scrollback · ") +
		cap.Render("v") + dim.Render(" 编辑 · ") +
		cap.Render("q/Esc") + dim.Render(" 退出")

	vis := height - len(top) - 1 // 顶部行 + 底部键位行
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
			text = reverseStyle(th).Render(text)
		}
		lines = append(lines, fitHeadANSI(text, width))
	}
	for len(lines) < height-1 {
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
		b.WriteString(r.text)
		b.WriteByte('\n')
	}
	return b.String()
}

// transcriptMarkdown 查看器内容的只读 md 导出(v):纯文本,不回灌。
func transcriptMarkdown(rows []transcriptRow) string {
	var b strings.Builder
	b.WriteString("# minicode transcript\n\n")
	for _, r := range rows {
		b.WriteString(r.text)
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
func runTranscriptViewer(s *screen, src *lineSource, trans *transcript, tool *toolView) {
	events := src.BeginOverlay()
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
	rebuild()
	draw := func() {
		s.BeginFrame()
		defer s.EndFrame()
		fmt.Fprint(s.writer(), viewerFrame(renderTranscriptView(st, w, h, statusTheme,
			"[ 键会把全文灌回终端 scrollback 并退出 alt-screen,之后以行模式继续]")))
	}
	draw()

	search := func(q string) {
		st.query = q
		st.syncHits(-1)
		if len(st.hits) > 0 {
			st.cursor = st.rows[st.hits[0]].block // 搜到即可直接 Enter 展开
		}
	}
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

	for ev := range events {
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
						runDiffViewer(s, src, t.OldText, t.NewText, t.Path)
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

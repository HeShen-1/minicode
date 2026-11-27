package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 块→查看器行(#43):普通块折行铺开,工具块默认收起成一行,展开插入明细。
func TestBuildTranscriptRows(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	tr.writeLines([]string{"hello", "世界"})
	toolID := tr.addLine("tool grep done", 80)
	tools := []toolBlockInfo{{ID: toolID, Name: "grep", Details: []string{"  └─ hit.go:1"}}}

	rows := buildTranscriptRows(tr, tools, nil, 80)
	joined := strings.Join(rowTexts(rows), "\n")
	if !strings.Contains(joined, "hello") || !strings.Contains(joined, "世界") {
		t.Fatalf("普通块应铺开, got %q", joined)
	}
	if !strings.Contains(joined, "▸ tool grep done") || strings.Contains(joined, "hit.go:1") {
		t.Fatalf("工具块应默认收起, got %q", joined)
	}

	expanded := map[blockID]bool{toolID: true}
	rows2 := buildTranscriptRows(tr, tools, expanded, 80)
	joined2 := strings.Join(rowTexts(rows2), "\n")
	if !strings.Contains(joined2, "▾ tool grep done") || !strings.Contains(joined2, "hit.go:1") {
		t.Fatalf("展开应显示明细, got %q", joined2)
	}
}

func rowTexts(rows []transcriptRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.text
	}
	return out
}

// #65:查看器只给真正可展开的工具块左侧箭头;行内旧箭头先剥掉,避免
// 「▸ … ▸」双提示。没有明细的块按普通行显示。
func TestBuildTranscriptRowsOnlyExpandableHaveArrow(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	editID := tr.addLine("  ✔ edit_file(greet.py) → 已编辑 · 1ms ▸", 80)
	cmdID := tr.addLine("  ✔ bash(python3 greet.py) → exit 0 · 98ms ▸", 80)
	emptyID := tr.addLine("  ✔ grep(x) → exit 0 · 1ms", 80)
	tools := []toolBlockInfo{
		{ID: editID, Name: "edit_file", Details: []string{"  └─ -helo", "     +hello"}},
		{ID: cmdID, Name: "run_command", Details: []string{"  └─ [exit 0]", "     hello"}},
		{ID: emptyID, Name: "grep"}, // 无明细:不进可展开集合
	}

	rows := buildTranscriptRows(tr, tools, nil, 80)
	var editRow, cmdRow, emptyRow string
	for _, r := range rows {
		switch r.block {
		case editID:
			editRow = r.text
		case cmdID:
			cmdRow = r.text
		case emptyID:
			emptyRow = r.text
		}
	}
	for name, row := range map[string]string{"edit": editRow, "cmd": cmdRow} {
		if strings.Count(row, "▸") != 1 || !strings.HasPrefix(row, "▸ ") {
			t.Fatalf("%s 行应只有一个前导展开箭头, got %q", name, row)
		}
	}
	if strings.Contains(emptyRow, "▸") {
		t.Fatalf("无明细的块不该有箭头, got %q", emptyRow)
	}

	rows = buildTranscriptRows(tr, tools, map[blockID]bool{editID: true}, 80)
	joined := strings.Join(rowTexts(rows), "\n")
	if !strings.Contains(joined, "▾") || !strings.Contains(joined, "+hello") {
		t.Fatalf("历史编辑应可展开并显示 diff, got %q", joined)
	}
}

// 查看器当前选中块的第一行要有可见强调(plain 用反色),键盘浏览才知道
// Enter/Space 会作用在哪一块。
func TestRenderTranscriptViewHighlightsSelection(t *testing.T) {
	withTheme(t, theme.Plain())
	st := &transcriptViewState{
		rows: []transcriptRow{
			{text: "first", block: 1},
			{text: "selected", block: 2},
			{text: "last", block: 3},
		},
		expanded: map[blockID]bool{},
		cursor:   2,
	}
	out := renderTranscriptView(st, 60, 8, statusTheme, "")
	var selectedLine, firstLine string
	for _, ln := range strings.Split(out, "\n") {
		if strings.Contains(ln, "selected") {
			selectedLine = ln
		}
		if strings.Contains(ln, "first") {
			firstLine = ln
		}
	}
	if !strings.Contains(selectedLine, "\x1b[7m") {
		t.Fatalf("选中行应有反色强调, got %q", selectedLine)
	}
	if strings.Contains(firstLine, "\x1b[7m") {
		t.Fatalf("未选中行不该反色, got %q", firstLine)
	}
	if ansi.Strip(selectedLine) != "selected" {
		t.Fatalf("选中行文本被破坏, got %q", ansi.Strip(selectedLine))
	}
}

// 选中块被重建掉时,rebuild 应把 cursor 拉回现有块;hasBlock 是同一判据。
func TestTranscriptCursorValidity(t *testing.T) {
	rows := []transcriptRow{{text: "a", block: 4}, {text: "b", block: 9}}
	if hasBlock(rows, 9) != true || hasBlock(rows, 5) != false {
		t.Fatal("hasBlock 判据错误")
	}
}

// #65 复核:展开多行明细搜索靠后行,接受查询后收起该块,旧命中行号必须
// 随 st.rows 一起作废——n/N 不能越界,也不能把焦点放到错误的块;重新
// 展开后命中应恢复。
func TestTranscriptSearchHitsFollowCollapseAndExpand(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	id := tr.addLine("  ✔ bash(./out) → exit 0 · 1ms ▸", 80)
	details := make([]string, 40)
	for i := range details {
		details[i] = fmt.Sprintf("     line %02d", i)
	}
	details[35] = "     needle here"
	tools := []toolBlockInfo{{ID: id, Name: "run_command", Details: details}}

	st := &transcriptViewState{
		expanded: map[blockID]bool{id: true},
		cursor:   id,
		hitIdx:   -1,
	}
	rebuildTranscriptView(st, tr, tools, 80)
	st.query = "needle"
	st.syncHits(-1)
	if len(st.hits) != 1 {
		t.Fatalf("展开态应命中靠后明细, got %v", st.hits)
	}
	if !strings.Contains(st.rows[st.hits[0]].text, "needle") {
		t.Fatalf("命中行应含搜索词, got %q", st.rows[st.hits[0]].text)
	}

	// 收起:唯一命中随明细消失。旧实现仍拿旧行号,n/N 会越界。
	st.expanded[id] = false
	rebuildTranscriptView(st, tr, tools, 80)
	if len(st.hits) != 0 {
		t.Fatalf("明细收起后命中应清空, got %v", st.hits)
	}
	if st.jumpHit(1) {
		t.Fatal("无命中时 n 应无操作")
	}
	_ = renderTranscriptView(st, 80, 24, theme.Plain(), "") // 不得因陈旧 hits 越界

	// 重新展开:命中应恢复,n/N 继续可用。
	st.expanded[id] = true
	rebuildTranscriptView(st, tr, tools, 80)
	if len(st.hits) != 1 || !st.jumpHit(1) {
		t.Fatalf("重新展开后命中应恢复, got hits=%v idx=%d", st.hits, st.hitIdx)
	}
	if !strings.Contains(st.rows[st.hits[st.hitIdx]].text, "needle") {
		t.Fatalf("n 应停在有效命中行, got %q", st.rows[st.hits[st.hitIdx]].text)
	}
}

// #65 复核:收起只抹掉一部分命中时,剩余命中仍可 n/N,且不会访问旧行号。
func TestTranscriptSearchHitsSurvivePartialCollapse(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	first := tr.addLine("  ✔ bash(./a) → exit 0 ▸", 80)
	second := tr.addLine("  ✔ bash(./b) → exit 0 ▸", 80)
	firstDetails := make([]string, 30)
	for i := range firstDetails {
		firstDetails[i] = fmt.Sprintf("     line %02d", i)
	}
	firstDetails[25] = "     needle one"
	tools := []toolBlockInfo{
		{ID: first, Name: "run_command", Details: firstDetails},
		{ID: second, Name: "run_command", Details: []string{"     needle two"}},
	}
	st := &transcriptViewState{
		expanded: map[blockID]bool{first: true, second: true},
		cursor:   first,
		hitIdx:   -1,
	}
	rebuildTranscriptView(st, tr, tools, 80)
	st.query = "needle"
	st.syncHits(-1)
	if len(st.hits) != 2 {
		t.Fatalf("应命中两条明细, got %v", st.hits)
	}

	st.expanded[first] = false
	rebuildTranscriptView(st, tr, tools, 80)
	if len(st.hits) != 1 {
		t.Fatalf("收起一块后应剩另一条命中, got %v", st.hits)
	}
	if !st.jumpHit(1) {
		t.Fatal("剩余命中应可 n/N")
	}
	if st.rows[st.hits[st.hitIdx]].block != second {
		t.Fatalf("焦点应落到仍可见的命中块, got block %v", st.rows[st.hits[st.hitIdx]].block)
	}
	_ = renderTranscriptView(st, 80, 24, theme.Plain(), "")
}

// 陈旧行号兜底:即使外部塞进越界 hits,jumpHit 也应先重算而不是 panic。
func TestTranscriptJumpHitResyncsStaleIndex(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	id := tr.addLine("  ✔ grep(x) → hit ▸", 80)
	st := &transcriptViewState{
		rows:     buildTranscriptRows(tr, []toolBlockInfo{{ID: id, Details: []string{"     needle"}}}, map[blockID]bool{id: true}, 80),
		query:    "needle",
		hits:     []int{9999},
		hitIdx:   0,
		expanded: map[blockID]bool{id: true},
		cursor:   id,
	}
	if !st.jumpHit(1) {
		t.Fatal("越界命中应重算后继续")
	}
	if st.hits[st.hitIdx] >= len(st.rows) {
		t.Fatalf("重算后仍是越界行号: %v", st.hits)
	}
}

// 选中 write/edit 块时给出 d 提示;没有可信快照时给可识别的降级说明,
// 普通命令块不加提示。
func TestRenderTranscriptViewDiffHint(t *testing.T) {
	withTheme(t, theme.Plain())
	id := blockID(7)
	st := &transcriptViewState{
		rows:     []transcriptRow{{text: "edit row", block: id}},
		expanded: map[blockID]bool{},
		cursor:   id,
		tools:    []toolBlockInfo{{ID: id, Name: "edit_file", DiffAvailable: true}},
	}
	out := ansi.Strip(renderTranscriptView(st, 80, 10, statusTheme, ""))
	if !strings.Contains(out, "d 全屏 diff") {
		t.Fatalf("有完整 diff 时应提示 d, got %q", out)
	}

	st.tools[0].DiffAvailable = false
	st.tools[0].DiffNote = "仅预览,无完整 diff(编辑前快照不可用)"
	out = ansi.Strip(renderTranscriptView(st, 80, 10, statusTheme, ""))
	if !strings.Contains(out, "仅预览") {
		t.Fatalf("只有预览时应显示降级说明, got %q", out)
	}

	st.tools[0] = toolBlockInfo{ID: id, Name: "run_command", Details: []string{"out"}}
	out = ansi.Strip(renderTranscriptView(st, 80, 10, statusTheme, ""))
	if strings.Contains(out, "全屏 diff") || strings.Contains(out, "仅预览") {
		t.Fatalf("普通命令块不该有 diff 提示, got %q", out)
	}
}

func TestSearchTranscriptRowsAndHighlight(t *testing.T) {
	rows := []transcriptRow{
		{text: "Hello World"},
		{text: "你好 世界"},
		{text: "hello again"},
	}
	hits := searchTranscriptRows(rows, "HELLO")
	if len(hits) != 2 || hits[0] != 0 || hits[1] != 2 {
		t.Fatalf("大小写不敏感命中, got %v", hits)
	}
	if got := searchTranscriptRows(rows, "世界"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("中文命中, got %v", got)
	}

	withTheme(t, theme.Spectrum())
	hi := highlightMatch("say hello now", "hello", statusTheme)
	if !strings.Contains(hi, "92;224;255") || ansi.Strip(hi) != "say hello now" {
		t.Fatalf("命中应 Accent 高亮且文本不变, got %q", hi)
	}
}

// [ 的字节契约(#43 评审 P0 修正):退出序列(?1049l)由调用方先经
// ExitAlt 写出,内容必须落在它之后才会进原生 scrollback —— 本函数只出
// 滚动区复位 + 剥 SGR 全文,自身不得再含 ?1049l(顺序就是语义)。
func TestScrollbackDumpSeq(t *testing.T) {
	rows := []transcriptRow{{text: "第一行"}, {text: "第二行"}}
	seq := scrollbackDumpSeq(rows)
	if !strings.HasPrefix(seq, "\x1b[r") {
		t.Fatalf("应先复位滚动区, got %q", seq)
	}
	if !strings.Contains(seq, "第一行\n第二行") {
		t.Fatalf("应含全部行, got %q", seq)
	}
	if strings.Contains(seq, "\x1b[?1049l") {
		t.Fatal("退出 alt-screen 是 ExitAlt 的职责,必须在内容之前发生;dump 里出现 ?1049l 即顺序倒退")
	}
	// SGR 必须已剥:buildTranscriptRows 出来的行不含 ESC。
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	tr.addLine("\x1b[31mred\x1b[0m", 80)
	built := buildTranscriptRows(tr, nil, nil, 80)
	if strings.Contains(scrollbackDumpSeq(built), "\x1b[31m") {
		t.Fatal("灌回 scrollback 的全文必须剥 SGR")
	}
}

// 查看器一屏渲染:警示行、键位行、滚动窗口(#43)。
func TestRenderTranscriptView(t *testing.T) {
	withTheme(t, theme.Plain())
	st := &transcriptViewState{
		rows:     []transcriptRow{{text: "a"}, {text: "b"}, {text: "c"}},
		expanded: map[blockID]bool{},
		cursor:   -1,
	}
	s := renderTranscriptView(st, 60, 8, statusTheme, "灌回 scrollback 警告")
	plain := ansi.Strip(s)
	if !strings.Contains(plain, "灌回 scrollback 警告") || !strings.Contains(plain, "q/Esc") {
		t.Fatalf("警示行与键位行, got %q", plain)
	}
	if !strings.Contains(plain, "a") || !strings.Contains(plain, "b") {
		t.Fatalf("内容行, got %q", plain)
	}
}

// md 导出只读,含全文与标题(#43)。
func TestTranscriptMarkdown(t *testing.T) {
	md := transcriptMarkdown([]transcriptRow{{text: "问"}, {text: "答"}})
	if !strings.HasPrefix(md, "# minicode transcript") || !strings.Contains(md, "问") || !strings.Contains(md, "答") {
		t.Fatalf("md 导出, got %q", md)
	}
}

// 空闲 Ctrl-O 发全场查看器信号;运行中仍走旧 toolToggle(#43)。
func TestDispatchCtrlOIdleVsRunning(t *testing.T) {
	src := newDispatchSrc()
	src.dispatch([]inputEvent{{Kind: evCtrlO}})
	select {
	case <-src.Viewers():
	default:
		t.Fatal("空闲 Ctrl-O 应开全场查看器")
	}

	src2 := newDispatchSrc()
	toggled := false
	src2.SetToolToggle(func() { toggled = true })
	src2.SetRunning(true)
	src2.dispatch([]inputEvent{{Kind: evCtrlO}})
	if !toggled {
		t.Fatal("运行中 Ctrl-O 应保持旧的展开最近工具语义")
	}
	select {
	case <-src2.Viewers():
		t.Fatal("运行中 Ctrl-O 不该开全场查看器")
	default:
	}
}

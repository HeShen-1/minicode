package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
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
	// #69:查看器行现在带色(保留 SGR),但灌回 scrollback 的全文仍必须剥 SGR。
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	tr.addLine("\x1b[31mred\x1b[0m", 80)
	built := buildTranscriptRows(tr, nil, nil, 80)
	if strings.Contains(scrollbackDumpSeq(built), "\x1b[31m") {
		t.Fatal("灌回 scrollback 的全文必须剥 SGR")
	}
}

// 查看器一屏渲染:警示行、键位行、滚动窗口(#43)。警示行只在图例不折行
// 的宽度下出现(见图 viewer_frame_test.go),所以这里用 120 列。
func TestRenderTranscriptView(t *testing.T) {
	withTheme(t, theme.Plain())
	st := &transcriptViewState{
		rows:     []transcriptRow{{text: "a"}, {text: "b"}, {text: "c"}},
		expanded: map[blockID]bool{},
		cursor:   -1,
	}
	s := renderTranscriptView(st, 120, 8, statusTheme, "灌回 scrollback 警告")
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

// 上下文提示与搜索行、警示行共存时帧仍恰好一屏:80×24 下降级说明在首行
// 可见(以前整帧多一行,首行正是被终端挤出屏幕的那一行)。
func TestRenderTranscriptViewDiffHintStaysOnScreen(t *testing.T) {
	withTheme(t, theme.Plain())
	id := blockID(7)
	st := &transcriptViewState{
		rows:     []transcriptRow{{text: "edit row", block: id}},
		expanded: map[blockID]bool{},
		cursor:   id,
		tools: []toolBlockInfo{{ID: id, Name: "edit_file",
			DiffNote: "仅预览,无完整 diff(编辑前快照不可用)"}},
	}
	out := renderTranscriptView(st, 80, 24, statusTheme, viewerTip)
	if got := framePhysicalRows(out, 80); got != 24 {
		t.Fatalf("80×24 帧应恰好 24 行, got %d", got)
	}
	if !strings.HasPrefix(firstLines(out, 1), "  仅预览") {
		t.Fatalf("降级说明应在首行可见, got %q", firstLines(out, 1))
	}

	st.query, st.hits, st.hitIdx = "edit", []int{0}, 0 // 查询与提示同在
	out = renderTranscriptView(st, 80, 24, statusTheme, viewerTip)
	if got := framePhysicalRows(out, 80); got != 24 {
		t.Fatalf("80×24 帧应恰好 24 行, got %d", got)
	}
	if top := firstLines(out, 2); !strings.Contains(top, "/ edit") || !strings.Contains(top, "仅预览") {
		t.Fatalf("搜索行与降级说明都应在屏幕内, got %q", top)
	}
	out = renderTranscriptView(st, 100, 24, statusTheme, viewerTip)
	if got := framePhysicalRows(out, 100); got != 24 {
		t.Fatalf("100×24 帧应恰好 24 行, got %d", got)
	}
	if top := firstLines(out, 3); strings.Count(top, "⏎") != 2 || !strings.Contains(top, "键会") {
		t.Fatalf("宽屏下警示行、搜索行、降级说明三行都在, got %q", top)
	}
	// 极小窗口:提示行让位,正文至少留一行,帧仍不超高。
	out = renderTranscriptView(st, 20, 6, statusTheme, viewerTip)
	if strings.Contains(ansi.Strip(out), "仅预览") {
		t.Fatalf("放不下时先舍上下文提示, got %q", ansi.Strip(out))
	}
}

// d 打开全屏 diff、q 退回之后,查看器必须照常响应按键。以前 diff 查看器
// 在里面又套了一层 overlay,它退出时把这里的按键路由一并关掉:之后按键
// 全漏进输入框,查看器只剩画面(事件循环永远等不到退出)。
func TestTranscriptViewerSurvivesFullDiff(t *testing.T) {
	withTheme(t, theme.Spectrum())
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "a.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	scr := newScreenProfile(&buf, colorprofile.TrueColor)
	tr := newTranscript(scr.writer(), 2, 21)
	tv := newToolView(tr, func() int { return 80 }, base)
	write := map[string]any{"path": "a.txt", "content": "new\n"}
	tv.Start("write_file", write)
	tv.Finish("write_file", write, "已写入", false, time.Millisecond)
	grep := map[string]any{"pattern": "x"}
	tv.Start("grep", grep)
	tv.Output("grep", "hit")
	tv.Finish("grep", grep, "hit", false, time.Millisecond)

	src := newDispatchSrc()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runTranscriptViewer(scr, src, tr, tv)
	}()
	defer src.EndOverlay() // 失败路径上别把 overlay 留给后面的测试
	output := func() string {
		scr.mu.Lock()
		defer scr.mu.Unlock()
		return tui.Strip(buf.String())
	}
	waitLegend := func(n int) bool {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Count(output(), "灌回 scrollback") >= n {
				return true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return false
	}
	if !waitLegend(1) {
		t.Fatal("查看器没有打开")
	}
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "d"}}) // 选中块是 write_file
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(output(), "diff ±3 上下文") {
		if time.Now().After(deadline) {
			t.Fatalf("d 应打开全屏 diff, got %q", output())
		}
		time.Sleep(5 * time.Millisecond)
	}
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "q"}}) // 退出全屏 diff
	if !waitLegend(2) {
		t.Fatalf("退回后查看器应重画, got %q", output())
	}
	src.dispatch([]inputEvent{{Kind: evDown}})
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "q"}}) // 必须仍由查看器接住
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("退出全屏 diff 后按键不再到达查看器:路由被内层 overlay 关掉了")
	}
}

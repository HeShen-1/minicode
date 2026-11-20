package main

import (
	"bytes"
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

// 搜索:大小写不敏感子串、中文可用,n/N 由 searchTranscriptRows 提供命中表(#43)。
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

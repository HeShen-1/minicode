package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestTranscriptAdvanceAndClamp(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 10)
	if got := tr.seek(); got != at(2, 1) {
		t.Fatalf("初始应从 header 下方起, got %q", got)
	}
	fmt.Fprint(tr.writer(), "first\nsecond\n") // 两行,光标停在第二行
	if tr.row != 4 {
		t.Fatalf("推进两行应到 4, got %d", tr.row)
	}
	fmt.Fprint(tr.writer(), "wrap\n") // 再多一行,应到 5
	if tr.row != 5 {
		t.Fatalf("got %d", tr.row)
	}
	for i := 0; i < 20; i++ {
		fmt.Fprintln(tr.writer(), "overflow")
	}
	if tr.row != 10 { // 夹在区底,之后交给终端滚动
		t.Fatalf("应夹在区底 10, got %d", tr.row)
	}
	if buf.Len() == 0 {
		t.Fatal("写入应透传到下游")
	}
}

// 回看:输出行全保留,PageUp 翻历史、PageDown 回到底部;打字 Live 归位。
func TestTranscriptScrollback(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 6) // 可见 5 行
	for i := 1; i <= 12; i++ {
		fmt.Fprintln(tr.writer(), fmt.Sprintf("line-%02d", i))
	}
	if len(tr.lines) != 12 || tr.offset != 0 {
		t.Fatalf("应保留 12 行且在底部, got %d lines offset=%d", len(tr.lines), tr.offset)
	}
	// 实时视图 = 最后 5 行
	view := ansiStripAll(strings.Join(tr.view(80), "\n"))
	if !strings.Contains(view, "line-12") || strings.Contains(view, "line-07") {
		t.Fatalf("实时视图应是末尾 5 行: %q", view)
	}
	// 上翻一屏:offset = visible-1 = 4
	tr.scrollBy(-1)
	if tr.offset != 4 {
		t.Fatalf("PageUp 应翻 4 行, got %d", tr.offset)
	}
	view = ansiStripAll(strings.Join(tr.view(80), "\n"))
	if !strings.Contains(view, "line-08") || strings.Contains(view, "line-12") {
		t.Fatalf("回看视图不应含最新行: %q", view)
	}
	// 再上翻夹在上限
	tr.scrollBy(-1)
	if tr.offset != 7 { // 12-5
		t.Fatalf("应夹在可回看上限 7, got %d", tr.offset)
	}
	// PageDown 回到实时
	tr.scrollBy(1)
	tr.scrollBy(1)
	if tr.offset != 0 {
		t.Fatalf("PageDown 应回到底部, got %d", tr.offset)
	}
}

func TestTranscriptLiveOnTyping(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 6)
	for i := 0; i < 12; i++ {
		fmt.Fprintln(tr.writer(), "x")
	}
	tr.scrollBy(-1)
	if tr.offset == 0 {
		t.Fatal("应处于回看态")
	}
	tr.live()
	if tr.offset != 0 {
		t.Fatal("打字后 Live 应归位")
	}
}

func ansiStripAll(s string) string {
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

func TestTranscriptReset(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 10)
	tr.advance(7)
	tr.reset()
	if tr.row != 2 {
		t.Fatalf("reset 应回区顶, got %d", tr.row)
	}
}

// 回合分块空行:空 transcript 不补;末行已空不重复补;只补一个。
func TestTranscriptGap(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 10)
	tr.gap()
	if len(tr.lines) != 0 {
		t.Fatalf("空 transcript 不得补空行, got %q", tr.lines)
	}
	fmt.Fprintln(tr.writer(), "answer")
	tr.gap()
	tr.gap()
	if len(tr.lines) != 2 || tr.lines[1] != "" {
		t.Fatalf("应恰好补一个空行, got %q", tr.lines)
	}
	if buf.String() != "answer\n\n" {
		t.Fatalf("空行必须真的写到下游, got %q", buf.String())
	}
}

// scrollLines 按行滚动并两端夹紧(鼠标滚轮路径,offset 语义同 scrollBy:
// 越大越靠上,0 = 实时)。
func TestTranscriptScrollLines(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 10) // 可见 9 行
	for i := 0; i < 100; i++ {
		fmt.Fprintln(tr.writer(), "line")
	}
	tr.scrollLines(-5)
	if tr.offset != 5 {
		t.Fatalf("上翻 5 行 offset=%d, want 5", tr.offset)
	}
	tr.scrollLines(-1000)
	if want := 100 - 9; tr.offset != want {
		t.Fatalf("上翻夹顶 offset=%d, want %d", tr.offset, want)
	}
	tr.scrollLines(1000)
	if tr.offset != 0 {
		t.Fatalf("下翻夹底 offset=%d, want 0", tr.offset)
	}
}

// 回看中(offset>0)到达的新输出只记账不写屏:否则新行/空行会糊在历史视图上。
// 回到实时后视图必须已含新内容。回归:transWriter.Write / gap / addLine 补上与
// updateBlock 同样的 offset>0 保护。
func TestTranscriptScrollbackNoWriteWhileBrowsing(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 6) // 可见 5 行
	for i := 1; i <= 12; i++ {
		fmt.Fprintln(tr.writer(), fmt.Sprintf("line-%02d", i))
	}
	tr.scrollBy(-1)
	if tr.offset != 4 {
		t.Fatalf("应在回看态, offset=%d", tr.offset)
	}
	mark := buf.Len()

	fmt.Fprint(tr.writer(), "late\n") // 回看中来的新行
	tr.gap()                          // 回看中来的回合空行
	id := tr.addLine("block-line", 80)
	tr.updateBlock(id, "block-line-edited", 80)

	if got := buf.String()[mark:]; got != "" {
		t.Fatalf("回看中不得写屏, got %q", got)
	}
	// row 夹在区底(= bottom 6),不因回看中的输出继续推进
	if tr.row != 6 {
		t.Fatalf("row 应夹在区底 6, got %d", tr.row)
	}
	joined := strings.Join(tr.lines, "\n")
	for _, want := range []string{"late", "block-line-edited"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("账本应记录 %q, got %q", want, tr.lines)
		}
	}
	if n := strings.Count(joined, "\n") + 1; n < 12+3 {
		t.Fatalf("账本应含 late / 空行 / block, got %q", tr.lines)
	}

	// 回看视图仍不受新输出影响
	view := ansiStripAll(strings.Join(tr.view(80), "\n"))
	if strings.Contains(view, "late") {
		t.Fatalf("回看视图不应含回看期间的新输出: %q", view)
	}
	tr.live()
	view = ansiStripAll(strings.Join(tr.view(80), "\n"))
	if !strings.Contains(view, "late") || !strings.Contains(view, "block-line-edited") {
		t.Fatalf("归位后实时视图应含新输出: %q", view)
	}
}

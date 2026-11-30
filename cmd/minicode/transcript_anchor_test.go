package main

// transcript_anchor_test.go — 追加锚定与流式首段(#65)。
//
// 这些用例都用迷你终端(vtscreen_test.go)断言「屏上到底是什么」:出问题的
// 几类字节(一次 Fprintln、一次 at(t.row, 1))单看都合法,只有渲染成屏才
// 看得出写进了输入框、盖掉了上一行。

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// syncBuf 并发安全的字节缓冲:转轮与流式重画会在定时器 goroutine 里写,
// 测试 goroutine 同时读(生产里这层串行化由 screen.mu 承担)。
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) WriteString(str string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.WriteString(str)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuf) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Len()
}

func (s *syncBuf) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b.Reset()
}

// altFixture 固定布局测试夹具:80×24,滚动区 2..15,底部 9 行。
type altFixture struct {
	vt  *vtScreen
	buf *syncBuf
	tr  *transcript
	box *inputBox
}

func newAltFixture(t *testing.T) *altFixture {
	t.Helper()
	f := &altFixture{vt: newVT(80, 24), buf: &syncBuf{}}
	f.tr = newTranscript(f.buf, 2, 15)
	f.tr.setAnchored(true)
	f.box = newInputBox(f.buf, func() int { return 80 })
	f.box.alt = &altLayout{height: 24, width: 80}
	f.box.trans = f.tr
	f.box.vis = 7
	f.buf.WriteString("\x1b[2;15r")
	return f
}

// screen 把积攒的字节喂给迷你终端并清空缓冲,返回当前整屏(0 基行号)。
func (f *altFixture) screen() []string {
	f.vt.feed(f.buf.String())
	f.buf.Reset()
	return f.vt.text()
}

// printer 固定布局下的流式打字机(正文边到边画)。
func (f *altFixture) printer() *streamPrinter {
	return &streamPrinter{
		w: f.tr.writer(), tty: true, th: theme.Spectrum(),
		trans: f.tr, fixed: func() bool { return true }, width: func() int { return 80 },
	}
}

func joinRows(rows []string) string { return strings.Join(rows, "\n") }

// lastLine 账本最后一行的可见文字。定时器 goroutine 可能正在重画,读账本要持锁。
func lastLine(tr *transcript) string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.lines) == 0 {
		return ""
	}
	return tui.Strip(tr.lines[len(tr.lines)-1])
}

// lineCount 账本行数(持锁读)。
func lineCount(tr *transcript) int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return len(tr.lines)
}

// 光标停在底栏(输入框画完就留在那里)时追加,输出必须落在正文区,底栏一字不动。
// 排队回合与后台注入回合正是这个局面:不重画输入框就直接开转轮。
func TestTranscriptAppendNeverWritesIntoFooter(t *testing.T) {
	f := newAltFixture(t)
	fmt.Fprintln(f.tr.writer(), "❯ previous question")
	f.screen()
	f.buf.WriteString(at(22, 3)) // 输入框画完:光标停在第 22 行第 3 列

	spinner := f.tr.addLine("✦ 思考中…", 0) // 回合开头的转轮
	tool := f.tr.addLine("  ◐ bash(echo hi) → 运行中…", 79)
	f.tr.updateBlock(tool, "  ✔ bash(echo hi) → exit 0", 79)
	f.tr.removeBlocks([]blockID{spinner})
	fmt.Fprintln(f.tr.writer(), "answer line") // 排队消息发送时的回显

	got := f.screen()
	for r := 15; r < 24; r++ {
		if got[r] != "" {
			t.Fatalf("底部第 %d 行不该被正文写入, got %q", r+1, got[r])
		}
	}
	if want := []string{"❯ previous question", "  ✔ bash(echo hi) → exit 0", "answer line"}; joinRows(got[1:4]) != joinRows(want) {
		t.Fatalf("正文应依次落在滚动区, got %q", got[1:5])
	}
}

// 账本贴满一屏后:整区重画/原地改写把光标放回「显示着最后一个块」的底行,
// 此后的追加不能盖掉它——以前用户自己的提问被回答首行顶掉,连续工具行里
// 上一条的完成行被下一条运行行覆盖。
func TestTranscriptFullLedgerAppendKeepsBottomLine(t *testing.T) {
	f := newAltFixture(t)
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(f.tr.writer(), "fill-%02d\n", i)
	}
	f.tr.repaint(79) // 工具展开/收起、转轮收口之后的整区重画
	got := f.screen()
	if got[1] != "fill-07" || got[14] != "fill-20" {
		t.Fatalf("整区重画后应贴底显示末 14 行, got %q … %q", got[1], got[14])
	}

	fmt.Fprintln(f.tr.writer(), "❯ question") // 追加不得盖掉贴底的 fill-20
	a := f.tr.addLine("  ◐ tool-A → 运行中…", 79)
	f.tr.updateBlock(a, "  ✔ tool-A → done", 79)
	b := f.tr.addLine("  ◐ tool-B → 运行中…", 79)
	f.tr.updateBlock(b, "  ✔ tool-B → done", 79)
	f.tr.addLine("  ◐ tool-C → 运行中…", 79)

	got = f.screen()
	// 追加之后屏上留着一行空行(下一次追加落在这里),账本末尾 7 行紧贴其上。
	want := []string{"fill-18", "fill-19", "fill-20", "❯ question",
		"  ✔ tool-A → done", "  ✔ tool-B → done", "  ◐ tool-C → 运行中…"}
	if joinRows(got[7:14]) != joinRows(want) || got[14] != "" {
		t.Fatalf("贴底追加改写了已有的行:\n got %q\nwant %q", got[7:15], want)
	}
}

// 回看中(offset>0)新输出只记账不写屏;回到实时按账本整区重画。
func TestTranscriptScrolledBackAppendsToLedgerOnly(t *testing.T) {
	f := newAltFixture(t)
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(f.tr.writer(), "fill-%02d\n", i)
	}
	f.screen()
	f.tr.scrollBy(-1)
	f.tr.repaint(79)
	snapshot := joinRows(f.screen())

	fmt.Fprintln(f.tr.writer(), "late text")
	f.tr.addLine("  ◐ tool → 运行中…", 79)
	if f.buf.Len() != 0 {
		t.Fatalf("回看中不得写屏, got %q", f.buf.String())
	}
	if len(f.tr.lines) != 22 {
		t.Fatalf("账本应照常增长到 22 行, got %d", len(f.tr.lines))
	}

	f.tr.live()
	f.tr.repaint(79)
	got := f.screen()
	if got[13] != "late text" || got[14] != "  ◐ tool → 运行中…" {
		t.Fatalf("回到实时应看到回看期间到达的输出, got %q", got[12:15])
	}
	if snapshot == joinRows(got) {
		t.Fatal("回到实时后视图应与回看视图不同")
	}
}

// line-mode(未启用锚定)字节不变:追加沿光标写。
func TestTranscriptLineModeBytesUnchanged(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 1, 24)
	fmt.Fprintln(tr.writer(), "answer")
	tr.gap()
	tr.addLine("tool line", 79)
	fmt.Fprint(tr.writer(), "partial")
	if got := buf.String(); got != "answer\n\ntool line\npartial" {
		t.Fatalf("line-mode 追加不得带定位序列, got %q", got)
	}
}

// ---- 流式首段 ----

// 首段文字一到就可见,不必等空行或整段结束。
func TestStreamPrinterPaintsFirstSegmentImmediately(t *testing.T) {
	f := newAltFixture(t)
	p := f.printer()
	fmt.Fprintln(f.tr.writer(), "❯ slow question")
	p.TextDelta("这是一段")
	if lastLine(f.tr) != "这是一段" {
		t.Fatalf("首个增量就应落屏, got %q", lastLine(f.tr))
	}
	if got := f.screen(); got[2] != "这是一段" {
		t.Fatalf("首段应紧跟在提问下面, got %q", got[1:4])
	}
	p.Flush()
}

// 逐字流式(走节流与定时器)之后定稿,账本必须与「整段落屏」逐行相同:
// 段落、列表、围栏、标题、表格、宽字符折行、空行连排、没有换行结尾的文字。
func TestStreamPrinterFinalLedgerMatchesParagraphBuffered(t *testing.T) {
	long := strings.Repeat("宽字符折行验证,", 12)
	cases := map[string]string{
		"paragraphs":  "第一段第一句,第二句。\n\n第二段。\n",
		"list":        "要点:\n- 一\n- 二\n\n收尾。",
		"fence":       "说明:\n```go\nfunc a() {}\n```\n之后。",
		"heading":     "## 标题\n\n**粗** 正文",
		"table":       "| a | b |\n|---|---|\n| 1 | 2 |\n\n尾。",
		"wide":        long + "\n\n" + long,
		"blank-runs":  "a\n\n\n\nb\n",
		"no-newline":  "没有换行结尾的半行",
		"unfinished":  "半段文字没有结束",
		"open-fence":  "```go\nfunc open() {",
		"only-spaces": "   ",
	}
	th := theme.Spectrum()
	feedRunes := func(p *streamPrinter, s string) {
		for _, r := range s {
			p.TextDelta(string(r))
		}
		p.Flush()
	}
	for name, text := range cases {
		var lbuf, pbuf bytes.Buffer
		legacy := newTranscript(&lbuf, 2, 15) // 整段落屏(不锚定,只看账本)
		lp := &streamPrinter{w: legacy.writer(), tty: true, th: th}
		feedRunes(lp, text)

		prog := newTranscript(&pbuf, 2, 15)
		prog.setAnchored(true)
		pp := &streamPrinter{w: prog.writer(), tty: true, th: th,
			trans: prog, fixed: func() bool { return true }, width: func() int { return 80 }}
		feedRunes(pp, text)

		if joinRows(legacy.lines) != joinRows(prog.lines) {
			t.Errorf("%s: 流式定稿后的账本应与整段落屏相同\n legacy=%q\n stream=%q", name, legacy.lines, prog.lines)
		}
	}
}

// 流式定稿后的可见文字 = 原文去掉 markdown 标记后的全部文字(不丢字);
// 任何一段都只出现一次(不重复)。
func TestStreamPrinterLosesAndRepeatsNothing(t *testing.T) {
	th := theme.Spectrum()
	text := "第一段,**粗体** 与 `code`。\n\n- 甲\n- 乙\n\n```go\nfunc main() {}\n```\n\n## 小结\n\n收尾一段。"
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 15)
	tr.setAnchored(true)
	p := &streamPrinter{w: tr.writer(), tty: true, th: th,
		trans: tr, fixed: func() bool { return true }, width: func() int { return 80 }}
	for _, r := range text {
		p.TextDelta(string(r))
	}
	p.Flush()
	v := newVT(80, 24)
	v.feed("\x1b[2;15r" + buf.String())
	screen := joinRows(v.text())
	for _, want := range []string{"第一段,粗体 与 code。", "甲", "乙", "func main() {}", "小结", "收尾一段。"} {
		if strings.Count(screen, want) != 1 {
			t.Fatalf("%q 应恰好出现一次, got %d:\n%s", want, strings.Count(screen, want), screen)
		}
	}
	// 每个账本块的可见文字都在屏上(定稿后的重画没有把它改没)。
	for _, l := range tr.lines {
		if s := strings.TrimSpace(tui.Strip(l)); s != "" && !strings.Contains(screen, s) {
			t.Fatalf("账本行 %q 不在屏上(丢字):\n%s", s, screen)
		}
	}
}

// 中断:段落流到一半 Flush(收尾),半段原地定稿、只出现一次,之后不再有
// 迟到的定时器重画把它改回去。
func TestStreamPrinterFlushMidParagraphKeepsPartialOnce(t *testing.T) {
	f := newAltFixture(t)
	p := f.printer()
	p.TextDelta("这是一段还没有写完的长段落,模型")
	p.TextDelta("还在继续输出")
	p.Flush() // Esc/Ctrl-C:REPL 收尾
	time.Sleep(80 * time.Millisecond)
	if len(f.tr.lines) != 1 {
		t.Fatalf("半段应只占一行, got %q", f.tr.lines)
	}
	got := f.screen()
	if got[1] != "这是一段还没有写完的长段落,模型还在继续输出" {
		t.Fatalf("中断后的半段文字应原样留在屏上, got %q", got[1])
	}
	p.Flush() // 幂等
	if f.buf.Len() != 0 {
		t.Fatalf("重复 Flush 不得再输出, got %q", f.buf.String())
	}
}

// 节流:首个增量立即落屏,其余按帧合并;增量停止后定时器把尾巴画出来,
// 不必等到 Flush。
func TestStreamPrinterThrottlePaintsTail(t *testing.T) {
	f := newAltFixture(t)
	p := f.printer()
	p.TextDelta("开头")
	p.TextDelta(",然后是很快到齐的一串字")
	// 首个增量立即落屏;第二个增量落在节流窗口内,由定时器把尾巴画出来。
	waitFor(t, "节流窗口后尾巴上屏", func() bool {
		return lastLine(f.tr) == "开头,然后是很快到齐的一串字"
	})
	p.Flush()
}

// 回看中到达的流式正文只进账本,不糊在历史视图上。
func TestStreamPrinterScrolledBackOnlyLedger(t *testing.T) {
	f := newAltFixture(t)
	p := f.printer()
	for i := 1; i <= 16; i++ {
		fmt.Fprintf(f.tr.writer(), "fill-%02d\n", i)
	}
	f.screen()
	f.tr.scrollBy(-1)
	f.tr.repaint(79)
	snapshot := joinRows(f.screen())
	p.TextDelta("回看期间到达的正文")
	p.Flush()
	if f.buf.Len() != 0 {
		t.Fatalf("回看中流式正文不得写屏, got %q", f.buf.String())
	}
	if joinRows(f.vt.text()) != snapshot {
		t.Fatal("回看视图被新正文改写")
	}
	if !strings.Contains(tui.Strip(f.tr.lines[len(f.tr.lines)-1]), "回看期间") {
		t.Fatalf("账本应记下这段正文, got %q", f.tr.lines[len(f.tr.lines)-1:])
	}
}

// 流到一半窗口缩到 line-mode:停画。已画的半段从账本撤掉,收尾时整段
// 重新输出一次——不丢字、不重复。
func TestStreamPrinterLeavesFixedLayoutMidStream(t *testing.T) {
	f := newAltFixture(t)
	fixed := true
	p := &streamPrinter{w: f.tr.writer(), tty: true, th: theme.Spectrum(),
		trans: f.tr, fixed: func() bool { return fixed }, width: func() int { return 80 }}
	p.TextDelta("窗口缩掉之前已经流出的一段文字")
	p.Flush()
	fixed = false
	f.tr.setAnchored(false)
	p.TextDelta(",缩掉之后还在继续")
	p.Flush()
	joined := tui.Strip(joinRows(f.tr.lines))
	if strings.Count(joined, "窗口缩掉之前") != 1 || !strings.Contains(joined, "缩掉之后还在继续") {
		t.Fatalf("整段应恰好输出一次, got %q", f.tr.lines)
	}
}

// 管道路径逐字节不变。
func TestStreamPrinterPipeBytesUnchanged(t *testing.T) {
	var buf bytes.Buffer
	p := &streamPrinter{w: &buf, tty: false}
	p.TextDelta("**raw** ")
	p.TextDelta("text\n")
	p.Flush()
	if buf.String() != "**raw** text\n" {
		t.Fatalf("管道路径原文直通, got %q", buf.String())
	}
}

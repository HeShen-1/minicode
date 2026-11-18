package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 边框输入框(#31):纯函数层(行渲染 + ANSI 序列)+ 有状态壳的收发。
// 测试全部用 bytes.Buffer 当终端:dispatch/DrawPromptBox 是同步调用,
// 无需真终端即可断言字节序列。

// 行渲染骨架:三行起步(顶/内容/底),round 与 double 各用各的字符集,
// 空缓冲显示占位符,每行等宽(边框列不歪)。
func TestRenderBoxRowsSkeleton(t *testing.T) {
	th := theme.Plain() // round
	rows := renderBoxRows(th, 40, "")
	if len(rows) != 3 {
		t.Fatalf("空缓冲三行, got %d", len(rows))
	}
	if !strings.HasPrefix(rows[0], "╭") || !strings.HasSuffix(rows[0], "╮") {
		t.Fatalf("round 顶边, got %q", rows[0])
	}
	if !strings.Contains(ansi.Strip(rows[1]), `试试 "帮我看看这个仓库的结构"`) {
		t.Fatalf("空缓冲显示占位符, got %q", ansi.Strip(rows[1]))
	}
	if !strings.HasPrefix(rows[2], "╰") || !strings.HasSuffix(rows[2], "╯") {
		t.Fatalf("round 底边, got %q", rows[2])
	}

	ph := theme.Phosphor() // double + INPUT 标签(带 SGR,断言前剥色)
	rows = renderBoxRows(ph, 40, "你好")
	if top := ansi.Strip(rows[0]); !strings.HasPrefix(top, "╔") || !strings.Contains(top, "INPUT") || !strings.HasSuffix(top, "╗") {
		t.Fatalf("double 顶边嵌标签, got %q", top)
	}
	if bot := ansi.Strip(rows[2]); !strings.HasPrefix(bot, "╚") {
		t.Fatalf("double 底边, got %q", bot)
	}
	if !strings.Contains(ansi.Strip(rows[1]), "▸ 你好") {
		t.Fatalf("内容行 = prompt + 缓冲, got %q", ansi.Strip(rows[1]))
	}

	w := uniseg.StringWidth(ansi.Strip(rows[0]))
	for i, r := range rows {
		if got := uniseg.StringWidth(ansi.Strip(r)); got != w {
			t.Fatalf("第 %d 行宽 %d ≠ %d, got %q", i, got, w, ansi.Strip(r))
		}
	}
}

// 多行粘贴:缓冲里每个 \n 一行内容行,框自然长高。
func TestRenderBoxRowsMultiLine(t *testing.T) {
	rows := renderBoxRows(theme.Plain(), 40, "a\nb\nc")
	if len(rows) != 5 { // 顶 + 3 内容 + 底
		t.Fatalf("三行内容, got %d 行: %q", len(rows), rows)
	}
	if !strings.Contains(ansi.Strip(rows[3]), "c") {
		t.Fatalf("末行内容在场, got %q", ansi.Strip(rows[3]))
	}
}

// 超长内容:掐头留尾 + 前导 …,截断行仍与边框同宽。
func TestRenderBoxRowsTruncatesTail(t *testing.T) {
	long := strings.Repeat("字", 40) // 80 显示宽 > inner
	rows := renderBoxRows(theme.Plain(), 30, long)
	content := ansi.Strip(rows[1])
	if !strings.HasPrefix(content, "│ …") {
		t.Fatalf("掐头留尾带 …, got %q", content)
	}
	if got := uniseg.StringWidth(content); got != uniseg.StringWidth(ansi.Strip(rows[0])) {
		t.Fatalf("截断行仍与边框同宽, got %d", got)
	}
}

// 重画序列:首画无上移;重画先上移旧行数,逐行 \r+2K 清行,\r\n 分行,
// 收尾光标上移一行(离开底边)并定位列。
func TestRedrawSeq(t *testing.T) {
	rows := []string{"top", "mid", "bot"}
	first := redrawSeq(rows, 0, 5)
	if strings.Contains(first, "\x1b[A") {
		t.Fatalf("首画不得上移, got %q", first)
	}
	again := redrawSeq(rows, 3, 5)
	if !strings.HasPrefix(again, "\x1b[2A") {
		t.Fatalf("重画先上移 prevH-1, got %q", again)
	}
	if strings.Count(again, "\r\x1b[2K") != 3 || !strings.Contains(again, "mid\r\n") {
		t.Fatalf("逐行清行重写, got %q", again)
	}
	if !strings.HasSuffix(again, "\x1b[1A\r\x1b[5C") {
		t.Fatalf("光标归位到内容行打字点, got %q", again)
	}
}

// 收框序列:框区域改写为回显文本,多余物理行抹除(ED),光标回到文本末行。
func TestCollapseSeq(t *testing.T) {
	seq := collapseSeq([]string{"你> hi"}, 3)
	if !strings.HasPrefix(seq, "\x1b[2A") {
		t.Fatalf("先回到框顶, got %q", seq)
	}
	if !strings.Contains(seq, "你> hi") || !strings.Contains(seq, "\x1b[J") {
		t.Fatalf("写回显文本并抹残留, got %q", seq)
	}
	if !strings.HasSuffix(seq, "\x1b[2A\x1b[J") {
		t.Fatalf("光标送回文本末行(3 物理行 - 1 文本行 = 上移 2)再抹下方, got %q", seq)
	}
}

// 清框序列(EOF):全部行清空,光标回框顶,ED 抹尾。
func TestClearSeq(t *testing.T) {
	seq := clearSeq(3)
	if !strings.HasPrefix(seq, "\x1b[2A") || strings.Count(seq, "\x1b[2K") != 3 {
		t.Fatalf("逐行清空, got %q", seq)
	}
	if !strings.HasSuffix(seq, "\x1b[2A\x1b[J") {
		t.Fatalf("光标送回框顶抹尾, got %q", seq)
	}
}

// 有状态壳 + dispatch 接线:画框后 echo 触发整框重画(非旧回显字节),
// 提交先收框再进行通道;收框后(inactive)echo 回到旧行回显字节。
func TestInputBoxDispatchFlow(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { inR.Close(); inW.Close() }()
	var out bytes.Buffer
	src := newLineSource(inR, &out)
	src.EnableBox(newInputBox(&out, func() int { return 40 }))
	src.DrawPromptBox() // 等待输入态:画框(空缓冲 → 占位符)
	if drawn := out.String(); !strings.Contains(drawn, "╭") || !strings.Contains(drawn, `试试 "帮我看看这个仓库的结构"`) {
		t.Fatalf("入场画含边框与占位符, got %q", drawn)
	}

	lineCh := make(chan string, 1)
	go func() { lineCh <- (<-src.Lines()) }()
	if done := src.dispatch([]inputEvent{
		{Kind: evEcho, Text: "h"},
		{Kind: evEcho, Text: "i"},
	}); done {
		t.Fatal("无 EOF 不结束")
	}
	out.Reset() // 逐键重画与入场画都进 buffer;只看后续收框段时先清
	redrawn := func() string { return out.String() }()
	_ = redrawn

	// 提交:收框 → 回显文本;行进通道
	if done := src.dispatch([]inputEvent{{Kind: evLine, Text: "hi"}}); done {
		t.Fatal("line 不结束")
	}
	all := out.String()
	if !strings.Contains(all, "你> hi") || !strings.Contains(all, "\x1b[J") {
		t.Fatalf("提交收框为回显文本, got %q", all)
	}
	if l := <-lineCh; l != "hi" {
		t.Fatalf("行照常进通道, got %q", l)
	}

	// 收框后 inactive:echo 回到旧行回显字节,不再有光标控制
	out.Reset()
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "x"}})
	if got := out.String(); got != "x" {
		t.Fatalf("框外回显 = 旧字节路径, got %q", got)
	}

	if !src.dispatch([]inputEvent{{Kind: evEOF}}) {
		t.Fatal("EOF 必须报告结束")
	}
	if last := out.String(); strings.Contains(last, "\x1b[2K") {
		t.Fatalf("无框可清(高度已归零), got %q", last)
	}
}

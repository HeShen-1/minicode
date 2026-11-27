package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 菜单从 5 行收起后,旧行必须被整段清掉,不能留下 /compact 之类的残影。
func TestAltMenuShrinkLeavesNoStaleRows(t *testing.T) {
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.trans = newTranscript(&buf, b.alt.regionTop(), b.alt.regionBottom())
	b.vis = 7 // alt 模式:菜单预算 5 行
	b.DrawPrompt(theme.Spectrum(), "/")
	if !strings.Contains(ansi.Strip(buf.String()), "/new 开新会话") {
		t.Fatalf("斜杠菜单应出现: %q", ansi.Strip(buf.String()))
	}

	buf.Reset()
	b.Redraw("") // 删掉 "/",菜单收起
	got := buf.String()
	if strings.Contains(ansi.Strip(got), "/new 开新会话") {
		t.Fatalf("菜单收起后不该有残影: %q", ansi.Strip(got))
	}
	for r := b.alt.regionBottom() + 1; r <= b.alt.height; r++ {
		if !strings.Contains(got, clearRow(r)) {
			t.Fatalf("底部第 %d 行未被清掉: %q", r, got)
		}
	}
}

func TestAltGeometry(t *testing.T) {
	if usableAlt(10) {
		t.Fatal("10 行太矮,不该切固定布局")
	}
	if !usableAlt(30) {
		t.Fatal("30 行应可切固定布局")
	}
	l := altLayout{height: 30, width: 100}
	if l.regionTop() != 2 || l.regionBottom() != 21 {
		t.Fatalf("滚动区几何错: top=%d bottom=%d", l.regionTop(), l.regionBottom())
	}
	if !strings.Contains(l.setup(), "\x1b[2;21r") {
		t.Fatalf("setup 应设滚动区: %q", l.setup())
	}
}

// alt 模式下输入框底对齐、光标落在内容行;提交后回显打进滚动区末行。
func TestAltComposerDrawAndCollapse(t *testing.T) {
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.trans = newTranscript(&buf, b.alt.regionTop(), b.alt.regionBottom())
	b.DrawPrompt(theme.Plain(), "hi")
	got := buf.String()
	// 空/单行缓冲 = 顶边+内容+底边 3 行 → 底对齐在 28..30 行。
	if !strings.Contains(got, at(28, 1)) || !strings.Contains(got, at(30, 1)) {
		t.Fatalf("输入框应底对齐在 28..30 行: %q", got)
	}
	// plain 无键位行(字节契约):3 行框,内容行仍在 29,与历史输出一致。
	if !strings.Contains(got, at(29, cursorCol(theme.Plain(), "hi", 76)+1)) {
		t.Fatalf("光标应落在内容行打字点: %q", got)
	}

	buf.Reset()
	b.Collapse("hi")
	collapsed := buf.String()
	if !strings.Contains(collapsed, at(2, 1)) { // transcript 当前行 = header 下方
		t.Fatalf("回显应从 header 下方起: %q", collapsed)
	}
	if !strings.Contains(ansi.Strip(collapsed), "> hi\n") {
		t.Fatalf("回显应有 prompt 且以换行收尾(触发滚动): %q", collapsed)
	}
	if b.active || b.height != 0 {
		t.Fatal("Collapse 后框应复位")
	}

	// 选择器二次确认:收框但不回显,光标回 transcript 当前行。
	buf.Reset()
	b.DrawPrompt(theme.Plain(), "/model")
	buf.Reset()
	b.CollapseQuiet()
	q := ansi.Strip(buf.String())
	if strings.Contains(q, "> ") {
		t.Fatalf("CollapseQuiet 不该回显命令: %q", q)
	}
	if !strings.Contains(buf.String(), b.trans.seek()) {
		t.Fatalf("CollapseQuiet 应回 transcript 当前行: %q", buf.String())
	}
}

// KeepBox(用户 2026-11-24 定:提交后框留在屏上,agent 干活期间可预打字):
// 回显进 transcript、框 active 保持、缓冲清空重画、层状态复位。
func TestAltComposerKeepBox(t *testing.T) {
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.trans = newTranscript(&buf, b.alt.regionTop(), b.alt.regionBottom())
	b.DrawPrompt(theme.Plain(), "hello")
	buf.Reset()
	b.menuSel = 2
	b.menuClosed = true
	b.KeepBox("hello")
	got := buf.String()
	if !strings.Contains(ansi.Strip(got), "> hello\n") {
		t.Fatalf("回显应打进 transcript: %q", got)
	}
	if !b.active {
		t.Fatal("KeepBox 后框应保持 active")
	}
	if b.menuSel != 0 || b.menuClosed {
		t.Fatal("KeepBox 应复位菜单层状态")
	}
	// 框仍在底部保留区(底对齐 28..30),且内容行为空(占位符)
	if !strings.Contains(got, at(28, 1)) || !strings.Contains(got, at(30, 1)) {
		t.Fatalf("空框应重画在底部保留区: %q", got)
	}
	if strings.Contains(ansi.Strip(got), "> hello\n│") {
		t.Fatalf("框内不该残留已提交文本: %q", got)
	}
	// 后续 Redraw 可用(预打字)
	buf.Reset()
	b.Redraw("next", 4)
	if !strings.Contains(buf.String(), "next") {
		t.Fatalf("框常驻后应可继续重画: %q", buf.String())
	}
	// line-mode(alt==nil)退回 Collapse 语义
	b2 := newInputBox(&buf, func() int { return 80 })
	b2.DrawPrompt(theme.Plain(), "x")
	b2.KeepBox("x")
	if b2.active {
		t.Fatal("line-mode KeepBox 应收框")
	}
}

// 框常驻时队列预览随框重画(整区清行后不丢)。
func TestAltQueueSurvivesRedraw(t *testing.T) {
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.DrawPrompt(theme.Plain(), "")
	buf.Reset()
	b.ShowQueue([]string{"first", "second"}, 0)
	// #65:队列行把语义说清——已排队、本轮结束后按序发送。
	if got := ansi.Strip(buf.String()); !strings.Contains(got, "已排队 2 条") || !strings.Contains(got, "本轮结束后按序发送") {
		t.Fatalf("队列行应显示并说明何时发送: %q", got)
	}
	buf.Reset()
	b.Redraw("typing", 6)
	if !strings.Contains(ansi.Strip(buf.String()), "已排队") {
		t.Fatalf("重画框后队列行不应消失: %q", buf.String())
	}
	buf.Reset()
	b.ShowQueue(nil, 0)
	if strings.Contains(ansi.Strip(buf.String()), "已排队") {
		t.Fatalf("清队列后不该残留: %q", buf.String())
	}
}

// 回看中(offset>0)提交:KeepBox / Collapse / CollapseQuiet 的回显只记账不写屏,
// 账本仍含回显,归位后可见。否则提交时会盖掉用户正在看的历史。
func TestAltComposerSubmitWhileScrollback(t *testing.T) {
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.trans = newTranscript(&buf, b.alt.regionTop(), b.alt.regionBottom())
	// alt 区高 19 行,须写满超过一屏才能进入回看态
	for i := 1; i <= 30; i++ {
		fmt.Fprint(b.trans.writer(), fmt.Sprintf("line-%02d\n", i))
	}
	b.trans.scrollBy(-1)
	if b.trans.offset <= 0 {
		t.Fatalf("应在回看态, offset=%d", b.trans.offset)
	}
	b.DrawPrompt(theme.Plain(), "submitted-while-browsing")
	buf.Reset()
	b.KeepBox("submitted-while-browsing")
	if got := buf.String(); got != "" {
		t.Fatalf("KeepBox 回看中不得写屏: %q", got)
	}
	if !b.active {
		t.Fatal("KeepBox 后框应保持 active")
	}
	// 预打字后收框:同样不写屏
	b.Redraw("second", 6)
	buf.Reset()
	b.Collapse("second")
	if got := buf.String(); got != "" {
		t.Fatalf("Collapse 回看中不得写屏: %q", got)
	}
	if b.active {
		t.Fatal("Collapse 后框应复位")
	}
	// CollapseQuiet 回看中不 seek
	b.DrawPrompt(theme.Plain(), "/model")
	buf.Reset()
	b.trans.scrollBy(-1)
	b.CollapseQuiet()
	if got := buf.String(); got != "" {
		t.Fatalf("CollapseQuiet 回看中不得写屏: %q", got)
	}

	b.trans.live()
	view := ansi.Strip(strings.Join(b.trans.view(80), "\n"))
	for _, want := range []string{"submitted-while-browsing", "second"} {
		if !strings.Contains(view, want) {
			t.Fatalf("归位后视图应含 %q: %q", want, view)
		}
	}
}

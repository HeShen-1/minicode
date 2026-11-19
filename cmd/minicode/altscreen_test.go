package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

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

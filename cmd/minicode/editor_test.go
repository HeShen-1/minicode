package main

import (
	"strings"
	"testing"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

func TestEditBufferCursorEditing(t *testing.T) {
	var b editBuffer
	b.Insert("hlo")
	b.MoveLeft()
	b.MoveLeft()
	b.Insert("el")
	if b.Text() != "hello" {
		t.Fatalf("光标处插入, got %q", b.Text())
	}
	if b.Cursor() != 3 {
		t.Fatalf("插入后光标应在插入文本之后, got %d", b.Cursor())
	}
	if !b.Backspace() || b.Text() != "helo" {
		t.Fatalf("退格删光标前一个 rune, got %q", b.Text())
	}
	b.MoveRight()
	if !b.Delete() {
		t.Fatal("Delete 应删光标后一个 rune")
	}
	if b.Text() != "hel" {
		t.Fatalf("Delete 后, got %q", b.Text())
	}
	b.MoveEnd()
	b.Insert("\nworld")
	if !b.MoveHome() || b.Cursor() != 4 {
		t.Fatalf("Home 应到当前逻辑行行首, got %d", b.Cursor())
	}
	if !b.MoveEnd() || b.Cursor() != len([]rune("hel\nworld")) {
		t.Fatalf("End 应到当前逻辑行行尾, got %d", b.Cursor())
	}
}

func TestEditBufferVerticalMovementKeepsColumn(t *testing.T) {
	var b editBuffer
	b.Insert("abcde\nxy\nuvw")
	b.SetText(b.Text(), 4) // 首行 'e' 前
	b.MoveVert(1)          // 下行只有 2 列:夹到行尾
	if b.Text()[b.Cursor()] != '\n' {
		t.Fatalf("下行夹到行尾, got cur=%d text=%q", b.Cursor(), b.Text())
	}
	b.MoveVert(1)
	if b.Text()[b.Cursor()] != 'w' { // 第三行取第 4 列之前
		t.Fatalf("再下行按列落位, got cur=%d", b.Cursor())
	}
	if b.MoveVert(1) {
		t.Fatal("末行再下移应返回 false,把 ↑↓ 让给历史")
	}
}

func TestEditBufferKillOps(t *testing.T) {
	var b editBuffer
	b.Insert("one two three")
	b.MoveEnd()
	if !b.KillWord() || b.Text() != "one two " {
		t.Fatalf("Ctrl-W 删前一个词, got %q", b.Text())
	}
	b.Insert("three")
	b.MoveLeft()
	b.KillToEnd()
	if b.Text() != "one two thre" {
		t.Fatalf("Ctrl-K 删到行尾, got %q", b.Text())
	}
	b.KillToStart()
	if b.Text() != "" || b.Cursor() != 0 {
		t.Fatalf("Ctrl-U 删到行首, got %q cur=%d", b.Text(), b.Cursor())
	}
}

func TestLayoutEditSoftWrapWideRunes(t *testing.T) {
	th := theme.Plain() // prompt "> ", 宽 2
	text := "字字字字字"     // 每字 2 列,inner=10 → 首行 4 字(2+8),续行缩进 2 + 4 字
	lay := layoutEdit(th, 10, text, len([]rune(text)))
	if len(lay.rows) != 2 {
		t.Fatalf("宽字符不劈开, 应折成 2 行, got %d: %+v", len(lay.rows), lay.rows)
	}
	if !lay.rows[0].prompt || lay.rows[1].prompt {
		t.Fatalf("首行提示词、续行缩进, got %+v", lay.rows)
	}
	if lay.curRow != 1 || lay.curCol != 4 {
		t.Fatalf("光标应落在续行第 4 显示列(2 缩进+2 字), got row=%d col=%d", lay.curRow, lay.curCol)
	}
}

func TestLayoutEditCursorMidBuffer(t *testing.T) {
	th := theme.Plain()
	text := "abcdef"
	lay := layoutEdit(th, 6, text, 2) // 首行能放 4 列内容,光标在第 3 列
	if lay.curRow != 0 || lay.curCol != 2+2 {
		t.Fatalf("光标应停在首行第 2+2 列, got row=%d col=%d", lay.curRow, lay.curCol)
	}
}

func TestLayoutEditNewlinesIndent(t *testing.T) {
	th := theme.Plain()
	lay := layoutEdit(th, 20, "a\nb", 3)
	if len(lay.rows) != 2 {
		t.Fatalf("逻辑换行成两行, got %+v", lay.rows)
	}
	if lay.rows[1].text != "  b" || lay.rows[1].prompt {
		t.Fatalf("续行缩进对齐提示词, got %q", lay.rows[1].text)
	}
}

// tui.FitHeadANSI 按可见宽度截断:SGR 不计宽、序列不劈开、截断后复位样式。
func TestFitHeadANSIWidthAndReset(t *testing.T) {
	styled := "\x1b[31mabcdef\x1b[0m"
	got := tui.FitHeadANSI(styled, 4)
	if plain := tui.Strip(got); plain != "abc…" {
		t.Fatalf("可见文本应为 abc…, got %q", plain)
	}
	if !strings.HasPrefix(got, "\x1b[31m") || !strings.HasSuffix(got, "\x1b[0m") {
		t.Fatalf("SGR 应保留并在截断处复位, got %q", got)
	}
	if w := uniseg.StringWidth(tui.Strip(got)); w != 4 {
		t.Fatalf("截断后宽度应为 4, got %d", w)
	}
	if short := "\x1b[32mok\x1b[0m"; tui.FitHeadANSI(short, 10) != short {
		t.Fatal("放得下就应逐字节原样返回")
	}
}

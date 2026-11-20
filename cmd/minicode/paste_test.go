package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 折叠阈值:默认 5 行(0 关闭),末尾 \n 不算多一行(#40)。
func TestShouldFoldPaste(t *testing.T) {
	if pasteLineCount("a\nb\nc\nd\ne") != 5 {
		t.Fatal("5 行内容")
	}
	if pasteLineCount("a\nb\nc\nd\ne\n") != 5 {
		t.Fatal("末尾 \n 不该算第 6 行")
	}
	if !shouldFoldPaste("1\n2\n3\n4\n5", 5) {
		t.Fatal("达到阈值应折叠")
	}
	if shouldFoldPaste("1\n2\n3\n4", 5) {
		t.Fatal("不足阈值不折叠")
	}
	if shouldFoldPaste("1\n2\n3\n4\n5", 0) {
		t.Fatal("阈值 0 关闭折叠")
	}
}

// 粘贴 chip 编号递增,缓冲清空后重置(#40)。
func TestPasteChipNumbering(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	big := "1\n2\n3\n4\n5"
	feedAll(t, p, pasteStart+big+pasteEnd)
	feedAll(t, p, "x")
	feedAll(t, p, pasteStart+big+pasteEnd)

	view, _ := p.View()
	if !strings.Contains(view, "[Pasted #1 · 5 行 · 9 字]") ||
		!strings.Contains(view, "[Pasted #2 · 5 行 · 9 字]") {
		t.Fatalf("编号应递增, got %q", view)
	}
	// 原文完整还原:两块各 9 字 + 中间 x。
	if got, want := p.Text(), big+"x"+big; got != want {
		t.Fatalf("原文还原错, got %q want %q", got, want)
	}

	p.ClearBuffer()
	view, _ = p.View()
	if view != "" || strings.Contains(view, "[Pasted #2") {
		t.Fatalf("清空后编号应重置, got %q", view)
	}
	feedAll(t, p, pasteStart+big+pasteEnd)
	view, _ = p.View()
	if !strings.Contains(view, "[Pasted #1") {
		t.Fatalf("清空后应从 #1 重来, got %q", view)
	}
}

// chip 是原子段:光标一步跳过,Backspace/Delete 整体删除(#40)。
func TestPasteChipAtomicEditing(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	feedAll(t, p, pasteStart+"1\n2\n3\n4\n5"+pasteEnd)
	feedAll(t, p, "ab")

	if p.Cursor() != 3 { // 1 个 chip rune + 末尾 "ab" 2 字
		t.Fatalf("cursor, got %d", p.Cursor())
	}

	// Backspace 先删 b、再删 a,第三步整块删 chip(而不是一个 rune 一个 rune)。
	feedAll(t, p, "\x7f\x7f")
	if got, _ := p.View(); !strings.Contains(got, "[Pasted #1") {
		t.Fatalf("删普通字不该动 chip, got %q", got)
	}
	feedAll(t, p, "\x7f")
	if got, _ := p.View(); got != "" || p.Text() != "" {
		t.Fatalf("第三次退格应整块删 chip, got view=%q raw=%q", got, p.Text())
	}
}

// 提交事件携带完整原文(发模型/落盘)与折叠展示(回显)两份(#40)。
func TestPasteSubmitCarriesRawAndDisplay(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	big := "a\nb\nc\nd\ne"
	feedAll(t, p, pasteStart+big+pasteEnd)
	evs := feedAll(t, p, "\r")
	if len(evs) != 1 || evs[0].Kind != evLine {
		t.Fatalf("want one evLine, got %+v", evs)
	}
	if evs[0].Text != big {
		t.Fatalf("Text 应是完整原文, got %q", evs[0].Text)
	}
	if !strings.Contains(evs[0].Display, "[Pasted #1") {
		t.Fatalf("Display 应是折叠 chip, got %q", evs[0].Display)
	}
}

// 行尾 \ + Enter 续行吃掉 \;行中间 \ 是普通字符(#40)。
func TestBackslashContinuation(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	feedAll(t, p, "hello\\")
	feedAll(t, p, "\r")
	if got := p.Text(); got != "hello\n" {
		t.Fatalf("行尾 \\+Enter 应续行, got %q", got)
	}
	// 行中间 \:后面还有字,Enter 正常提交,\ 留在原文里。
	p = newInputParser()
	if got := lines(feedAll(t, p, "a\\b\r")); !reflect.DeepEqual(got, []string{"a\\b"}) {
		t.Fatalf("行中间 \\ 应是普通字符, got %v", got)
	}
}

// plain TTY 的 chip 标签套 faint(#40);其他主题用 Faint 色,不误伤普通字。
func TestStyleChipLabels(t *testing.T) {
	plain := theme.Plain()
	got := styleChipLabels("x[Pasted #1 · 5 行 · 9 字]y", plain)
	if !strings.Contains(got, "\x1b[2m") || !strings.Contains(got, "[Pasted #1") {
		t.Fatalf("plain chip 应 faint, got %q", got)
	}
	if !strings.HasPrefix(got, "x") || !strings.HasSuffix(got, "y") {
		t.Fatalf("不该给普通字上色, got %q", got)
	}
}

// 折叠关闭(阈值 0)时粘贴原文逐字进缓冲,事件流不含 chip(#40)。
func TestPasteFoldDisabled(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	p.SetPasteFoldMin(0)
	big := "1\n2\n3\n4\n5"
	evs := feedAll(t, p, pasteStart+big+pasteEnd)
	if p.Text() != big {
		t.Fatalf("关闭折叠应保留原文, got %q", p.Text())
	}
	for _, e := range evs {
		if strings.Contains(e.Text, "Pasted") {
			t.Fatalf("关闭折叠不该有 chip, got %+v", evs)
		}
	}
}

func TestPasteLineCountAndLabelShape(t *testing.T) {
	chip := pasteChip{num: 3, text: "一\n二\n三"}
	if got, want := chip.label(), "[Pasted #3 · 3 行 · 5 字]"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if !reflect.DeepEqual([]int{pasteLineCount(""), pasteLineCount("x")}, []int{0, 1}) {
		t.Fatal("边界行数")
	}
}

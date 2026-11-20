package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 词移动/删词(#45):ASCII 按词,CJK 逐字,标点/空格是分隔。
func TestWordEditing(t *testing.T) {
	b := &editBuffer{}
	b.SetText("foo bar baz", -1)
	if !b.WordLeft() || b.Cursor() != 8 {
		t.Fatalf("WordLeft, got %d", b.Cursor())
	}
	if !b.WordRight() || b.Cursor() != 11 {
		t.Fatalf("WordRight, got %d", b.Cursor())
	}
	b.SetText("hello world", -1)
	b.MoveHome()
	if !b.DeleteWordRight() || b.Text() != " world" {
		t.Fatalf("Alt+D, got %q", b.Text())
	}
	b.SetText("one two", -1)
	if !b.DeleteWordLeft() || b.Text() != "one " {
		t.Fatalf("Alt+Backspace, got %q", b.Text())
	}
	// CJK 逐字词界。
	b = &editBuffer{}
	b.SetText("你好世界", -1)
	if !b.WordLeft() || b.Cursor() != 3 {
		t.Fatalf("CJK WordLeft 应退一个字, got %d", b.Cursor())
	}
	// CJK 删词与词移动同区间(评审 P1):不再把中文当分隔符一路吃到行尾。
	b.SetText("修复这个 bug", -1)
	b.MoveHome()
	if !b.DeleteWordRight() || b.Text() != "复这个 bug" {
		t.Fatalf("CJK Alt+D 应只删一个字, got %q", b.Text())
	}
	b.SetText("修复这个 bug", -1)
	if !b.DeleteWordLeft() || b.Text() != "修复这个 " {
		t.Fatalf("CJK Alt+Backspace 应只删「bug」, got %q", b.Text())
	}
}

// 撤销/重做栈(#45):深度 ≥50,打字/删词/折叠块/整块替换各一步。
func TestUndoRedo(t *testing.T) {
	b := &editBuffer{}
	for i := 0; i < 60; i++ {
		b.Insert("x")
	}
	for i := 0; i < 60; i++ {
		if !b.Undo() {
			t.Fatalf("第 %d 次撤销失败", i)
		}
	}
	if b.Text() != "" {
		t.Fatalf("撤销到底应空, got %q", b.Text())
	}
	for i := 0; i < 60; i++ {
		if !b.Redo() {
			t.Fatalf("第 %d 次重做失败", i)
		}
	}
	if b.Text() != strings.Repeat("x", 60) {
		t.Fatalf("重做应恢复, got %q", b.Text())
	}

	// 折叠块是一步撤销。
	b = &editBuffer{}
	chip := b.addChip("1\n2\n3\n4\n5")
	if chip.num != 1 || b.Text() != "1\n2\n3\n4\n5" {
		t.Fatalf("addChip, got %q", b.Text())
	}
	if !b.Undo() || b.Text() != "" {
		t.Fatalf("折叠块应一步撤销, got %q", b.Text())
	}

	// 外部编辑器整块替换是一步撤销(SetText 自带 snapshot)。
	b = &editBuffer{}
	b.Insert("old")
	b.SetText("line1\nline2", -1)
	if !b.Undo() || b.Text() != "old" {
		t.Fatalf("整块替换应一步撤销, got %q", b.Text())
	}
}

// 解析器新键事件(#45)。
func TestParserEditorKeys(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	p.buf.Insert("one two")
	evs := feedAll(t, p, "\x1bb") // Alt+B
	if len(evs) != 1 || evs[0].Kind != evWordLeft {
		t.Fatalf("Alt+B, got %+v", evs)
	}
	if evs := feedAll(t, p, "\x1bf"); len(evs) != 1 || evs[0].Kind != evWordRight {
		t.Fatalf("Alt+F, got %+v", evs)
	}
	if evs := feedAll(t, p, "\x1bd"); len(evs) != 1 || evs[0].Kind != evWordDelete {
		t.Fatalf("Alt+D, got %+v", evs)
	}
	if evs := feedAll(t, p, "\x1b\x7f"); len(evs) != 1 || evs[0].Kind != evWordBackspace {
		t.Fatalf("Alt+Backspace, got %+v", evs)
	}
	if evs := feedAll(t, p, "\x1f"); len(evs) != 1 || evs[0].Kind != evUndo {
		t.Fatalf("Ctrl-/, got %+v", evs)
	}
	if evs := feedAll(t, p, "\x1b/"); len(evs) != 1 || evs[0].Kind != evRedo {
		t.Fatalf("Alt+/, got %+v", evs)
	}
	if evs := feedAll(t, p, "\x07"); len(evs) != 1 || evs[0].Kind != evEditor {
		t.Fatalf("Ctrl-G, got %+v", evs)
	}
}

// Ctrl-G 外部编辑器:成功整块替换;缺 $EDITOR 原缓冲保留(#45)。
func TestOpenInputEditor(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fake-editor.sh")
	os.WriteFile(script, []byte("#!/bin/sh\nprintf 'new\\ncontent' > \"$1\"\n"), 0o755)
	t.Setenv("EDITOR", script)

	var out bytes.Buffer
	content, ok := openInputEditor("old", &out)
	if !ok || content != "new\ncontent" {
		t.Fatalf("编辑器替换, got %q ok=%v err=%q", content, ok, out.String())
	}

	// 非零退出保留原缓冲。
	os.WriteFile(script, []byte("#!/bin/sh\nexit 3\n"), 0o755)
	out.Reset()
	if content, ok := openInputEditor("old", &out); ok || content != "" {
		t.Fatalf("非零退出应放弃, got %q ok=%v", content, ok)
	}
	if !strings.Contains(out.String(), "退出异常") {
		t.Fatalf("应提示退出异常, got %q", out.String())
	}

	// 缺 $EDITOR。
	t.Setenv("EDITOR", "")
	out.Reset()
	if content, ok := openInputEditor("old", &out); ok || content != "" || !strings.Contains(out.String(), "$EDITOR") {
		t.Fatalf("缺 EDITOR 应提示路径, got %q ok=%v msg=%q", content, ok, out.String())
	}
}

// 新键已登记进 #42 的单一事实来源。
func TestEditorKeysInKeyTable(t *testing.T) {
	joined := strings.Join(helpKeyLines(), "\n")
	for _, key := range []string{"Alt+B / Alt+F", "Alt+D / Alt+Backspace", "Ctrl-/ · Alt-/", "Ctrl-G"} {
		if !strings.Contains(joined, key) {
			t.Fatalf("键位表缺 %q", key)
		}
	}
}

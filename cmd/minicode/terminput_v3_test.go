package main

import "testing"

func kinds(evs []inputEvent) []evKind {
	out := make([]evKind, len(evs))
	for i, e := range evs {
		out[i] = e.Kind
	}
	return out
}

// 富编辑:方向/Home/End/Delete 以事件上报(光标移动由 lineSource 负责),
// 编辑后的插入仍落在缓冲光标处。
func TestParserRichCursorEditing(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	p.feed([]byte("abc"))
	evs := p.feed([]byte("\x1b[D"))
	if len(evs) != 1 || evs[0].Kind != evLeft {
		t.Fatalf("← 应出 evLeft, got %+v", evs)
	}
	p.buf.MoveLeft()
	p.buf.MoveLeft() // 模拟 dispatchArrow
	p.feed([]byte("X"))
	if p.Text() != "aXbc" || p.Cursor() != 2 {
		t.Fatalf("← + 插入应落在光标处, got %q cur=%d", p.Text(), p.Cursor())
	}
	if ev := p.feed([]byte("\x1b[H")); len(ev) != 1 || ev[0].Kind != evHome {
		t.Fatalf("Home 事件, got %+v", ev)
	}
	if ev := p.feed([]byte("\x1b[F")); len(ev) != 1 || ev[0].Kind != evEnd {
		t.Fatalf("End 事件, got %+v", ev)
	}
	if ev := p.feed([]byte("\x1b[3~")); len(ev) != 1 || ev[0].Kind != evDelete {
		t.Fatalf("Delete 事件, got %+v", ev)
	}
	p.buf.MoveHome()
	p.feed([]byte("\x04")) // Ctrl-D 非空 = 删字
	if p.Text() != "Xbc" {
		t.Fatalf("Ctrl-D 非空行应删光标处字符, got %q", p.Text())
	}
}

// Shift/Alt+Enter 家族统一变成缓冲内换行(富编辑)。
func TestParserMultilineKeys(t *testing.T) {
	cases := []string{
		"\x1b\r",        // Alt+Enter (ESC CR)
		"\x1b[13;2u",    // kitty Shift+Enter
		"\x1b[13;3u",    // kitty Alt+Enter
		"\x1b[27;2;13~", // xterm modifyOtherKeys Shift+Enter
		"\x1b[27;3;13~", // xterm modifyOtherKeys Alt+Enter
	}
	for _, seq := range cases {
		p := newInputParser()
		p.SetRich(true)
		p.feed([]byte("a"))
		p.feed([]byte(seq))
		p.feed([]byte("b"))
		if p.Text() != "a\nb" {
			t.Fatalf("%q 应插入换行, got %q", seq, p.Text())
		}
		if ev := p.feed([]byte("\r")); len(ev) != 1 || ev[0].Kind != evLine {
			t.Fatalf("多行后 ⏎ 仍应提交整块, got %+v", ev)
		}
	}
}

// Ctrl-R 搜索:可打印字符进搜索词,Ctrl-R 下一处,⏎ 采用,Esc 取消。
func TestParserSearchMode(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	p.feed([]byte("draft"))
	p.StartSearch()
	evs := p.feed([]byte("foo"))
	if len(evs) != 3 || evs[0].Kind != evSearchQuery || evs[2].Text != "foo" {
		t.Fatalf("搜索词逐字符上报, got %+v", evs)
	}
	if ev := p.feed([]byte("\x12")); len(ev) != 1 || ev[0].Kind != evSearchNext {
		t.Fatalf("Ctrl-R 应继续向更旧跳, got %+v", ev)
	}
	if ev := p.feed([]byte("\r")); len(ev) != 1 || ev[0].Kind != evSearchAccept {
		t.Fatalf("⏎ 采用搜索, got %+v", ev)
	}
	p.StartSearch()
	if ev := p.feed([]byte("\x1b")); len(ev) != 0 {
		t.Fatalf("孤立 Esc 等限期判定, got %+v", ev)
	}
	if !p.EscArmed() {
		t.Fatal("孤立 Esc 应置位")
	}
	if ev := p.TakeEsc(); ev == nil || ev.Kind != evSearchCancel {
		t.Fatalf("Esc 取消搜索, got %+v", ev)
	}
}

// 权限模态:可打印键出 evKey 不进缓冲,⏎ 出 evLine,Esc 拒绝。
func TestParserModalKeys(t *testing.T) {
	p := newInputParser()
	p.SetModal(true)
	p.feed([]byte("abc"))
	if p.Text() != "" {
		t.Fatalf("模态按键不得进编辑缓冲, got %q", p.Text())
	}
	evs := p.feed([]byte("y"))
	if len(evs) != 1 || evs[0].Kind != evKey || evs[0].Text != "y" {
		t.Fatalf("y 应作为模态键, got %+v", evs)
	}
	if ev := p.feed([]byte("\r")); len(ev) != 1 || ev[0].Kind != evLine {
		t.Fatalf("⏎ 确认, got %+v", ev)
	}
}

func TestParserCtrlOInBothModes(t *testing.T) {
	for _, rich := range []bool{false, true} {
		p := newInputParser()
		p.SetRich(rich)
		if ev := p.feed([]byte("\x0f")); len(ev) != 1 || ev[0].Kind != evCtrlO {
			t.Fatalf("rich=%v Ctrl-O 应出展开事件, got %+v", rich, ev)
		}
	}
}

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

// kitty disambiguate 开启后 Esc/Ctrl/Alt 组合以 CSI u 形式到达(评审修复):
// 主屏 line-mode 的 Esc、Ctrl+C/L、Alt+B/F/D、Alt+Backspace 在 kitty/ghostty/
// wezterm/foot/iTerm2 里此前全部静默失效。逐组验证与裸字节同一套事件词汇。
func TestParserKittyCSIuKeys(t *testing.T) {
	cases := []struct {
		seq  string
		want evKind
	}{
		{"\x1b[27u", evEsc},           // Esc 键
		{"\x1b[27;1u", evEsc},         // Esc 键(显式无修饰)
		{"\x1b[99;5u", evCtrlC},       // Ctrl+C
		{"\x1b[108;5u", evCtrlL},      // Ctrl+L
		{"\x1b[103;5u", evEditor},     // Ctrl+G
		{"\x1b[47;5u", evUndo},        // Ctrl+/
		{"\x1b[98;3u", evWordLeft},    // Alt+B
		{"\x1b[102;3u", evWordRight},  // Alt+F
		{"\x1b[100;3u", evWordDelete}, // Alt+D
		{"\x1b[127;3u", evWordBackspace},
		{"\x1b[47;3u", evRedo},    // Alt+/
		{"\x1b[9;2u", evShiftTab}, // Shift+Tab
		// xterm modifyOtherKeys 全局模式的等价形式
		{"\x1b[27;3;98~", evWordLeft}, // Alt+B
		{"\x1b[27;5;99~", evCtrlC},    // Ctrl+C
		{"\x1b[27;3;127~", evWordBackspace},
	}
	for _, c := range cases {
		p := newInputParser()
		p.SetRich(true)
		evs := p.feed([]byte(c.seq))
		if len(evs) != 1 || evs[0].Kind != c.want {
			t.Fatalf("%q 应出 %v, got %+v", c.seq, c.want, evs)
		}
	}
	// 无绑定组合整段吞掉,不留半截序列污染后续输入。
	p := newInputParser()
	p.SetRich(true)
	evs := p.feed([]byte("\x1b[97;6u")) // Ctrl+Shift+A:无绑定
	if len(evs) != 0 {
		t.Fatalf("无绑定组合应吞掉, got %+v", evs)
	}
	p.feed([]byte("ok"))
	if p.Text() != "ok" {
		t.Fatalf("吞掉后后续文本应正常, got %q", p.Text())
	}
}

// TestKittyModalAndSearchCancel:kitty 终端里模态/搜索的 Ctrl+C(CSI u 形式)
// 与 Esc 同义取消——裸 0x03 在 parser 层有同款翻译,两条到达路径必须一致。
func TestKittyModalAndSearchCancel(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	p.SetModal(true)
	evs := p.feed([]byte("\x1b[99;5u"))
	if len(evs) != 1 || evs[0].Kind != evEsc {
		t.Fatalf("模态里 CSI u Ctrl+C 应译成 evEsc, got %+v", evs)
	}

	q := newInputParser()
	q.SetRich(true)
	q.StartSearch()
	evs = q.feed([]byte("\x1b[99;5u"))
	if len(evs) != 1 || evs[0].Kind != evSearchCancel {
		t.Fatalf("搜索里 CSI u Ctrl+C 应译成 evSearchCancel, got %+v", evs)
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

// 方向键在权限模态里必须照常出事件(dispatchPermission 靠 evUp/evDown 移动
// 选中项)。实机回归:stepModal 曾把 stepEscape 解析出的方向事件吞成 nil,
// 弹窗里 ↑↓←→ 全无反应,只有 y / Esc / ⏎ 有效。
func TestParserModalArrowKeys(t *testing.T) {
	p := newInputParser()
	p.SetModal(true)
	for _, c := range []struct {
		seq  string
		kind evKind
	}{
		{"\x1b[A", evUp}, {"\x1b[B", evDown}, {"\x1b[C", evRight}, {"\x1b[D", evLeft},
	} {
		evs := p.feed([]byte(c.seq))
		if len(evs) != 1 || evs[0].Kind != c.kind {
			t.Errorf("模态里 %q 应出 %v, got %+v", c.seq, c.kind, evs)
		}
	}
	if p.Text() != "" {
		t.Fatalf("方向键不得进编辑缓冲, got %q", p.Text())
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

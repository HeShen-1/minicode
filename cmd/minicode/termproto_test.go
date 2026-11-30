package main

import (
	"bytes"
	"strings"
	"testing"
)

// 开启/关闭序列的字节与幂等性:重复 Disable 只发一次关闭(#36)。
// 默认不想要鼠标:行模式启动时 Enable 不得带任何鼠标序列(#68)。
func TestTerminalProtocolBytesAndIdempotent(t *testing.T) {
	var buf bytes.Buffer
	p := newTerminalProtocol(&buf)
	p.Enable()
	p.Enable() // 重复开启不重复写
	if got := buf.String(); got != pasteEnable+kittyEnable+modifyEnable {
		t.Fatalf("开启序列错: %q", got)
	}
	buf.Reset()
	p.Disable()
	p.Disable() // 重复关闭不重复写
	if got := buf.String(); got != modifyDisable+kittyDisable+pasteDisable {
		t.Fatalf("关闭序列错: %q", got)
	}
}

// nil / 无 writer 的协议对象不得 panic(非 TTY 路径不构造,这里是防御)。
func TestTerminalProtocolNoop(t *testing.T) {
	var p *terminalProtocol
	p.Enable()
	p.Disable()
	p.SetMouse(true)
	newTerminalProtocol(nil).Enable()
	newTerminalProtocol(nil).SetMouse(true)
}

// $EDITOR 往返的协议让位(评审修复):Disable → Enable 必须能重新武装协议,
// 编辑器退出时自发关掉的 bracketed paste 由此恢复。kitty 栈 push/pop 平衡。
func TestTerminalProtocolRearmAfterEditor(t *testing.T) {
	var buf bytes.Buffer
	p := newTerminalProtocol(&buf)
	p.Enable()
	buf.Reset()
	p.Disable() // 让位给 $EDITOR
	p.Enable()  // 编辑器退出,重新武装
	if got := buf.String(); got != modifyDisable+kittyDisable+pasteDisable+pasteEnable+kittyEnable+modifyEnable {
		t.Fatalf("让位/重武装序列错: %q", got)
	}
}

// 鼠标追踪按布局开关且只发差量(#68):协议开着时翻转意愿只写鼠标那一段,
// 重复翻转同一值不写;协议没开着时翻转只记意愿、零字节。
func TestTerminalProtocolMouseFollowsLayout(t *testing.T) {
	var buf bytes.Buffer
	p := newTerminalProtocol(&buf)
	p.SetMouse(true) // 协议还没开:只记意愿
	if buf.Len() != 0 {
		t.Fatalf("协议未开时不得写字节, got %q", buf.String())
	}
	p.Enable()
	if got := buf.String(); got != pasteEnable+kittyEnable+modifyEnable+mouseEnable {
		t.Fatalf("固定布局下开启应带鼠标序列: %q", got)
	}
	buf.Reset()
	p.SetMouse(false) // 行模式
	if got := buf.String(); got != mouseDisable {
		t.Fatalf("只应发鼠标关闭: %q", got)
	}
	buf.Reset()
	p.SetMouse(false)
	p.SetMouse(true) // 回固定布局
	p.SetMouse(true)
	if got := buf.String(); got != mouseEnable {
		t.Fatalf("只应发一次鼠标开启(幂等): %q", got)
	}
	buf.Reset()
	p.SetMouse(false)
	p.Disable()
	p.Disable()
	if got := buf.String(); got != mouseDisable+modifyDisable+kittyDisable+pasteDisable {
		t.Fatalf("行模式退出不得再发鼠标关闭: %q", got)
	}
	buf.Reset()
	p.Enable() // 意愿仍是 false:重武装不带鼠标
	if got := buf.String(); got != pasteEnable+kittyEnable+modifyEnable {
		t.Fatalf("行模式重武装不得带鼠标序列: %q", got)
	}
}

// 固定布局下的 $EDITOR 让位往返:回来时鼠标随布局恢复,且关闭时带鼠标、
// 只发一次(#68 验收:外部编辑器 / 导出编辑器返回后状态与布局一致)。
func TestTerminalProtocolEditorRoundTripKeepsMouse(t *testing.T) {
	var buf bytes.Buffer
	p := newTerminalProtocol(&buf)
	p.SetMouse(true)
	p.Enable()
	buf.Reset()
	p.Disable()
	p.Enable()
	want := mouseDisable + modifyDisable + kittyDisable + pasteDisable + pasteEnable + kittyEnable + modifyEnable + mouseEnable
	if got := buf.String(); got != want {
		t.Fatalf("固定布局让位/重武装序列错: %q", got)
	}
	buf.Reset()
	p.Disable()
	p.Disable()
	if got, n := buf.String(), strings.Count(buf.String(), mouseDisable); n != 1 {
		t.Fatalf("退出应恰好发一次鼠标关闭: %q (%d)", got, n)
	}
}

// 多行粘贴整段进缓冲,内部换行不是 Enter;超长粘贴不丢字。
func TestPasteMultilineAndLarge(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	content := strings.Repeat("x", 100*1024) + "\nsecond\nthird"
	chunks := []string{pasteStart, content[:50], content[50:], pasteEnd}
	var got []inputEvent
	for _, c := range chunks {
		got = append(got, p.feed([]byte(c))...)
	}
	for _, ev := range got {
		if ev.Kind == evLine {
			t.Fatal("粘贴内部的换行不得触发提交")
		}
	}
	if text := p.Text(); text != content {
		t.Fatalf("100KB 粘贴应完整进缓冲, got %d/%d runes", len([]rune(text)), len([]rune(content)))
	}
}

// 粘贴内容里混入开始标记不破坏状态机。
func TestPasteEmbeddedStartMarker(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	evs := p.feed([]byte(pasteStart + "a" + pasteStart + "b\n" + pasteEnd))
	for _, ev := range evs {
		if ev.Kind == evLine {
			t.Fatal("粘贴态里的换行不得提交")
		}
	}
	if text := p.Text(); text != "ab\n" {
		t.Fatalf("嵌入标记应被剥掉且内容完整, got %q", text)
	}
}

// 增强键盘协议解析:Shift+Enter(kitty / modifyOtherKeys)插换行,不提交。
func TestEnhancedKeyboardNewline(t *testing.T) {
	for _, seq := range []string{"\x1b[13;2u", "\x1b[27;2;13~", "\x1b\r"} {
		p := newInputParser()
		p.SetRich(true)
		evs := p.feed([]byte(seq))
		if len(evs) != 1 || evs[0].Kind != evEcho || evs[0].Text != "\n" {
			t.Fatalf("%q 应产生换行事件, got %+v", seq, evs)
		}
	}
}

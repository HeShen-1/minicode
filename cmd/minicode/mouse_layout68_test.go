package main

// #68 鼠标上报跟随布局:固定布局开、行模式不开;全屏面板打开期间一律开。
// 断言的接缝是写向终端的字节——只数鼠标那一段序列(?1000/?1006),其余
// 协议序列不在此处钉死。

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
)

// mouseFixture 伪装 TTY 的最小装配:cbreak 还原桩 + 协议对象挂在行源上,
// 与 newLineSource 的 TTY 分支同构;尺寸钉死,几何可控。
type mouseFixture struct {
	buf  *bytes.Buffer
	src  *lineSource
	scr  *screen
	rs   *replScreen
	done func()
}

func newMouseFixture(t *testing.T, w, h int) *mouseFixture {
	t.Helper()
	in, err := os.OpenFile(os.DevNull, os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("打开 %s: %v", os.DevNull, err)
	}
	t.Cleanup(func() { _ = in.Close() })
	f := &mouseFixture{buf: &bytes.Buffer{}}
	// 钉颜色档:控制序列不被当非 TTY 剥掉。
	f.scr = newScreenProfile(f.buf, colorprofile.TrueColor)
	f.src = newLineSource(in, f.scr.writer(), true)
	f.src.restore = func() {} // 伪装 TTY(IsTTY = restore != nil)
	f.src.proto = newTerminalProtocol(f.scr.writer())
	f.src.proto.Enable() // 与生产 TTY 启动同序:协议先开,布局随后落定
	f.scr.proto = f.src.proto
	f.done = f.src.SetFixedSize(w, h)
	t.Cleanup(f.done)
	f.rs = newReplScreen(f.scr, f.src)
	f.rs.bx = newInputBox(f.buf, func() int { return w })
	return f
}

func (f *mouseFixture) mouseOn() int  { return strings.Count(f.buf.String(), mouseEnable) }
func (f *mouseFixture) mouseOff() int { return strings.Count(f.buf.String(), mouseDisable) }

// 行模式启动(终端太矮):协议开启序列里不得有任何鼠标字节。
func TestMouseOffInLineModeStart68(t *testing.T) {
	f := newMouseFixture(t, 80, 8)
	f.rs.start()
	if f.rs.inAlt() {
		t.Fatal("8 行应留在行模式")
	}
	got := f.buf.String()
	if strings.Contains(got, "?1000") || strings.Contains(got, "?1006") {
		t.Fatalf("行模式启动不得发鼠标序列: %q", got)
	}
	if !strings.Contains(got, pasteEnable) {
		t.Fatalf("paste 协议应照常开启: %q", got)
	}
}

// 固定布局启动只发一次鼠标开启;[` 灌回 scrollback(查看器 ExitAlt →
// leaveAlt)后发一次关闭,之后重复 publish 不再发。
func TestMouseFollowsFixedToLine68(t *testing.T) {
	f := newMouseFixture(t, 80, 24)
	f.rs.start()
	if !f.rs.inAlt() || f.mouseOn() != 1 || f.mouseOff() != 0 {
		t.Fatalf("固定布局启动应恰好开一次鼠标: on=%d off=%d", f.mouseOn(), f.mouseOff())
	}
	f.rs.publish() // 幂等:同一布局重复发布零字节
	if f.mouseOn() != 1 {
		t.Fatalf("重复 publish 不得重复开鼠标: %d", f.mouseOn())
	}
	f.scr.ExitAlt() // 查看器 `[` 的收尾顺序
	f.rs.leaveAlt()
	if f.rs.inAlt() || f.mouseOff() != 1 || f.mouseOn() != 1 {
		t.Fatalf("转行模式应恰好关一次鼠标: on=%d off=%d", f.mouseOn(), f.mouseOff())
	}
	f.rs.publish()
	if f.mouseOff() != 1 {
		t.Fatalf("行模式下重复 publish 不得重复关鼠标: %d", f.mouseOff())
	}
}

// 改窗在两种布局间来回:每次进出各发一次,不多不少。
func TestMouseFollowsResize68(t *testing.T) {
	f := newMouseFixture(t, 80, 8)
	f.rs.start()
	f.src.SetFixedSize(80, 24)
	f.rs.resize()
	if !f.rs.inAlt() || f.mouseOn() != 1 || f.mouseOff() != 0 {
		t.Fatalf("长成固定布局应开一次鼠标: on=%d off=%d", f.mouseOn(), f.mouseOff())
	}
	f.rs.resize() // 同尺寸再排一次:幂等
	if f.mouseOn() != 1 {
		t.Fatalf("固定布局内重排不得重复开鼠标: %d", f.mouseOn())
	}
	f.src.SetFixedSize(80, 10)
	f.rs.resize()
	if f.rs.inAlt() || f.mouseOff() != 1 {
		t.Fatalf("缩到行模式应关一次鼠标: off=%d", f.mouseOff())
	}
	f.rs.resize()
	if f.mouseOff() != 1 {
		t.Fatalf("行模式内重排不得重复关鼠标: %d", f.mouseOff())
	}
	f.src.SetFixedSize(80, 30)
	f.rs.resize()
	if !f.rs.inAlt() || f.mouseOn() != 2 {
		t.Fatalf("再次长成固定布局应再开一次: on=%d", f.mouseOn())
	}
}

// $EDITOR 往返(Ctrl-G / `v` 导出):协议 Disable → Enable 后鼠标按当前布局恢复。
func TestMouseAfterEditorRoundTrip68(t *testing.T) {
	// 行模式:往返字节里没有鼠标
	f := newMouseFixture(t, 80, 8)
	f.rs.start()
	f.buf.Reset()
	f.src.proto.Disable()
	f.src.proto.Enable()
	if got := f.buf.String(); strings.Contains(got, "?1000") || strings.Contains(got, "?1006") {
		t.Fatalf("行模式编辑器往返不得出现鼠标序列: %q", got)
	}
	// 固定布局:往返后鼠标回来,恰好一关一开
	g := newMouseFixture(t, 80, 24)
	g.rs.start()
	if g.mouseOn() != 1 {
		t.Fatalf("固定布局启动应开鼠标: %d", g.mouseOn())
	}
	g.buf.Reset()
	g.src.proto.Disable()
	g.src.proto.Enable()
	if g.mouseOff() != 1 || g.mouseOn() != 1 {
		t.Fatalf("编辑器往返应关一次再开一次: on=%d off=%d", g.mouseOn(), g.mouseOff())
	}
}

// 退出不残留:固定布局下 Teardown + Restore 只发一次鼠标关闭;行模式退出
// 从未开过,也就不发。重复收口不重复发。
func TestMouseTeardownOnce68(t *testing.T) {
	f := newMouseFixture(t, 80, 24)
	f.rs.start()
	f.scr.Teardown()
	f.src.Restore()
	if f.mouseOff() != 1 {
		t.Fatalf("固定布局退出应恰好关一次鼠标: %d", f.mouseOff())
	}
	f.scr.Teardown()
	f.src.Restore()
	if f.mouseOff() != 1 {
		t.Fatalf("重复收口不得重复关鼠标: %d", f.mouseOff())
	}

	g := newMouseFixture(t, 80, 8)
	g.rs.start()
	g.scr.Teardown()
	g.src.Restore()
	if g.mouseOn() != 0 || g.mouseOff() != 0 {
		t.Fatalf("行模式退出不该出现鼠标序列: on=%d off=%d", g.mouseOn(), g.mouseOff())
	}
	if !strings.Contains(g.buf.String(), pasteDisable) {
		t.Fatalf("paste 协议应照常关闭: %q", g.buf.String())
	}
}

// 非 TTY:没有协议对象,布局怎么落定、面板怎么进出都不写任何鼠标字节。
func TestMouseNonTTYZeroBytes68(t *testing.T) {
	f := newMouseFixture(t, 80, 24)
	f.src.restore = nil
	f.src.proto = nil
	f.scr.proto = nil
	f.buf.Reset()
	f.rs.start()
	f.scr.BeginFullscreen()
	f.scr.EndFullscreen()
	f.rs.resize()
	f.rs.leaveAlt()
	f.scr.Teardown()
	if got := f.buf.String(); strings.Contains(got, "?1000") || strings.Contains(got, "?1006") {
		t.Fatalf("非 TTY 不得写鼠标序列: %q", got)
	}
}

// 全屏面板从行模式打开(待办 / 键位 / diff 等都走 BeginFullscreen):面板在
// alt 里,不上报时终端把滚轮合成 ↑↓,所以打开期间要开、关闭回到行模式。
// 每次进出各一次;面板开着时布局重排不得把它关掉。
func TestMousePanelFromLineMode68(t *testing.T) {
	f := newMouseFixture(t, 80, 8)
	f.rs.start()
	f.scr.BeginFullscreen()
	if f.mouseOn() != 1 || f.mouseOff() != 0 {
		t.Fatalf("行模式打开面板应开一次鼠标: on=%d off=%d", f.mouseOn(), f.mouseOff())
	}
	f.rs.publish() // 面板期间的布局重排:意愿以面板为先
	f.rs.publish()
	if f.mouseOn() != 1 || f.mouseOff() != 0 {
		t.Fatalf("面板开着时重排不得改鼠标: on=%d off=%d", f.mouseOn(), f.mouseOff())
	}
	f.scr.EndFullscreen()
	if f.mouseOn() != 1 || f.mouseOff() != 1 {
		t.Fatalf("关闭面板应关一次鼠标: on=%d off=%d", f.mouseOn(), f.mouseOff())
	}
	f.scr.EndFullscreen() // 重复关闭:不重复发
	if f.mouseOff() != 1 {
		t.Fatalf("重复 EndFullscreen 不得重复关鼠标: %d", f.mouseOff())
	}
	f.scr.BeginFullscreen()
	f.scr.EndFullscreen()
	if f.mouseOn() != 2 || f.mouseOff() != 2 {
		t.Fatalf("再次进出面板应各再发一次: on=%d off=%d", f.mouseOn(), f.mouseOff())
	}
}

// 真实面板路径(runViewer:待办 / 键位 / 状态面板共用):行模式打开后
// 终端已收到鼠标开启,q 退出后收到一次关闭。
func TestMouseRealPanelFromLineMode68(t *testing.T) {
	f := newMouseFixture(t, 80, 8)
	f.rs.start()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runViewer(f.scr, f.src, []viewTab{{Name: "todo", Lines: []string{"a", "b", "c"}}}, 0)
	}()
	defer f.src.EndOverlay() // 失败路径上别把 overlay 路由留给后面的测试
	counts := func() (int, int) {
		f.scr.mu.Lock()
		defer f.scr.mu.Unlock()
		return f.mouseOn(), f.mouseOff()
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if on, _ := counts(); on == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("面板打开后应收到鼠标开启")
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.src.dispatch([]inputEvent{{Kind: evEcho, Text: "q"}})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("面板应退出")
	}
	if on, off := counts(); on != 1 || off != 1 {
		t.Fatalf("面板进出应各发一次: on=%d off=%d", on, off)
	}
}

// 行模式打开的查看器里按 `[`(EndFullscreen → ExitAlt → dump → leaveAlt):
// 全程只发一次鼠标关闭,不能面板关一次、转行模式再关一次。
func TestMouseScrollbackFromLineModePanel68(t *testing.T) {
	f := newMouseFixture(t, 80, 8)
	f.rs.start()
	f.scr.BeginFullscreen()
	f.scr.EndFullscreen()
	f.scr.ExitAlt()
	f.rs.leaveAlt()
	if f.mouseOn() != 1 || f.mouseOff() != 1 {
		t.Fatalf("[ 灌回应恰好关一次鼠标: on=%d off=%d", f.mouseOn(), f.mouseOff())
	}
}

// 固定布局里的面板:鼠标本来就开着,进出面板零鼠标字节;退出仍只关一次。
func TestMouseFixedLayoutPanelNoBytes68(t *testing.T) {
	f := newMouseFixture(t, 80, 24)
	f.rs.start()
	for range 2 {
		f.scr.BeginFullscreen()
		f.rs.publish()
		f.scr.EndFullscreen()
		f.rs.publish()
	}
	if f.mouseOn() != 1 || f.mouseOff() != 0 {
		t.Fatalf("固定布局进出面板不得发鼠标字节: on=%d off=%d", f.mouseOn(), f.mouseOff())
	}
	f.scr.Teardown()
	f.src.Restore()
	if f.mouseOff() != 1 {
		t.Fatalf("固定布局退出应恰好关一次鼠标: %d", f.mouseOff())
	}
}

// 全屏进出时协议的出口是 screenWriter(要拿 screen.mu):持锁调协议会自锁
// (同 Teardown 的回归)。挂着的协议 + 进出全屏必须在超时内收口。
func TestFullscreenWithProtocolNoDeadlock68(t *testing.T) {
	var buf bytes.Buffer
	s := newScreenProfile(&buf, colorprofile.TrueColor)
	s.EnterAlt(2, 20)
	proto := newTerminalProtocol(s.writer())
	proto.SetMouse(true)
	proto.Enable()
	s.proto = proto
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.BeginFullscreen()
		s.EndFullscreen()
		s.ExitAlt()
		s.BeginFullscreen()
		s.EndFullscreen()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("全屏进出死锁: 持 screen.mu 时写回 screenWriter")
	}
	if got := buf.String(); strings.Count(got, mouseDisable) != 1 || strings.Count(got, mouseEnable) != 1 {
		t.Fatalf("行模式面板应一关一开(固定布局起点零字节): %q", got)
	}
}

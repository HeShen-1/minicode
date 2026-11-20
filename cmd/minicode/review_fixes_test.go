package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/rivo/uniseg"
)

// Teardown 持 screen.mu 时经 proto 写回 screenWriter 会自锁(Go Mutex 不可
// 重入)——退出挂死、终端留在 alt/cbreak。回归:Teardown + 挂着的键盘协议
// 必须在超时内收口,且输出包含关协议与退 alt 序列(#37)。
func TestScreenTeardownWithProtocolNoDeadlock(t *testing.T) {
	var buf bytes.Buffer
	s := newScreenProfile(&buf, colorprofile.TrueColor)
	s.EnterAlt(2, 20)
	proto := newTerminalProtocol(s.writer())
	proto.Enable()
	s.proto = proto
	s.alt = true // EnterAlt 已置;显式再钉一次,防未来字段改名漏判

	done := make(chan struct{})
	go func() {
		s.Teardown()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Teardown 死锁: 持 screen.mu 时写回 screenWriter")
	}
	got := buf.String()
	if !strings.Contains(got, "\x1b[<u") || !strings.Contains(got, "\x1b[?2004l") {
		t.Fatalf("teardown 应关闭键盘/paste 协议: %q", got)
	}
	if !strings.Contains(got, "\x1b[?1049l") {
		t.Fatalf("teardown 应退出 alt-screen: %q", got)
	}
	if i, j := strings.Index(got, "\x1b[?1049l"), strings.Index(got, "\x1b[<u"); j < i {
		t.Fatalf("应先退 alt 再关协议, got %q", got)
	}
}

// removeBlocks(转轮收口/Ctrl-O 收起)不能只改账本:屏上旧内容必须被清掉,
// 否则「✦ 思考中…」永远挂在正文上方(#38 实测残行)。
func TestRemoveBlocksClearsScreen(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	busy := newAltBusySpinner(tr)
	busy.Start()
	buf.Reset()
	busy.Stop() // 收口:按块删除 + 整区重画
	out := buf.String()
	if out == "" {
		t.Fatal("Stop 未写任何清除/重画序列,残行会留在屏上")
	}
	if strings.Contains(out, "思考中") {
		t.Fatalf("重画后不该再出现转轮文本: %q", out)
	}
	if !strings.Contains(out, "\x1b[2K") {
		t.Fatalf("应带清行序列: %q", out)
	}
}

// 块从 3 行折成 1 行:updateBlock 必须清掉多出来的旧行(整区重画),
// 不能只画新内容把旧 2 行留在屏上(#34 验收:完成收口不残留旧行)。
func TestUpdateBlockShrinkClearsStaleRows(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	id := tr.addLine(strings.Repeat("长", 30), 10) // 宽 10 → 6 视觉行
	buf.Reset()
	tr.updateBlock(id, "final", 10) // 收口成 1 行
	out := buf.String()
	clears := strings.Count(out, "\x1b[2K")
	if clears < 6 { // 可见区整区重画:每行都要清一次
		t.Fatalf("变短的块应整区重画(至少清 6 行), 清了 %d 行: %q", clears, out)
	}
	// 旧行内容不得残留
	for _, stale := range []string{"长长长"} {
		if strings.Contains(out, stale) {
			t.Fatalf("旧视觉行残留 %q: %q", stale, out)
		}
	}
}

// 全屏查看器与 REPL 的 alt 状态往返(#37):两种起点都必须成对、可逆。
//   - REPL 在 alt:Begin/EndFullscreen 复用同一 alt-screen,End 后仍在 alt
//     且滚动区被重设(调用方 resumeViewer 重画);
//   - REPL 在 line-mode:Begin 进 alt,End 退干净(不把终端留在 alt)。
func TestFullscreenSuspendResumeRoundtrip(t *testing.T) {
	var buf bytes.Buffer
	s := newScreenProfile(&buf, colorprofile.TrueColor)

	// 起点:REPL 已在 alt。
	s.EnterAlt(2, 20)
	buf.Reset()
	s.BeginFullscreen()
	if in := strings.Index(buf.String(), "\x1b[?1049h"); in >= 0 {
		t.Fatalf("alt 起点不该再发 ?1049h(1049 不是栈): %q", buf.String())
	}
	buf.Reset()
	s.EndFullscreen()
	out := buf.String()
	if strings.Contains(out, "\x1b[?1049l") {
		t.Fatalf("alt 起点退出不该离开 alt-screen: %q", out)
	}
	if !strings.Contains(out, "\x1b[2;20r") {
		t.Fatalf("EndFullscreen 应重设滚动区: %q", out)
	}

	// 起点:line-mode。
	s2 := newScreenProfile(&buf, colorprofile.TrueColor)
	buf.Reset()
	s2.BeginFullscreen()
	if !strings.HasPrefix(buf.String(), "\x1b[?1049h") {
		t.Fatalf("line-mode 起点应进 alt-screen: %q", buf.String())
	}
	buf.Reset()
	s2.EndFullscreen()
	if !strings.Contains(buf.String(), "\x1b[?1049l") || !strings.Contains(buf.String(), "\x1b[?25h") {
		t.Fatalf("line-mode 起点退出应显光标并退 alt: %q", buf.String())
	}
}

// Draft 在 line-mode(无 alt)必须返回 false:dispatch 据此退回逐字回显,
// 否则矮屏 agent 运行期间的预打字被静默吞掉(#38)。
func TestDraftLineModeReturnsFalse(t *testing.T) {
	var buf bytes.Buffer
	bx := newInputBox(&buf, func() int { return 80 })
	if bx.Draft("hi", 2) {
		t.Fatal("line-mode 下 Draft 不该声称画成了草稿")
	}
	if buf.Len() != 0 {
		t.Fatalf("line-mode 下 Draft 不该写任何字节: %q", buf.String())
	}
}

// 宽字符预打字:光标列按显示宽度算,不是 rune 下标(#38)。
// 光标在「文」后(rune 下标 2):列 = 提示宽 + 4(两个全宽字)+ 1,
// 旧的 rune 下标算法会给 提示宽 + 2 + 1,光标停在「文」中间。
func TestDraftCaretColumnWideRunes(t *testing.T) {
	var buf bytes.Buffer
	bx := newInputBox(&buf, func() int { return 80 })
	alt := &altLayout{height: 30, width: 80}
	bx.SetLayout(alt, nil, 7)
	bx.Draft("中文abc", 2)
	out := buf.String()
	if !strings.Contains(out, "中文abc") {
		t.Fatalf("草稿应包含原文: %q", out)
	}
	wantCol := uniseg.StringWidth(displayPrompt(bx.th)) + 4 + 1
	if !strings.Contains(out, at(alt.regionBottom()+1, wantCol)) {
		t.Fatalf("光标应落在显示列 %d(文之后): %q", wantCol, out)
	}
}

// 改窗与 agent goroutine 的并发安全回归(#38 要求 -race 干净):
// resize 在主 goroutine 换 toolView.transcript / inputBox 布局,agent 的
// Start/Finish 与读循环的 Draft 在别的 goroutine 并发读写。
func TestResizeStateSwappedConcurrently(t *testing.T) {
	tr := newTranscript(io.Discard, 2, 20)
	tv := newToolView(nil, func() int { return 80 }, t.TempDir())
	var bx inputBox
	bx.out = io.Discard
	bx.width = func() int { return 80 }
	alt := &altLayout{height: 30, width: 80}

	done := make(chan struct{})
	go func() { // 模拟 agent/读循环 goroutine
		defer close(done)
		for i := 0; i < 200; i++ {
			tv.Start("grep", map[string]any{"pattern": "x"})
			tv.Finish("grep", nil, "hit", false, time.Millisecond)
			tv.enabled()
			bx.mu.Lock() // Draft 自带锁,这里走同一条路
			_ = bx.alt
			bx.mu.Unlock()
			fmt.Fprint(tr.writer(), "body")
		}
	}()
	for i := 0; i < 200; i++ { // 模拟主 goroutine 的改窗重排
		tv.SetTranscript(tr)
		bx.SetLayout(alt, tr, 7)
		tv.SetTranscript(nil)
		bx.SetLayout(nil, nil, 24)
	}
	<-done
}

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/tui"
)

// layoutFor 是纯函数:top/bottom/usable 全由几何派生(#35)。
func TestLayoutForGeometry(t *testing.T) {
	l := layoutFor(120, 30)
	if l.regionTop() != 2 || l.regionBottom() != 21 {
		t.Fatalf("几何错: top=%d bottom=%d", l.regionTop(), l.regionBottom())
	}
	if !usableAlt(l.height) {
		t.Fatal("30 行应可用 alt")
	}
	if usableAlt(layoutFor(40, 10).height) {
		t.Fatal("10 行太矮,应退回 line-mode")
	}
	small := layoutFor(80, 16)
	if small.regionBottom() <= small.regionTop() {
		t.Fatal("可用高度下滚动区必须非空")
	}
}

// 多次 SIGWINCH 在静默期内合并成一次通知(#35),拖窗不刷屏。
func TestWatchResizeDebounce(t *testing.T) {
	sig := make(chan os.Signal, 8)
	stop := make(chan struct{})
	defer close(stop)
	events := watchResize(sig, stop, 0) // 0 = 默认静默期

	for i := 0; i < 5; i++ {
		sig <- os.Interrupt
		time.Sleep(10 * time.Millisecond) // 静默期内连发
	}
	select {
	case <-events:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("合并后应投递一次重排通知")
	}
	select {
	case <-events:
		t.Fatal("连发信号应只产生一次通知")
	case <-time.After(2 * resizeDebounce):
	}
}

// 改窗后 transcript 按新宽重折,内容不丢;实时态(offset=0)保持贴底。
func TestResizeRewrapKeepsOffsetAndContent(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 6)
	line := strings.Repeat("中a", 60) // 180 显示宽
	tr.addLine(line, 120)
	if n := len(tr.view(120)); n != 5 {
		t.Fatalf("可见行应补齐 5, got %d", n)
	}
	tr.scrollBy(-1) // 内容不足一屏:offset 夹回 0(实时态)
	if tr.offset != 0 {
		t.Fatalf("不足一屏时应保持实时, got %d", tr.offset)
	}
	tr.reflow(40, 2, 6) // 新宽 40 重折
	view := strings.Join(tr.view(40), "")
	if uniseg.StringWidth(tui.Strip(view)) == 0 {
		t.Fatal("重折后视图不该为空")
	}
	if tr.offset != 0 {
		t.Fatalf("实时态重排后应保持实时, got %d", tr.offset)
	}
	// 40 列下原文完整保留(去 SGR、去补空行后能拼出原文)
	all := ansiStripAll(strings.Join(tr.flatRowsLocked(40), ""))
	if !strings.Contains(all, tui.Strip(line)) {
		t.Fatal("改窗重折后原文应完整保留")
	}
}

// 回看中改窗:锚定「当前顶部块 + 块内视觉行」——宽度变了行数就变,同一个
// offset 会指向不同内容;按锚点重算后回看位置不跳(#35 验收)。
func TestResizeReflowAnchorsScrollback(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 1, 5) // 可见 5 行
	blocks := []string{strings.Repeat("a", 20), strings.Repeat("b", 20), strings.Repeat("c", 20)}
	for _, r := range blocks {
		tr.addLine(r, 10) // 宽 10:每块 2 视觉行,共 6 行
	}
	tr.scrollBy(-1) // 上翻一屏(4 行)→ 夹到上限 1,视图顶 = a 块首行
	if tr.offset != 1 {
		t.Fatalf("回看上限应为 1, got %d", tr.offset)
	}
	tr.reflow(5, 1, 5) // 宽度减半:每块 4 行,共 12 行
	if got := tui.Strip(tr.view(5)[0]); got != "aaaaa" {
		t.Fatalf("锚点应仍指 a 块首行, got %q", got)
	}
	if tr.offset != 7 { // 总 12 行 - 锚(第 0 行)- 可见 5
		t.Fatalf("offset 应按新行数重算为 7, got %d", tr.offset)
	}
}

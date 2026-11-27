package main

// #65 动态底栏的滚动区不变量回归：控件（队列行/多行草稿）把滚动区收缩后，
// 第一帧正文就应按新底边排好；Ctrl-L 等恢复入口重发 DECSTBM 后输入框缓存
// 必须同步失效，不能让正文账本与终端边界分叉。

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/theme"
)

// scrollFixture 只留 N1 需要的最小夹具：80×24 固定布局 + 满账本 + vt 最终帧。
type scrollFixture struct {
	vt  *vtScreen
	buf *syncBuf
	tr  *transcript
	box *inputBox
}

func newScrollFixture(t *testing.T) *scrollFixture {
	t.Helper()
	withTheme(t, theme.Spectrum())
	f := &scrollFixture{vt: newVT(80, 24), buf: &syncBuf{}}
	alt := wideBodyLayout(80, 24)
	f.tr = newTranscript(f.buf, alt.regionTop(), alt.bodyBottom())
	f.tr.setAnchored(true)
	f.box = newInputBox(f.buf, func() int { return 80 })
	f.box.alt, f.box.trans, f.box.vis = &alt, f.tr, altFooterRows-2
	f.buf.WriteString(alt.setup())
	return f
}

func (f *scrollFixture) screen() []string {
	f.vt.feed(f.buf.String())
	f.buf.Reset()
	return f.vt.text()
}

// boxTopRow 返回输入框上边框行（1 基）；找到内容行却没有边框时返回负值。
func boxTopRow(rows []string) int {
	for i, r := range rows {
		if strings.HasPrefix(r, "│ ❯") || strings.HasPrefix(r, "│ ▸") {
			if i > 0 && strings.HasPrefix(rows[i-1], "╭") {
				return i
			}
			return -(i + 1)
		}
	}
	return 0
}

// 队列行出现使滚动区收缩：第一帧就按新底边重排，收缩后的首次追加既不能
// 抹掉账本末行，也不能让正文盖掉上边框（N1）。
func TestRegionShrinkFirstFrameKeepsLedgerAndBox(t *testing.T) {
	f := newScrollFixture(t)
	f.box.SetStatusText("status-row")
	for i := 0; i < 40; i++ {
		f.tr.writeLines([]string{fmt.Sprintf("line-%02d", i)})
	}
	f.box.DrawPrompt(theme.Spectrum(), "")
	f.screen()
	f.box.ShowQueue([]string{"排队一"}, 0)
	f.screen()
	last := lastLine(f.tr)
	f.tr.writeLines([]string{"NEW-LINE"})
	rows := f.screen()
	top := boxTopRow(rows)
	if top <= 0 {
		t.Fatalf("队列行在场时输入框上边框被正文覆盖：boxTop=%d", top)
	}
	kept := false
	for _, r := range rows[:top-1] {
		if strings.TrimSpace(r) == last {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("滚动区收缩后首次追加抹掉账本末行 %q", last)
	}
}

// newScrollRepl 只留 N2 需要的最小夹具：TTY REPL + 满账本 + 队列行。
func newScrollRepl(t *testing.T, out *syncBuf) (*replScreen, *lineSource) {
	t.Helper()
	withTheme(t, theme.Spectrum())
	scr := newScreenProfile(out, colorprofile.TrueColor)
	src := &lineSource{out: scr.writer(), parser: newInputParser(), restore: func() {}}
	box := newInputBox(scr.writer(), src.Width)
	box.frame, box.vis = scr, 24
	src.box = box
	rs := newReplScreen(scr, src)
	rs.bx, rs.tool = box, newToolView(nil, src.Width, t.TempDir())
	return rs, src
}

// Ctrl-L 重发 DECSTBM 后，终端滚动区、正文账本底边与控件顶行必须一致；
// 随后的连续工具行应继续在收缩后的正文区滚动，不覆盖上边框（N2）。
func TestCtrlLReconcilesScrollRegionWithCachedBottom(t *testing.T) {
	out := &syncBuf{}
	vt := newVT(80, 24)
	rs, src := newScrollRepl(t, out)
	src.SetFixedSize(80, 24)
	rs.start()
	src.box.SetStatusText("status-row")
	src.DrawPromptBox()
	for i := 0; i < 40; i++ {
		rs.trans.writeLines([]string{fmt.Sprintf("line-%02d", i)})
	}
	src.box.ShowQueue([]string{"排队一"}, 0)
	vt.feed(out.String())
	out.Reset()

	rs.redraw() // Ctrl-L
	vt.feed(out.String())
	out.Reset()
	rows := vt.text()
	rs.trans.mu.Lock()
	bottom := rs.trans.bottom
	rs.trans.mu.Unlock()
	if vt.bottom+1 != bottom || boxTopRow(rows) <= 0 {
		t.Fatalf("Ctrl-L 后终端/账本/控件边界不一致：region=2..%d bottom=%d boxTop=%d",
			vt.bottom+1, bottom, boxTopRow(rows))
	}
	for i := 1; i <= 2; i++ {
		rs.trans.writeLines([]string{fmt.Sprintf("NEW-LINE-%d", i)})
	}
	vt.feed(out.String())
	rows = vt.text()
	if boxTopRow(rows) <= 0 || vt.bottom+1 != bottom {
		t.Fatalf("追加后滚动区/控件不一致：boxTop=%d region=2..%d bottom=%d",
			boxTopRow(rows), vt.bottom+1, bottom)
	}
}

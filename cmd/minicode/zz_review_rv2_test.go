package main

// Round-2 regressions for review findings N1/N2 (kept in-tree).
// N1: region shrink in drawAlt leaves the body un-relaid-out for the smaller view.
// N2: DECSTBM re-emitted by replScreen.redraw() is not reconciled with inputBox.bodyBottom.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
)

func rv2BoxTop(rows []string) int { // 1-based top border row; <0 = content row found but border missing
	for i, r := range rows {
		if strings.HasPrefix(r, "│ ❯") || strings.HasPrefix(r, "│ ▸") {
			if i >= 1 && strings.HasPrefix(rows[i-1], "╭") {
				return i
			}
			return -(i + 1)
		}
	}
	return 0
}

func TestRV5_N1_RegionShrinkThenAppend(t *testing.T) {
	for _, repaint := range []bool{false, true} {
		f := rvAlt(t)
		f.box.SetStatusText("status-row")
		for i := 0; i < 40; i++ {
			f.tr.writeLines([]string{fmt.Sprintf("line-%02d", i)})
		}
		f.box.DrawPrompt(theme.Spectrum(), "")
		f.screen()
		f.box.ShowQueue([]string{"排队一"}, 0)
		before := f.screen()
		lastLedger := lastLine(f.tr) // true last ledger line BEFORE the append
		if repaint { // candidate fix: relayout the body for the smaller region
			f.tr.repaint(79)
			before = f.screen()
		}
		f.tr.writeLines([]string{"NEW-LINE"}) // next agent output
		after := f.screen()
		top := rv2BoxTop(after)
		lastBefore := lastLedger
		if !repaint {
			// before the append it is the bottom content row of the screen
			found := false
			for _, r := range before {
				if strings.TrimSpace(r) == lastBefore {
					found = true
				}
			}
			t.Logf("  (control) last ledger line %q visible before append=%v", lastBefore, found)
		}
		kept := false
		for _, r := range after[:top-1] {
			if strings.TrimSpace(r) == lastBefore {
				kept = true
			}
		}
		if !kept {
			t.Logf("  N1: last ledger line %q vanished from the screen after the first append", lastBefore)
		}
		t.Logf("repaintAfterShrink=%v boxTop=%d lastLineBefore=%q stillVisibleAfterAppend=%v", repaint, top, lastBefore, kept)
		if top <= 0 {
			t.Fatalf("N1: 控件上边框被正文覆盖 boxTop=%d (repaint=%v)", top, repaint)
		}
		if !kept {
			t.Fatalf("N1: 收缩后首次追加抹掉账本末行 %q (repaint=%v)", lastBefore, repaint)
		}
		dump(t, "", after, 14)
	}
}

func TestRV6_N2_RedrawRestoresRegionButCacheKeepsShrunkValue(t *testing.T) {
	out := &syncBuf{}
	vt := newVT(80, 24)
	rs, src := rvRepl(t, out)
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
	rs.trans.mu.Lock()
	bottom := rs.trans.bottom
	rs.trans.mu.Unlock()
	t.Logf("with queue row: terminal region 2..%d, transcript bottom=%d", vt.bottom+1, bottom)
	rs.redraw() // Ctrl-L
	vt.feed(out.String())
	out.Reset()
	rows := vt.text()
	rs.trans.mu.Lock()
	bottom = rs.trans.bottom
	rs.trans.mu.Unlock()
	t.Logf("after Ctrl-L: terminal region 2..%d, transcript bottom=%d, boxTop=%d", vt.bottom+1, bottom, rv2BoxTop(rows))
	if vt.bottom+1 != bottom || rv2BoxTop(rows) <= 0 {
		t.Fatalf("N2: Ctrl-L 后终端/账本/控件边界不一致 region=2..%d bottom=%d boxTop=%d", vt.bottom+1, bottom, rv2BoxTop(rows))
	}
	rs.trans.writeLines([]string{"NEW-LINE-1"})
	rs.trans.writeLines([]string{"NEW-LINE-2"})
	vt.feed(out.String())
	out.Reset()
	rows = vt.text()
	t.Logf("after two appends: boxTop=%d regionNow=2..%d", rv2BoxTop(rows), vt.bottom+1)
	if rv2BoxTop(rows) <= 0 || vt.bottom+1 != bottom {
		t.Fatalf("N2: 两次追加后滚动区/控件不一致 boxTop=%d region=2..%d bottom=%d", rv2BoxTop(rows), vt.bottom+1, bottom)
	}
	dump(t, "", rows, 14)
}

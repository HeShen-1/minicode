package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/theme"
)

// R1(#65 组合复审):控件顶行落进正文区时滚动区必须收缩,正文后续 repaint
// 不再抹掉队列行/多行草稿;控件收起后恢复 19 行紧凑正文。
func TestReviewFinalControlsShrinkScrollRegion65(t *testing.T) {
	withTheme(t, theme.Spectrum())
	b, buf, alt, term := filledBodyFixture(t)

	b.ShowQueue([]string{"queued one"}, 0)
	out := buf.String()
	// 80×24 queue+status 让框顶落到 20 行(<= bodyBottom),滚动区应缩到 19。
	if !strings.Contains(out, "\x1b[2;19r") {
		t.Fatalf("队列出现时应收缩滚动区, got %q", out)
	}
	term.feed(out) // 先把队列帧喂给最终帧模拟器
	buf.Reset()
	b.trans.repaint(80)
	term.feed(buf.String())
	buf.Reset()
	wantQueueRow := false
	for r := 18; r <= 24; r++ {
		if strings.Contains(term.line(r), "已排队") {
			wantQueueRow = true
		}
	}
	if !wantQueueRow {
		t.Fatalf("正文 repaint 后队列行应仍在: %q / %q", term.line(20), term.line(23))
	}

	b.ShowQueue(nil, 0)
	out = buf.String()
	if !strings.Contains(out, "\x1b[2;20r") {
		t.Fatalf("控件收起应恢复紧凑底栏的滚动区, got %q", out)
	}
	if alt.bodyBottom() != 20 {
		t.Fatalf("紧凑正文 bottom = %d, want 20", alt.bodyBottom())
	}
}

// R5(#65 组合复审):/new、/theme 重印字标后下一问仍要收起字标——重印时
// 必须重新登记 bannerIDs,否则 CollapseBanner 找不到块。
func TestReviewFinalBannerRecollapsesAfterReprint65(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	r := &replScreen{bx: newInputBox(&buf, func() int { return 80 }),
		src: &lineSource{restore: func() {}}}
	alt := wideBodyLayout(80, 24)
	r.scr = newScreenProfile(&buf, colorprofile.TrueColor)
	r.alt, r.trans = &alt, newTranscript(&buf, alt.regionTop(), alt.bodyBottom())
	r.trans.SetFrame(r.scr)
	r.bx.SetLayout(r.alt, r.trans, altFooterRows-2)
	info := theme.BannerInfo{Model: "demo", DirShort: "~/demo", IsTTY: true, Version: "v0.2.0"}
	banner := statusTheme.BannerLines(info)
	r.trans.writeLines(banner)
	r.bx.SetBanner(r.trans.lastIDs(len(banner)))
	r.reprintTheme(info)
	if len(r.bx.bannerIDs) == 0 {
		t.Fatal("重印后必须重新登记字标块 ID")
	}
	before := len(r.trans.blocks)
	r.bx.CollapseBanner()
	if len(r.trans.blocks) >= before {
		t.Fatalf("重印后的字标应能被下一问收起: before=%d after=%d", before, len(r.trans.blocks))
	}
}

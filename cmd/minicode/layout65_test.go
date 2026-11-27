package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

// #65:80×24 下紧凑底栏只占 4 行,正文从旧几何的 14 行扩到 19 行。
func TestWideBodyGeometry65(t *testing.T) {
	old := layoutFor(80, 24)
	if got := old.bodyRows(); got != 14 {
		t.Fatalf("旧几何正文应为 14 行, got %d", got)
	}
	l := wideBodyLayout(80, 24)
	if l.bodyBottom() != 20 || l.bodyRows() != 19 {
		t.Fatalf("紧凑几何应让正文占 2..20 共 19 行, bottom=%d rows=%d", l.bodyBottom(), l.bodyRows())
	}
	if !strings.Contains(l.setup(), "\x1b[2;20r") {
		t.Fatalf("滚动区应扩到第 20 行: %q", l.setup())
	}
	// 底栏上限仍是 9 行,菜单/模态临时扩展预算不与 fd62ecd 冲突。
	if l.regionBottom() != 15 {
		t.Fatalf("底栏上限下边界应为 15, got %d", l.regionBottom())
	}
	// 窄窗仍按同一公式收缩,且至少留出可工作的正文。
	narrow := wideBodyLayout(64, 18)
	if narrow.bodyBottom() != 14 || narrow.bodyRows() != 13 {
		t.Fatalf("64×18 正文应为 2..14 共 13 行, bottom=%d rows=%d", narrow.bodyBottom(), narrow.bodyRows())
	}
}

// 单行输入紧凑:空缓冲框底对齐在 21..23,状态行落在第 24 行,
// 不再占用旧几何的 16..20 五行空白。
func TestCompactComposer65(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	alt := wideBodyLayout(80, 24)
	b.alt = &alt
	b.trans = newTranscript(&buf, alt.regionTop(), alt.bodyBottom())
	b.SetStatusText("status-row")
	b.DrawPrompt(theme.Spectrum(), "")
	got := ansi.Strip(buf.String())
	if !strings.Contains(got, "status-row") {
		t.Fatalf("状态行应在框下: %q", got)
	}
	if !strings.Contains(buf.String(), at(21, 1)) || !strings.Contains(buf.String(), at(24, 1)) {
		t.Fatalf("紧凑框应落在 21..24: %q", buf.String())
	}
	// 临时扩展前,第 16..20 行属于正文,不该被框清掉。
	for r := 16; r <= 20; r++ {
		if strings.Contains(buf.String(), clearRow(r)) {
			t.Fatalf("紧凑态不该清正文第 %d 行: %q", r, buf.String())
		}
	}
}

// 菜单临时向上扩展盖住正文尾部,收起后把行还给 transcript 并重画。
func TestTransientMenuRestoresBody65(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	alt := wideBodyLayout(80, 24)
	b.alt = &alt
	b.trans = newTranscript(&buf, alt.regionTop(), alt.bodyBottom())
	b.vis = altFooterRows - 2
	b.trans.writeLines([]string{"body-line"})

	buf.Reset()
	b.DrawPrompt(theme.Spectrum(), "/")
	open := buf.String()
	if b.topRow > alt.bodyBottom() || b.topRow <= alt.regionTop() {
		t.Fatalf("菜单应临时盖住正文尾部但不压顶栏, top=%d", b.topRow)
	}
	if !strings.Contains(open, at(b.topRow, 1)) {
		t.Fatalf("菜单应按扩展顶行绘制: %q", ansi.Strip(open))
	}
	// 任何情况下都不许盖住顶栏(第 1 行)。
	if strings.Contains(open, at(1, 1)) {
		t.Fatalf("菜单不得压住顶栏: %q", ansi.Strip(open))
	}

	buf.Reset()
	b.Redraw("")
	got := ansi.Strip(buf.String())
	if !strings.Contains(got, "body-line") {
		t.Fatalf("菜单收起后正文行应被重画: %q", got)
	}
	if !strings.Contains(buf.String(), at(21, 1)) {
		t.Fatalf("菜单收起后框应回到紧凑底栏: %q", ansi.Strip(buf.String()))
	}
}

// 欢迎字标在首问提交后收起,只删字标块,后续块 ID 不受影响。
func TestBannerCollapse65(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	tr.writeLines([]string{"BANNER-1", "BANNER-2", "BANNER-3"})
	ids := tr.lastIDs(3)
	if len(ids) != 3 {
		t.Fatalf("应取到 3 个字标段, got %d", len(ids))
	}
	b := newInputBox(&buf, func() int { return 80 })
	alt := wideBodyLayout(80, 24)
	b.alt, b.trans = &alt, tr
	b.SetBanner(ids)
	tr.writeLines([]string{"LATER"})

	buf.Reset()
	b.CollapseBanner()
	got := ansi.Strip(buf.String())
	if strings.Contains(got, "BANNER-1") || strings.Contains(got, "BANNER-2") {
		t.Fatalf("字标应收起: %q", got)
	}
	if !strings.Contains(got, "LATER") {
		t.Fatalf("后续正文应仍在: %q", got)
	}
	if len(tr.lines) != 1 || tr.lines[0] != "LATER" {
		t.Fatalf("只应剩后续块, got %q", tr.lines)
	}
	// 二次提交 no-op。
	buf.Reset()
	b.CollapseBanner()
	if buf.Len() != 0 {
		t.Fatalf("重复收起不该写字节: %q", buf.String())
	}
	// line-mode 字标是直接打屏的历史字节,不参与收起。
	b2 := newInputBox(&buf, func() int { return 80 })
	b2.SetBanner(ids)
	b2.CollapseBanner()
	if buf.Len() != 0 {
		t.Fatal("line-mode 不该收字标")
	}
}

// 身份去重只在 TTY + alt 生效;非 TTY 与旧路径逐字节不变。
func TestIdentityDedup65(t *testing.T) {
	s := statusState{
		User: "river", Host: "host", Cwd: "~/demo", Model: "demo-model",
		Mode: "default", GitBranch: "main",
	}
	oldTTY, oldFlag := statusTTY, identityInHeader
	defer func() { statusTTY, identityInHeader = oldTTY, oldFlag }()

	statusTTY = false
	identityInHeader = false
	pipe := renderStatusLineW(s, 0)
	if !strings.Contains(pipe, "~/demo") || !strings.Contains(pipe, "demo-model") {
		t.Fatalf("非 TTY 必须保留 cwd/model: %q", pipe)
	}

	statusTTY = true
	identityInHeader = true
	dedup := renderStatusLineW(s, 0)
	if strings.Contains(dedup, "~/demo") || strings.Contains(dedup, "demo-model") {
		t.Fatalf("alt 顶栏已给出目录/模型,底栏不该重复: %q", dedup)
	}
	if !strings.Contains(dedup, "river@host") || !strings.Contains(dedup, "main") {
		t.Fatalf("去重不该动其余段: %q", dedup)
	}
}

// 改窗后回看锚点仍按块定位,不因紧凑几何跳到底部。
func TestScrollbackAnchorWithWideBody65(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	for i := 0; i < 40; i++ {
		tr.writeLines([]string{"line-" + string(rune('A'+i%26))})
	}
	tr.scrollBy(-1)
	if tr.offset == 0 {
		t.Fatal("应处于回看态")
	}
	tr.reflow(60, 2, 14) // 窄窗 resize
	if tr.offset == 0 {
		t.Fatalf("改窗后应保持回看锚点, got offset=%d", tr.offset)
	}
	view := ansi.Strip(strings.Join(tr.view(60), "\n"))
	if !strings.Contains(view, "line-") {
		t.Fatalf("锚点视图应有正文: %q", view)
	}
}

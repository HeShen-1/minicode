package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/tui"
)

// 一条 3 倍屏宽的行在 80 列下恰好占 3 个视觉行;回看视图里不再有省略号。
func TestWrapThreeScreenWidthsNoTruncation(t *testing.T) {
	line := strings.Repeat("a", 240)
	rows := wrapDisplay(line, 80)
	if len(rows) != 3 {
		t.Fatalf("240 宽在 80 列应折成 3 行, got %d", len(rows))
	}
	for _, r := range rows {
		if w := uniseg.StringWidth(tui.Strip(r)); w > 80 {
			t.Fatalf("视觉行超宽 %d: %q", w, r)
		}
		if strings.Contains(r, "…") {
			t.Fatalf("折行不该产生省略号: %q", r)
		}
	}
	joined := tui.Strip(strings.Join(rows, ""))
	if joined != line {
		t.Fatalf("拼接视觉行应还原原文, got %d/%d", len(joined), len(line))
	}
}

// 40 列混合中文/emoji/SGR:行数 = ceil(displayWidth/width),拼接可逐字还原。
func TestWrapCJKEmojiSGRRestorable(t *testing.T) {
	line := "\x1b[31m" + strings.Repeat("中🙂a", 40) // 中宽 2 + emoji 宽 2 + a 宽 1 = 5/组
	plain := tui.Strip(line)
	wantCells := uniseg.StringWidth(plain)
	const width = 40
	wantRows := (wantCells + width - 1) / width
	rows := wrapDisplay(line, width)
	if len(rows) != wantRows {
		t.Fatalf("displayWidth=%d/40 应 %d 行, got %d", wantCells, wantRows, len(rows))
	}
	joined := tui.Strip(strings.Join(rows, ""))
	if joined != plain {
		t.Fatalf("去 SGR 后拼接应逐字还原原文: got %d runes, want %d", len([]rune(joined)), len([]rune(plain)))
	}
	for _, r := range rows {
		if !strings.Contains(r, "\x1b[0m") {
			t.Fatalf("每行结尾应复位样式: %q", r)
		}
	}
}

// grapheme 不被劈开:emoji ZWJ(👨‍👩‍👧)与组合重音(e\u0301)整体搬动。
func TestWrapGraphemeIntact(t *testing.T) {
	zwj := "👨‍👩‍👧"
	comb := "e\u0301"
	line := strings.Repeat(zwj+comb, 20)
	for _, width := range []int{1, 2, 3, 7} {
		joined := tui.Strip(strings.Join(wrapDisplay(line, width), ""))
		if joined != line {
			t.Fatalf("width=%d grapheme 被劈开: got %q", width, joined)
		}
	}
}

// 同一内容在 120 → 60 → 120 之间重排两次,视觉行序列一致(纯函数、幂等)。
func TestWrapRelayoutIdempotent(t *testing.T) {
	line := "\x1b[32m" + strings.Repeat("长行abcd🙂", 30)
	b := newBlock(1, line)
	a := append([]string(nil), b.rows(120)...)
	b.rows(60)
	c := append([]string(nil), b.rows(120)...)
	if len(a) != len(c) {
		t.Fatalf("重排后行数变: %d → %d", len(a), len(c))
	}
	for i := range a {
		if a[i] != c[i] {
			t.Fatalf("第 %d 行重排后不一致:\n%q\n%q", i, a[i], c[i])
		}
	}
}

// addLine 不截断;回看视图与实时看到的是同一份内容,且按视觉行翻页。
func TestTranscriptWrappedViewAndScroll(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 6)          // 可见 5 视觉行
	tr.addLine(strings.Repeat("x", 240), 80) // 3 视觉行
	if got := len(tr.view(80)[0]); got == 0 {
		t.Fatal("视图不应为空")
	}
	view := ansiStripAll(strings.Join(tr.view(80), "\n"))
	if strings.Contains(view, "…") || len(strings.TrimSpace(view)) == 0 {
		t.Fatalf("回看不应截断: %q", view)
	}
	// 240 宽折 3 行 + 补 2 空行 = 5。
	if rows := tr.view(80); len(rows) != 5 {
		t.Fatalf("可见行应补齐到 5, got %d", len(rows))
	}
	// 追加更多块,PageUp 以整屏(visible-1)为单位移动,夹在上限不越界。
	for i := 0; i < 10; i++ {
		tr.addLine("line-"+string(rune('a'+i)), 80)
	}
	tr.scrollBy(-1)
	if tr.offset != 4 {
		t.Fatalf("上翻一屏应移动 visible-1=4 视觉行, got %d", tr.offset)
	}
	for i := 0; i < 100; i++ {
		tr.scrollBy(-1)
	}
	if tr.offset != tr.totalRowsLocked()-tr.visible() {
		t.Fatalf("回看应夹在上限, got %d", tr.offset)
	}
	tr.live()
	if tr.offset != 0 {
		t.Fatal("打字后应回底")
	}
}

// 工具行折成多行后,updateBlock 只留最终内容,不残留旧行。
func TestUpdateBlockAfterWrapLeavesNoStaleRows(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	id := tr.addLine(strings.Repeat("old", 40), 40) // 很长,折多行
	tr.updateBlock(id, "final", 40)
	if len(tr.blocks) != 1 || tr.blocks[0].raw != "final" {
		t.Fatalf("应只剩最终内容, got %+v", tr.blocks)
	}
	joined := ansiStripAll(strings.Join(tr.view(40), "\n"))
	if strings.Contains(joined, "old") {
		t.Fatalf("不应残留旧行: %q", joined)
	}
	if !strings.Contains(joined, "final") {
		t.Fatalf("最终内容应在视图里: %q", joined)
	}
}

// 溢出一屏后 updateBlock 的收口(评审修复):内容下标必须换算成屏幕行。
// 此前拿内容下标当屏幕行:溢出后最后一块的 Finish 直接 0 字节写出,
// running 行永久滞留;顶部块更新则画错位置覆盖实时视图。
func TestUpdateBlockOverflowRewritesVisibleRow(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 0, 3) // 滚动区只有 4 行
	var ids []blockID
	for i := 0; i < 8; i++ {
		ids = append(ids, tr.addLine(fmt.Sprintf("line-%d", i), 40))
	}
	buf.Reset()
	tr.updateBlock(ids[7], "line-7-final", 40) // 溢出后的最后一块收口
	out := buf.String()
	if !strings.Contains(out, "line-7-final") {
		t.Fatalf("溢出后收口必须真写出最终行, got %q", out)
	}
	joined := ansiStripAll(strings.Join(tr.view(40), "\n"))
	if !strings.Contains(joined, "line-7-final") || strings.Contains(joined, "line-3") {
		t.Fatalf("视图应贴底显示最终行而非旧行/滚出内容: %q", joined)
	}
}

// 顶部块(滚出视口上方)更新走整区重画,不得画到屏顶覆盖实时视图。
func TestUpdateBlockAboveViewportRepaints(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 0, 3)
	id := tr.addLine("top-block", 40)
	for i := 0; i < 6; i++ {
		tr.addLine(fmt.Sprintf("tail-%d", i), 40)
	}
	buf.Reset()
	tr.updateBlock(id, "top-block-final", 40)
	out := buf.String()
	// 顶部块在视口外:重画只画可见窗口,不把块内容画到屏顶盖住实时视图。
	if strings.Contains(out, "top-block") {
		t.Fatalf("视口外的块不得画上屏, got %q", out)
	}
	if !strings.Contains(out, "tail-5") {
		t.Fatalf("实时视图应完整重画, got %q", out)
	}
	if tr.blocks[0].raw != "top-block-final" {
		t.Fatalf("账本应更新, got %q", tr.blocks[0].raw)
	}
}

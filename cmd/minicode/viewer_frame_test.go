// viewer_frame_test.go — 全场查看器一帧的几何(#65 复核)。
//
// 只用渲染函数与状态字段断言,不碰搜索实现:同一份文件可以放到修复前的
// 源码上跑,用来留下「修前失败」的证据。
package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

const viewerTip = "[ 键会把全文灌回终端 scrollback 并退出 alt-screen,之后以行模式继续]"

// framePhysicalRows 一帧写进终端后占的物理行数:每行按显示宽度折行。
func framePhysicalRows(frame string, width int) int {
	n := 0
	for _, ln := range strings.Split(frame, "\n") {
		if w := uniseg.StringWidth(tui.Strip(ln)); w > 0 {
			n += (w-1)/width + 1
		} else {
			n++
		}
	}
	return n
}

// frameBodyRows 帧里正文窗口的行数:总行数去掉键位图例与 top 行顶部行。
func frameBodyRows(frame string, top int) int {
	return len(strings.Split(frame, "\n")) - 1 - top
}

// viewerFrameStates 覆盖顶部行的几种组合。正文行混入长行与宽字符,确认
// 每行都截在一屏宽内。
func viewerFrameStates(n int) map[string]*transcriptViewState {
	body := make([]transcriptRow, n)
	for i := range body {
		body[i] = transcriptRow{text: fmt.Sprintf("row %03d %s", i, strings.Repeat("宽字符", 30)), block: blockID(i + 1)}
	}
	expanded := map[blockID]bool{}
	return map[string]*transcriptViewState{
		"plain":    {rows: body, expanded: expanded, cursor: 1},
		"typing":   {rows: body, expanded: expanded, cursor: 1, query: "row", hits: []int{0}, hitIdx: 0, searching: true},
		"accepted": {rows: body, expanded: expanded, cursor: 1, query: "row", hits: []int{0}, hitIdx: 0},
		"last-hit": {rows: body, expanded: expanded, cursor: 1, query: "row", hits: []int{0, 1, 2}, hitIdx: 2},
		"no-match": {rows: body, expanded: expanded, cursor: 1, query: "zzz"},
		"scrolled": {rows: body, expanded: expanded, cursor: 1, offset: n / 2},
		"long-hit": {rows: body, expanded: expanded, cursor: 1, offset: 7, query: "row", hits: []int{7}, hitIdx: 0},
		"long-key": {rows: body, expanded: expanded, cursor: 1, query: strings.Repeat("查询词", 20), searching: true},
	}
}

var viewerSizes = [][2]int{{80, 24}, {80, 16}, {100, 24}, {100, 40}, {120, 30}, {99, 24}, {79, 24},
	{60, 20}, {51, 24}, {50, 16}, {40, 18}, {34, 16}, {21, 16}, {80, 6}, {100, 6}, {200, 50}}

// 帧的物理高度必须恒等于屏高。以前按「键位一行」算正文,而图例有 100 列,
// 80 列终端里折成两行,整帧多出一行,靠终端滚动把首行(正是 [ 键警示)
// 挤出屏幕;宽度再窄,搜索行也跟着丢。
func TestRenderTranscriptViewFrameFitsScreen(t *testing.T) {
	for _, th := range []theme.Theme{theme.Plain(), theme.Spectrum(), theme.Phosphor(), theme.Paperwhite()} {
		withTheme(t, th)
		for name, st := range viewerFrameStates(60) {
			for _, wh := range viewerSizes {
				width, height := wh[0], wh[1]
				frame := renderTranscriptView(st, width, height, statusTheme, viewerTip)
				if n := framePhysicalRows(frame, width); n != height {
					t.Errorf("%s/%s %d×%d: 帧占 %d 行,应为 %d", th.Name, name, width, height, n, height)
				}
			}
		}
	}
}

// 顶部行的取舍:图例折行(80 列)时 [ 键警示行让位,正文行数与图例不折行
// 时持平;图例一行放得下(100 列)时警示行回来。搜索行任何时候都在。
func TestRenderTranscriptViewTipYieldsToWrappedLegend(t *testing.T) {
	for _, th := range []theme.Theme{theme.Plain(), theme.Spectrum()} {
		withTheme(t, th)
		st := viewerFrameStates(60)
		narrow := renderTranscriptView(st["plain"], 80, 24, statusTheme, viewerTip)
		if strings.Contains(tui.Strip(narrow), "键会") {
			t.Fatalf("%s: 图例折行时警示行应让位, got %q", th.Name, firstLines(narrow, 1))
		}
		if got := frameBodyRows(narrow, 0); got != 22 {
			t.Fatalf("%s: 80×24 无查询时正文应保持 22 行, got %d", th.Name, got)
		}
		wide := renderTranscriptView(st["plain"], 100, 24, statusTheme, viewerTip)
		if !strings.Contains(firstLines(wide, 1), "键会") || frameBodyRows(wide, 1) != 22 {
			t.Fatalf("%s: 100 列图例不折行,警示行应回来且正文仍 22 行, got %d 行 %q", th.Name,
				frameBodyRows(wide, 1), firstLines(wide, 1))
		}

		searching := renderTranscriptView(st["typing"], 80, 24, statusTheme, viewerTip)
		if !strings.Contains(firstLines(searching, 1), "/ row") || strings.Contains(tui.Strip(searching), "键会") {
			t.Fatalf("%s: 80×24 搜索行必须在、警示行让位, got %q", th.Name, firstLines(searching, 2))
		}
		if got := frameBodyRows(searching, 1); got != 21 {
			t.Fatalf("%s: 80×24 搜索时正文应保持 21 行, got %d", th.Name, got)
		}
		wide = renderTranscriptView(st["typing"], 100, 24, statusTheme, viewerTip)
		if !strings.Contains(firstLines(wide, 2), "键会") || !strings.Contains(firstLines(wide, 2), "/ row") {
			t.Fatalf("%s: 100 列搜索时警示行与搜索行都在, got %q", th.Name, firstLines(wide, 2))
		}
	}
}

// 查询词比一行还长时命中计数挪到行首:顶部行现在截到一屏宽,计数留在
// 词尾会被截掉。
func TestRenderTranscriptViewLongQueryKeepsCounter(t *testing.T) {
	withTheme(t, theme.Plain())
	st := &transcriptViewState{
		rows:      []transcriptRow{{text: "a", block: 1}, {text: "b", block: 2}},
		expanded:  map[blockID]bool{},
		cursor:    1,
		query:     strings.Repeat("查询词", 20),
		searching: true,
	}
	out := renderTranscriptView(st, 80, 24, statusTheme, viewerTip)
	if top := firstLines(out, 1); !strings.HasPrefix(top, "/ (无匹配) 查询词") {
		t.Fatalf("长查询词的无匹配提示应在行首, got %q", top)
	}
	st.hits, st.hitIdx = []int{0}, 0
	out = renderTranscriptView(st, 80, 24, statusTheme, viewerTip)
	if top := firstLines(out, 1); !strings.HasPrefix(top, "/ (1/1) 查询词") {
		t.Fatalf("长查询词的命中计数应在行首, got %q", top)
	}
	if got := framePhysicalRows(out, 80); got != 24 {
		t.Fatalf("80×24 帧应恰好 24 行, got %d", got)
	}
}

func firstLines(frame string, n int) string {
	lines := strings.Split(frame, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return tui.Strip(strings.Join(lines, "⏎"))
}

// 查看器渲染(#33):tab 栏反色、滚动窗口、四页数据组装。
package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

func TestRenderViewerTabsAndScroll(t *testing.T) {
	tabs := []viewTab{
		{Name: "a", Lines: []string{"one", "two", "three"}},
		{Name: "b", Lines: []string{"x"}},
	}
	s := renderViewer(tabs, 0, 0, 60, 10)
	if !strings.Contains(ansi.Strip(s), " a │ b") {
		t.Fatalf("tab 栏, got %q", s)
	}
	if !strings.Contains(s, "one") || !strings.Contains(s, "q/Esc") {
		t.Fatalf("内容+键位行, got %q", s)
	}
	s2 := renderViewer(tabs, 1, 0, 60, 10)
	if !strings.Contains(s2, "x") || strings.Contains(s2, "one") {
		t.Fatalf("切页后只显示激活页, got %q", s2)
	}
	// 滚动:3 行内容 + vis=7 全可见;offset 夹取不越界
	_ = renderViewer(tabs, 0, 99, 60, 10)
}

func TestModelAggOrdersByIn(t *testing.T) {
	recs := []sessionRec{
		{Model: "m-b", Input: 100, Output: 0},
		{Model: "m-a", Input: 300, Output: 100},
		{Model: "", Input: 5, Output: 0},
	}
	rows := modelAgg(recs)
	if len(rows) != 3 || rows[0].Model != "m-a" || rows[2].Model != "(未知)" {
		t.Fatalf("按 in 降序+空模型归未知, got %+v", rows)
	}
	recs = append(recs, sessionRec{Model: "m-b", Input: 1, Output: 0})
	if rows := modelAgg(recs); rows[1].Sessions != 2 {
		t.Fatalf("同模型会话数累加, got %+v", rows)
	}
}

func TestUsageAndModelsTabsRender(t *testing.T) {
	recs := []sessionRec{{Model: "glm", Input: 10, Output: 2}}
	if u := usageTabLines(recs, 30); !anyContains(u, "近 30 天") {
		t.Fatalf("usage 汇总行, got %v", u)
	}
	if ms := modelsTabLines(recs); !anyContains(ms, "glm") {
		t.Fatalf("models 行, got %v", ms)
	}
}

func TestStatusTabLines(t *testing.T) {
	info := theme.BannerInfo{Version: "9.9", DirShort: "~/w/x"}
	s := statusbar.State{GitBranch: "main", TokensIn: 5, TokensOut: 6, Turn: 1, MaxTurns: 20}
	ls := statusTabLines(info, s, "spectrum")
	if !anyContains(ls, "minicode v9.9") || !anyContains(ls, "main") || !anyContains(ls, "spectrum") {
		t.Fatalf("状态页要素, got %v", ls)
	}
}

// v2 全屏 viewer:键位图例与激活 tab 接主题色,plain 仍纯文本。
func TestViewerV2ThemedChrome(t *testing.T) {
	tabs := []viewTab{{Name: "status", Lines: []string{"x"}}}
	withTheme(t, theme.Plain())
	p := renderViewer(tabs, 0, 0, 60, 8)
	if !strings.Contains(ansi.Strip(p), "←→ 切换 · ↑↓ 滚动 · q/Esc/⏎ 退出") {
		t.Fatalf("plain 图例文本应保持原样: %q", ansi.Strip(p))
	}
	withTheme(t, theme.Spectrum())
	s := renderViewer(tabs, 0, 0, 60, 8)
	// 键位色 #5CE0FF = 92;224;255,激活 tab 前景 #5CE0FF 同理。
	if !strings.Contains(s, "92;224;255") {
		t.Fatalf("spectrum 图例/激活 tab 应着主题色, got %q", s)
	}
}

func anyContains(lines []string, sub string) bool {
	for _, l := range lines {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

var _ = sessions.Stats{} // 保持 import(aggregateRecs 用)

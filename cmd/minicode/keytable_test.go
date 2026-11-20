package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 键位表完整性(#42):七类必备分组都有条目,无空字段;面板与 /help 都从同一张表派生。
func TestKeyBindingTableCompleteness(t *testing.T) {
	required := []keyKind{keyGlobal, keyEdit, keyHistory, keyReview, keyTool, keyPermission, keyViewer}
	for _, k := range required {
		if len(bindingsForKind(k)) == 0 {
			t.Fatalf("分组 %s 没有键位", k.label())
		}
	}
	for _, b := range keyBindingTable() {
		if b.Key == "" || b.Desc == "" {
			t.Fatalf("空键位/说明: %+v", b)
		}
	}
	// 面板与 /help 内容都来自表:每条说明至少出现一次。
	panel := strings.Join(keyPanelLines(), "\n")
	help := strings.Join(helpKeyLines(), "\n")
	for _, b := range keyBindingTable() {
		if !strings.Contains(panel, b.Desc) || !strings.Contains(help, b.Desc) {
			t.Fatalf("键位 %q 的说明未出现在统一出口: panel/help", b.Key)
		}
	}
}

// 面板渲染(#42):分组标题、主题令牌、按 Kind 分组;超一屏可滚动。
func TestKeyPanelRenderAndScroll(t *testing.T) {
	withTheme(t, theme.Plain())
	lines := keyPanelLines()
	if len(lines) < 20 {
		t.Fatalf("面板内容太少, got %d 行", len(lines))
	}
	joined := strings.Join(lines, "\n")
	for _, k := range []keyKind{keyGlobal, keyEdit, keyHistory, keyReview, keyTool, keyPermission, keyViewer} {
		if !strings.Contains(joined, k.label()) {
			t.Fatalf("面板缺分组 %s", k.label())
		}
	}
	// 面板高于一屏时,renderViewer 的 offset 能把后面的分组滚进来。
	tabs := []viewTab{{Name: "快捷键", Lines: lines}}
	first := ansi.Strip(renderViewer(tabs, 0, 0, 80, 12))
	if !strings.Contains(first, "全局") {
		t.Fatalf("首屏应有全局组, got %q", first)
	}
	// 滚到「查看器」分组所在行:后面的分组应进来、首组应推出去。
	viewerIdx := 0
	for i, l := range lines {
		if ansi.Strip(l) == "  查看器" {
			viewerIdx = i
			break
		}
	}
	scrolled := ansi.Strip(renderViewer(tabs, 0, viewerIdx, 80, 12))
	if !strings.Contains(scrolled, "查看器") || strings.Contains(scrolled, "全局") {
		t.Fatalf("滚动后应见后面分组且不见首组, got %q", scrolled)
	}
}

// 框底键位行上下文化(#42):空闲/打字/菜单/忙/回看各取对应组,且都源自表。
func TestContextKeyHint(t *testing.T) {
	old := keyHintsEnabled
	keyHintsEnabled = true
	defer func() { keyHintsEnabled = old }()
	withTheme(t, theme.Plain())

	idle := ansi.Strip(contextKeyHint(keyCtxIdle, statusTheme))
	if !strings.Contains(idle, "?") || !strings.Contains(idle, "快捷键") {
		t.Fatalf("空闲应显示 ? 快捷键, got %q", idle)
	}
	typing := ansi.Strip(contextKeyHint(keyCtxTyping, statusTheme))
	if !strings.Contains(typing, "Ctrl-J") {
		t.Fatalf("打字应显示编辑键, got %q", typing)
	}
	menu := ansi.Strip(contextKeyHint(keyCtxMenu, statusTheme))
	if !strings.Contains(menu, "Esc") {
		t.Fatalf("菜单应显示菜单键, got %q", menu)
	}
	busy := ansi.Strip(contextKeyHint(keyCtxBusy, statusTheme))
	if !strings.Contains(busy, "打断") {
		t.Fatalf("忙应显示打断键, got %q", busy)
	}
	review := ansi.Strip(contextKeyHint(keyCtxReview, statusTheme))
	if !strings.Contains(review, "PgUp") {
		t.Fatalf("回看应显示翻页键, got %q", review)
	}

	keyHintsEnabled = false
	if got := contextKeyHint(keyCtxIdle, statusTheme); got != "" {
		t.Fatalf("关闭后应无键位行, got %q", got)
	}
}

// ? 仅在空缓冲 + 富编辑下出面板事件;非空缓冲/行模式是普通字符(#42)。
func TestParserHelpEvent(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	if evs := feedAll(t, p, "?"); len(evs) != 1 || evs[0].Kind != evHelp {
		t.Fatalf("空缓冲 ? 应为 evHelp, got %+v", evs)
	}

	p = newInputParser()
	p.SetRich(true)
	p.buf.Insert("abc")
	if evs := feedAll(t, p, "?"); len(evs) != 1 || evs[0].Kind != evEcho || evs[0].Text != "?" {
		t.Fatalf("非空缓冲 ? 应普通字符, got %+v", evs)
	}

	p = newInputParser() // 行模式非 rich
	if evs := feedAll(t, p, "?"); len(evs) != 1 || evs[0].Kind != evEcho {
		t.Fatalf("行模式 ? 应普通字符, got %+v", evs)
	}
}

func TestDispatchHelp(t *testing.T) {
	src := newDispatchSrc()
	src.dispatch([]inputEvent{{Kind: evHelp}})
	select {
	case <-src.Helps():
	default:
		t.Fatal("? 应发面板信号")
	}
}

package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
)

// 回归 P0-1：Init 与空闲斜杠提交后的光标重同步必须严格单次翻转，且在纯 ASCII（无 SGR）下也改变 View 字节，
// 确保 Bubble Tea v2 insertAbove 后一定会重新执行 MoveTo 把物理光标放回输入框行。
func TestCursorSyncSingleFlipAndColorProfileIndependent(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
		lang i18n.Lang
	}{
		{"80x24 zh full-width bottom bar", 80, 24, i18n.LangZH},
		{"80x24 en", 80, 24, i18n.LangEN},
		{"140x36 zh", 140, 36, i18n.LangZH},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(nil)
			m.setLang(tc.lang)
			m.Update(tea.WindowSizeMsg{Width: tc.w, Height: tc.h})

			_ = extractPrintText(m.Init())
			if m.pendingPrintSync != 0 {
				t.Fatalf("Init must leave pendingPrintSync=0 so printLineMessage cannot double-flip with cursorSyncMsg, got %d", m.pendingPrintSync)
			}
			before := m.View()

			// 模拟 printLineMessage 抵达 Update：因 pendingPrintSync==0，不翻转。
			type fakePrintMsg struct{ body string }
			m.Update(fakePrintMsg{body: "header"})
			if m.cursorSyncFlip {
				t.Fatal("printLineMessage flipped cursorSyncFlip prematurely before cursorSyncMsg")
			}

			// 紧随其后的 cursorSyncMsg 精确翻转一次，且剥离 ANSI 后内容也发生不可见变化（兼容 colorprofile.Ascii）。
			m.Update(cursorSyncMsg{})
			if !m.cursorSyncFlip {
				t.Fatal("cursorSyncMsg did not flip cursorSyncFlip")
			}
			after := m.View()
			if ansi.Strip(before.Content) == ansi.Strip(after.Content) {
				t.Fatalf("cursorSync flip produced identical stripped ASCII content; Ascii profile would skip cursor MoveTo")
			}
			beforeLines := strings.Split(ansi.Strip(before.Content), "\n")
			afterLines := strings.Split(ansi.Strip(after.Content), "\n")
			if len(beforeLines) != len(afterLines) {
				t.Fatalf("cursorSync changed View height: %d -> %d", len(beforeLines), len(afterLines))
			}
			for i, l := range afterLines {
				if w := ansi.StringWidth(l); w > tc.w {
					t.Fatalf("line %d width %d > %d: %q", i, w, tc.w, l)
				}
				if strings.TrimRight(l, " ") != strings.TrimRight(beforeLines[i], " ") {
					t.Fatalf("line %d visible text mutated: %q -> %q", i, beforeLines[i], l)
				}
			}

			// 空闲斜杠提交（如 /lang）后仅翻转一次，并忽略终端能力查询回包。
			_ = extractPrintText(m.handleSlash("/lang zh"))
			if m.pendingPrintSync != 1 {
				t.Fatalf("idle slash expected pendingPrintSync=1, got %d", m.pendingPrintSync)
			}
			prevFlip := m.cursorSyncFlip
			m.Update(tea.EnvMsg{"TERM=dumb"})
			if m.pendingPrintSync != 1 || m.cursorSyncFlip != prevFlip {
				t.Fatal("EnvMsg prematurely consumed pendingPrintSync")
			}
			m.Update(fakePrintMsg{body: "slash"})
			if m.pendingPrintSync != 0 || m.cursorSyncFlip == prevFlip {
				t.Fatalf("idle printLineMessage did not flip exactly once: pending=%d flip=%v", m.pendingPrintSync, m.cursorSyncFlip)
			}
		})
	}
}

// 回归 P1 & P0-2：宽度变更时按有界历史精确重算已提交折行行数；纵向缩窗计入滚出填充行防止重复追加空白。
func TestCommittedLinesRecountOnWidthChangeAndVerticalShrink(t *testing.T) {
	m := newTestModel(nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 36})
	_ = extractPrintText(m.commitPrintln(strings.Repeat("中", 41)))
	if m.committedLines != 1 {
		t.Fatalf("width=100 41 CJK chars = %d rows, want 1", m.committedLines)
	}

	// 缩窄到 41 列：41 个中文字符（82 单元格）精确重算为 3 行（20+20+1）。
	m.Update(tea.WindowSizeMsg{Width: 41, Height: 36})
	if m.committedLines != 3 {
		t.Fatalf("width=41 41 CJK chars recounted = %d rows, want 3", m.committedLines)
	}

	// 扩宽回 100 列：精确回落为 1 行。
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 36})
	if m.committedLines != 1 {
		t.Fatalf("width=100 41 CJK chars recounted = %d rows, want 1", m.committedLines)
	}

	// 空闲渲染出底部填充后纵向缩窗 36 -> 8，再扩回 36：已滚出填充行被计入 committedLines，绝不重发 29 行空白。
	_ = m.View()
	if m.lastFillerLines < 20 {
		t.Fatalf("expected large idle filler at 100x36, got %d", m.lastFillerLines)
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 8})
	if m.lastFillerLines != 0 {
		t.Fatalf("lastFillerLines not cleared on shrink: %d", m.lastFillerLines)
	}
	if m.committedLines < 28 {
		t.Fatalf("expected scrolled filler lines accounted on 36->8 shrink, committedLines=%d", m.committedLines)
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 36})
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(lines) > 10 {
		t.Fatalf("re-expanding 8->36 should not re-emit full blank filler on top of scrolled rows, got %d lines", len(lines))
	}
}

// 回归 R2-P1：257 行（1 行 41 个汉字 + 256 行 "x"）未触发饱和，41 -> 42 列重算必须精确为 258 行（2+256）。
func TestCommittedLines257LinesCJKRecount41To42(t *testing.T) {
	m := newTestModel(nil)
	m.Update(tea.WindowSizeMsg{Width: 41, Height: 36})

	block := strings.Repeat("中", 41) + strings.Repeat("\nx", 256)
	_ = extractPrintText(m.commitPrintln(block))
	if m.committedSaturated {
		t.Fatal("257 lines must not saturate before maxTrackedCommittedLines=512")
	}
	if m.committedLines != 259 {
		t.Fatalf("width=41 committedLines = %d, want 259 (3+256)", m.committedLines)
	}

	m.Update(tea.WindowSizeMsg{Width: 42, Height: 36})
	if m.committedLines != 258 {
		t.Fatalf("width=42 recounted committedLines = %d, want 258 (2+256)", m.committedLines)
	}
}

// 回归 R2-P1：达到 maxTrackedCommittedLines（512 行）后进入饱和态，立即释放历史切片并在大终端空闲视图下永久关闭填充。
func TestCommittedLinesSaturationFreesHistoryAndDisablesFiller(t *testing.T) {
	m := newTestModel(nil)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})

	block := "x" + strings.Repeat("\nx", maxTrackedCommittedLines-1)
	_ = extractPrintText(m.commitPrintln(block))
	if !m.committedSaturated {
		t.Fatalf("expected committedSaturated=true after %d lines", maxTrackedCommittedLines)
	}
	if len(m.committedHistory) != 0 {
		t.Fatalf("expected committedHistory freed on saturation, got len=%d", len(m.committedHistory))
	}

	// 饱和后缩放窗口仍保持饱和且空闲大终端（140x36）不插入任何空白填充行。
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
	v := m.View()
	if m.lastFillerLines != 0 {
		t.Fatalf("saturated idle View expected lastFillerLines=0, got %d", m.lastFillerLines)
	}
	lines := strings.Split(ansi.Strip(v.Content), "\n")
	if len(lines) != 4 {
		t.Fatalf("saturated 140x36 idle View expected 4 compact lines (zero filler), got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
}

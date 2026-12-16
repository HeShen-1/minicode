package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const maxTrackedCommittedLines = 256

type cursorSyncMsg struct{}

func cursorSyncCmd() tea.Msg { return cursorSyncMsg{} }

// visualLineRows 按终端等宽单元格逐字素计算单行折行后的真实物理行数，
// 精确处理宽字符（如 41 个 CJK 字符在 41 列终端下按 20+20+1 折为 3 行）。
func visualLineRows(line string, width int) int {
	if width <= 0 {
		return 1
	}
	plain := ansi.Strip(line)
	if plain == "" || ansi.StringWidth(plain) <= width {
		return 1
	}
	rows := 1
	col := 0
	for rest := plain; len(rest) > 0; {
		cluster, rw := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
		if len(cluster) == 0 {
			break
		}
		rest = rest[len(cluster):]
		if rw <= 0 {
			continue
		}
		if col > 0 && col+rw > width {
			rows++
			col = rw
		} else {
			col += rw
		}
	}
	return rows
}

// committedVisualRows 计算一次 tea.Println(block) 在 width 列终端上实际占用的物理行数。
func committedVisualRows(block string, width int) int {
	if block == "" {
		return 0
	}
	rows := 0
	for _, line := range strings.Split(block, "\n") {
		rows += visualLineRows(line, width)
	}
	return rows
}

// commitPrintln 统一封装所有主屏 scrollback 提交，记录有界历史以便缩扩窗时精确重算折行行数。
func (m *Model) commitPrintln(block string) tea.Cmd {
	if block != "" {
		for _, raw := range strings.Split(block, "\n") {
			plain := ansi.Strip(raw)
			m.committedLines += visualLineRows(plain, m.width)
			m.committedHistory = append(m.committedHistory, plain)
			if len(m.committedHistory) > maxTrackedCommittedLines {
				drop := len(m.committedHistory) - maxTrackedCommittedLines
				m.committedOverflow += drop
				m.committedHistory = m.committedHistory[drop:]
			}
		}
		if !m.running {
			m.pendingPrintSync++
		}
	}
	return tea.Println(block)
}

func (m *Model) recountCommittedLines(width int) int {
	if len(m.committedHistory) == 0 && m.committedOverflow == 0 {
		return m.committedLines
	}
	total := m.committedOverflow
	for _, line := range m.committedHistory {
		total += visualLineRows(line, width)
	}
	return total
}

// onResizeCommitted 在窗口尺寸变化后重算折行行数，并把缩窗前已滚动进入 scrollback 的填充行计入偏移。
func (m *Model) onResizeCommitted(oldW, oldH, newW, newH int) {
	m.pendingPrintSync = 0
	if newW != oldW {
		m.committedLines = m.recountCommittedLines(newW)
	}
	if newH < oldH && m.lastFillerLines > 0 {
		scrolled := min(m.lastFillerLines, oldH-newH)
		m.committedOverflow += scrolled
		m.committedLines += scrolled
		m.lastFillerLines = 0
	}
}

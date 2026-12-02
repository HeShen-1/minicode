package tui

import "github.com/charmbracelet/x/ansi"

// TerminalWidth 为需要单物理行的输出兼顾字符簇与 wcwidth 终端(#98)。
func TerminalWidth(s string) int {
	return max(ansi.StringWidth(s), ansi.StringWidthWc(s))
}

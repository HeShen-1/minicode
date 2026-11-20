// todopanel.go — #47 todo 常驻面板与全屏面板。
package main

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/todos"
)

// todoPanel 常驻压缩面板的一行(#47):「进行中项 + n/m 进度」。
// 只在 alt-screen + 非 plain 主题返回文本;plain / line-mode 返回空串,零字节变化。
func todoPanel(store *todos.Store) string {
	if store == nil || statusTheme.Name == "plain" {
		return ""
	}
	active, done, total := store.Summary()
	if total == 0 {
		return ""
	}
	if active == "" {
		active = "无进行中项"
	}
	a := []rune(active)
	if len(a) > 16 {
		active = string(a[:16]) + "…"
	}
	glyph := lipgloss.NewStyle().Foreground(lipgloss.Color(statusTheme.Colors.Accent)).Render("▸")
	count := lipgloss.NewStyle().Foreground(lipgloss.Color(statusTheme.Colors.Dim)).Render(fmt.Sprintf("%d/%d", done, total))
	return glyph + " " + active + " · " + count
}

// todoPanelLines 全屏 Ctrl+T 面板的行(#47):状态字形 + 内容,↑↓ 由 viewer 滚动。
func todoPanelLines(store *todos.Store) []string {
	items := store.Current()
	if len(items) == 0 {
		return []string{"", "  （暂无 todo）", "", "  多步骤任务里让模型写 todo,这里实时显示。"}
	}
	lines := []string{fmt.Sprintf("  todo %d 项", len(items)), ""}
	for _, it := range items {
		glyph := "·"
		color := statusTheme.Colors.Dim
		switch it.Status {
		case todos.InProgress:
			glyph, color = "▸", statusTheme.Colors.Accent
		case todos.Done:
			glyph, color = "✔", statusTheme.Colors.Ok
		case todos.Pending:
			glyph, color = "○", statusTheme.Colors.Faint
		}
		if statusTheme.Name == "plain" {
			lines = append(lines, "  "+glyph+" "+it.Content)
			continue
		}
		lines = append(lines, "  "+lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(glyph)+" "+it.Content)
	}
	active, done, total := store.Summary()
	lines = append(lines, "", strings.Repeat(" ", 2)+fmt.Sprintf("进度 %d/%d · 进行中:%s", done, total, active))
	return lines
}

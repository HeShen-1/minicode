// Package ui 提供基于 Bubble Tea v2 的主屏流式终端界面（蓝图 §5）。
package ui

import (
	"charm.land/lipgloss/v2"
)

// Palette 定义单一克制语义配色，自动适配浅色与深色终端背景（蓝图 §5.1）。
// 所有状态同时携带可见符号（●/✓/✗/▸/+/-），不依赖颜色作为唯一区分手段。
type Palette struct {
	IsDark bool

	Brand      lipgloss.Style // 头部产品名与 H1 主标题
	Muted      lipgloss.Style // 元信息、分隔符、按键提示、隐藏行说明
	Prompt     lipgloss.Style // 输入提示符 ›
	Heading    lipgloss.Style // H2 标题与表头
	HeadingSub lipgloss.Style // H3+ 次级标题
	Bold       lipgloss.Style // Markdown 粗体
	Italic     lipgloss.Style // Markdown 斜体
	Code       lipgloss.Style // 代码块正文与命令目标
	InlineCode lipgloss.Style // 行内代码高亮（剥离反引号后在浅/深终端均清晰可辨）
	Gutter     lipgloss.Style // 代码块/引用竖线与细分隔线
	Added      lipgloss.Style // Diff 新增行 (+)
	Removed    lipgloss.Style // Diff 删除行 (-)
	Hunk       lipgloss.Style // Diff hunk 头 (@@)
	OK         lipgloss.Style // 成功状态标记 (✓ / ●)
	Warn       lipgloss.Style // 审批与警告标记 (▸)
	Err        lipgloss.Style // 错误与拒绝标记 (✗)
	Select     lipgloss.Style // 审批与候选当前选中项
	Option     lipgloss.Style // 审批未选中项
	Disable    lipgloss.Style // 审批不可用项
}

// NewPalette 根据终端明暗背景生成高可读性的克制语义样式。
func NewPalette(isDark bool) Palette {
	ld := lipgloss.LightDark(isDark)

	muted := ld(lipgloss.Color("#666666"), lipgloss.Color("#8B949E"))
	accent := ld(lipgloss.Color("#0B57D0"), lipgloss.Color("#79C0FF"))
	codeFg := ld(lipgloss.Color("#1F2328"), lipgloss.Color("#D2A8FF"))
	inlineCodeFg := ld(lipgloss.Color("#953800"), lipgloss.Color("#D2A8FF"))
	inlineCodeBg := ld(lipgloss.Color("#EEF1F4"), lipgloss.Color("#262C36"))
	gutterFg := ld(lipgloss.Color("#9AA0A6"), lipgloss.Color("#484F58"))
	okFg := ld(lipgloss.Color("#137333"), lipgloss.Color("#56D364"))
	warnFg := ld(lipgloss.Color("#B06000"), lipgloss.Color("#E3B341"))
	errFg := ld(lipgloss.Color("#C5221F"), lipgloss.Color("#F85149"))
	hunkFg := ld(lipgloss.Color("#00639B"), lipgloss.Color("#58A6FF"))
	selBg := ld(lipgloss.Color("#D2E3FC"), lipgloss.Color("#1F6FEB"))
	selFg := ld(lipgloss.Color("#041E49"), lipgloss.Color("#FFFFFF"))

	return Palette{
		IsDark:     isDark,
		Brand:      lipgloss.NewStyle().Bold(true).Foreground(accent),
		Muted:      lipgloss.NewStyle().Foreground(muted),
		Prompt:     lipgloss.NewStyle().Bold(true).Foreground(accent),
		Heading:    lipgloss.NewStyle().Bold(true).Foreground(hunkFg),
		HeadingSub: lipgloss.NewStyle().Bold(true),
		Bold:       lipgloss.NewStyle().Bold(true),
		Italic:     lipgloss.NewStyle().Italic(true),
		Code:       lipgloss.NewStyle().Foreground(codeFg),
		InlineCode: lipgloss.NewStyle().Foreground(inlineCodeFg).Background(inlineCodeBg),
		Gutter:     lipgloss.NewStyle().Foreground(gutterFg),
		Added:      lipgloss.NewStyle().Foreground(okFg),
		Removed:    lipgloss.NewStyle().Foreground(errFg),
		Hunk:       lipgloss.NewStyle().Foreground(hunkFg),
		OK:         lipgloss.NewStyle().Foreground(okFg),
		Warn:       lipgloss.NewStyle().Bold(true).Foreground(warnFg),
		Err:        lipgloss.NewStyle().Foreground(errFg),
		Select:     lipgloss.NewStyle().Bold(true).Foreground(selFg).Background(selBg).Padding(0, 1),
		Option:     lipgloss.NewStyle().Foreground(muted).Padding(0, 1),
		Disable:    lipgloss.NewStyle().Foreground(gutterFg).Strikethrough(true).Padding(0, 1),
	}
}

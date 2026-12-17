// Package ui 提供基于 Bubble Tea v2 的主屏流式终端界面（蓝图 §5）。
package ui

import (
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// Palette 定义单一克制语义配色，自动适配浅色与深色终端背景（蓝图 §5.1）。
// 所有状态同时携带可见符号（●/✓/✗/▸/+/-/⎇/◆），不依赖颜色作为唯一区分手段；
// 当 Plain 为 true（如 NO_COLOR 或 Ascii 终端）时，色带自动退化为 · 连接的纯文本。
type Palette struct {
	IsDark bool
	Plain  bool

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

	// Starship 风格语义色带胶囊（浅色与深色终端均经对比度调校，零 Nerd Font 私有区字符）。
	PillBrand       lipgloss.Style
	PillDir         lipgloss.Style
	PillGitClean    lipgloss.Style
	PillGitDirty    lipgloss.Style
	PillRuntime     lipgloss.Style
	PillModel       lipgloss.Style
	PillEffort      lipgloss.Style
	PillModeDefault lipgloss.Style
	PillModeWork    lipgloss.Style
	PillModePlan    lipgloss.Style
	PillModeYolo    lipgloss.Style

	// 横轴 /effort 滑块已达轨道与未达轨道样式。
	EffortTrackActive lipgloss.Style
	EffortTrackMuted  lipgloss.Style
}

// NewPalette 根据终端明暗背景生成高可读性的克制语义样式。
func NewPalette(isDark bool) Palette {
	ld := lipgloss.LightDark(isDark)

	muted := ld(lipgloss.Color("#5F6672"), lipgloss.Color("#8B949E"))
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

	// Starship 语义胶囊：浅色终端采用柔和粉彩底 + 高对比深字；深色终端采用深色底 + 明亮字。
	pillBrandBg := ld(lipgloss.Color("#2B4ACB"), lipgloss.Color("#3B5BDB"))
	pillBrandFg := lipgloss.Color("#FFFFFF")

	pillDirBg := ld(lipgloss.Color("#E4ECF7"), lipgloss.Color("#21262D"))
	pillDirFg := ld(lipgloss.Color("#1E293B"), lipgloss.Color("#E6EDF3"))

	pillGitCleanBg := ld(lipgloss.Color("#DCFCE7"), lipgloss.Color("#163324"))
	pillGitCleanFg := ld(lipgloss.Color("#14532D"), lipgloss.Color("#7EE787"))

	pillGitDirtyBg := ld(lipgloss.Color("#FEF3C7"), lipgloss.Color("#3B2C12"))
	pillGitDirtyFg := ld(lipgloss.Color("#92400E"), lipgloss.Color("#F2CC60"))

	pillRuntimeBg := ld(lipgloss.Color("#CCFBF1"), lipgloss.Color("#132F35"))
	pillRuntimeFg := ld(lipgloss.Color("#115E59"), lipgloss.Color("#56D4DD"))

	pillModelBg := ld(lipgloss.Color("#EDE9FE"), lipgloss.Color("#2A2140"))
	pillModelFg := ld(lipgloss.Color("#4C1D95"), lipgloss.Color("#D2A8FF"))

	pillEffortBg := ld(lipgloss.Color("#FFEDD5"), lipgloss.Color("#3A2416"))
	pillEffortFg := ld(lipgloss.Color("#9A3412"), lipgloss.Color("#FFA657"))

	pillModeDefaultBg := ld(lipgloss.Color("#DBEAFE"), lipgloss.Color("#162C46"))
	pillModeDefaultFg := ld(lipgloss.Color("#1D4ED8"), lipgloss.Color("#79C0FF"))

	pillModeWorkBg := ld(lipgloss.Color("#DCFCE7"), lipgloss.Color("#163324"))
	pillModeWorkFg := ld(lipgloss.Color("#15803D"), lipgloss.Color("#56D364"))

	pillModePlanBg := ld(lipgloss.Color("#CFFAFE"), lipgloss.Color("#12303A"))
	pillModePlanFg := ld(lipgloss.Color("#0E7490"), lipgloss.Color("#39C5CF"))

	pillModeYoloBg := ld(lipgloss.Color("#FEE2E2"), lipgloss.Color("#421B1E"))
	pillModeYoloFg := ld(lipgloss.Color("#B91C1C"), lipgloss.Color("#FF7B72"))

	effortActiveFg := ld(lipgloss.Color("#5B21B6"), lipgloss.Color("#A5B4FC"))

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

		PillBrand:       lipgloss.NewStyle().Bold(true).Foreground(pillBrandFg).Background(pillBrandBg),
		PillDir:         lipgloss.NewStyle().Foreground(pillDirFg).Background(pillDirBg),
		PillGitClean:    lipgloss.NewStyle().Foreground(pillGitCleanFg).Background(pillGitCleanBg),
		PillGitDirty:    lipgloss.NewStyle().Bold(true).Foreground(pillGitDirtyFg).Background(pillGitDirtyBg),
		PillRuntime:     lipgloss.NewStyle().Foreground(pillRuntimeFg).Background(pillRuntimeBg),
		PillModel:       lipgloss.NewStyle().Foreground(pillModelFg).Background(pillModelBg),
		PillEffort:      lipgloss.NewStyle().Bold(true).Foreground(pillEffortFg).Background(pillEffortBg),
		PillModeDefault: lipgloss.NewStyle().Bold(true).Foreground(pillModeDefaultFg).Background(pillModeDefaultBg),
		PillModeWork:    lipgloss.NewStyle().Bold(true).Foreground(pillModeWorkFg).Background(pillModeWorkBg),
		PillModePlan:    lipgloss.NewStyle().Bold(true).Foreground(pillModePlanFg).Background(pillModePlanBg),
		PillModeYolo:    lipgloss.NewStyle().Bold(true).Foreground(pillModeYoloFg).Background(pillModeYoloBg),

		EffortTrackActive: lipgloss.NewStyle().Bold(true).Foreground(effortActiveFg),
		EffortTrackMuted:  lipgloss.NewStyle().Foreground(gutterFg),
	}
}

// ModePill 返回对应权限档位的语义色带胶囊样式（default 蓝 / work 绿 / plan 青 / yolo 暖红）。
func (p Palette) ModePill(mode string) lipgloss.Style {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "work":
		return p.PillModeWork
	case "plan":
		return p.PillModePlan
	case "yolo":
		return p.PillModeYolo
	default:
		return p.PillModeDefault
	}
}

// isPlainTerminal 统一判定纯文本降级条件（Ascii/NoTTY、NO_COLOR 或 TERM=dumb），
// 确保顶部启动色带与底部状态栏在哑终端下使用一致的纯文本 · 分隔风格（P1-2）。
func isPlainTerminal(profile *colorprofile.Profile) bool {
	if profile != nil && (*profile == colorprofile.Ascii || *profile == colorprofile.NoTTY) {
		return true
	}
	return os.Getenv("NO_COLOR") != "" || strings.EqualFold(strings.TrimSpace(os.Getenv("TERM")), "dumb")
}

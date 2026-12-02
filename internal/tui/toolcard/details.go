package toolcard

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/tui"
)

// detailMaxLines 展开明细上限:再长就截断,不让一次工具刷满屏。
const detailMaxLines = 30

const compactRail = "  └─ "

// CompactBodyWidth 让宿主在渲染差异前为工具卡树轨保留空间(#98)。
func CompactBodyWidth(width int) int {
	return max(0, width-len("     "))
}

// CompactPreview 拼装树轨,防止带颜色的长行在子块内折成多行(#98)。
func CompactPreview(cfg Config, st State, width int) []string {
	if cfg.Theme.Name == "plain" || st.IsErr || st.Denied || width < 1 || len(st.CompactDiff) == 0 {
		return nil
	}
	rows := make([]string, 0, len(st.CompactDiff))
	for i, line := range st.CompactDiff {
		row := line
		if CompactBodyWidth(width) > 0 {
			row = detailRail(cfg, i) + line
		}
		if tui.TerminalWidth(row) > width {
			row = "…" // #98:上游已做保簇裁剪,兜底避免对着色后的行再拆簇。
		}
		rows = append(rows, row)
	}
	return rows
}

// Details 展开明细:write/edit 走统一 diff(宿主预渲染好的 st.Diff.Lines),
// 其余显示完整输出。未取得旧快照时只给一句降级说明,绝不把空串当旧内容
// 做整文件 diff。没有可展开内容时返回 nil。
func Details(cfg Config, st State) []string {
	if st.Name == "write_file" || st.Name == "edit_file" {
		if st.IsErr {
			return nil
		}
		if !diffReady(st.Diff) {
			return []string{dimStyle(cfg).Render("  └─ 仅预览:文件过大,未生成 diff")}
		}
		return diffDetails(cfg, st.Diff.Lines)
	}
	if strings.TrimSpace(st.Output) == "" {
		return nil
	}
	return outputDetails(cfg, st.Output)
}

// diffReady 报告 write/edit 的两侧快照都可信,可以给出真实 diff。
func diffReady(d Diff) bool {
	return d.OldKnown && d.NewKnown
}

// diffDetails 给宿主预渲染的 diff 行(#50:与全屏查看器同一渲染结果)加轨道
// 前缀并截断。空 = 新旧内容相同,没有可展开的东西。
func diffDetails(cfg Config, lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	var out []string
	for i, ln := range lines {
		if len(out) >= detailMaxLines {
			out = append(out, dimStyle(cfg).Render("  …"))
			break
		}
		out = append(out, detailRail(cfg, i)+ln)
	}
	return out
}

func detailRail(cfg Config, index int) string {
	if index == 0 {
		return dimStyle(cfg).Render(compactRail)
	}
	return dimStyle(cfg).Render("     ")
}

// outputDetails 完整输出加轨道前缀并截断。
func outputDetails(cfg Config, output string) []string {
	raw := tui.Strip(output)
	raw = strings.TrimRight(raw, "\n")
	if raw == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	var out []string
	for i, ln := range lines {
		if len(out) >= detailMaxLines {
			out = append(out, dimStyle(cfg).Render("  …"))
			break
		}
		rail := "  └─ "
		if i > 0 {
			rail = "     "
		}
		// 单行超宽交给 repaint 的 tui.FitHead,这里只保留原始文本。
		out = append(out, dimStyle(cfg).Render(rail)+ln)
	}
	return out
}

// dimStyle 与主题的暗级色同源;空色 = 无样式(自定义主题可以只设部分令牌)。
func dimStyle(cfg Config) lipgloss.Style {
	if cfg.Theme.Colors.Dim != "" {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(cfg.Theme.Colors.Dim))
	}
	return lipgloss.NewStyle()
}

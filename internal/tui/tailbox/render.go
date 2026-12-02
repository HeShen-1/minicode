package tailbox

import (
	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// Options 只描述正文;耗时、折叠标记和退出状态由工具卡标题显示(#101)。
type Options struct {
	Theme     theme.Theme
	Width     int
	MaxLines  int
	Collapsed bool
	IsError   bool
}

// Render 渲染已净化快照。对于同一快照,按宽重排时行数恒定(#102)。
func Render(lines []Line, opts Options) []string {
	if opts.Collapsed || opts.MaxLines <= 0 || len(lines) == 0 {
		return nil
	}
	lines = lines[max(0, len(lines)-opts.MaxLines):]
	rows := make([]string, len(lines))
	limit := opts.Width - 1 // #101:给终端 pending-wrap 留一列。
	if limit < 1 {
		return rows
	}
	style := lipgloss.NewStyle()
	if opts.Theme.Name != "plain" {
		color := opts.Theme.Colors.Dim
		if opts.IsError {
			color = opts.Theme.Colors.Err
		}
		if color != "" {
			style = style.Foreground(lipgloss.Color(color))
		}
	}
	for i, line := range lines {
		rail := "  │  "
		if i == 0 {
			rail = "  └─ "
		}
		room := limit - tui.TerminalWidth(rail)
		row := "…"
		if room >= 1 {
			row = rail + fitLine(line, room)
		}
		rows[i] = style.Render(row)
		if tui.TerminalWidth(rows[i]) > limit {
			rows[i] = style.Render("…")
		}
	}
	return rows
}

func fitLine(line Line, width int) string {
	end, ellipsisAt, cells, state := 0, 0, 0, -1
	withEllipsis := width - tui.TerminalWidth("…")
	for rest := line.Text; rest != ""; {
		var cluster string
		cluster, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		// 字节上限处的末簇可能被截成半簇,只保留确定完整的前缀。
		if line.Truncated && rest == "" {
			break
		}
		cells += tui.TerminalWidth(cluster)
		if cells > width {
			return line.Text[:ellipsisAt] + "…"
		}
		end += len(cluster)
		if cells <= withEllipsis {
			ellipsisAt = end
		}
	}
	if line.Truncated {
		return line.Text[:ellipsisAt] + "…"
	}
	return line.Text
}

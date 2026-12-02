package toolcard

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/tui"
)

// ExplorationRow 是一项逻辑行；宿主按终端宽重折时保留后续行的树轨。
type ExplorationRow struct {
	Text, Lead, Follow string
}

// ExplorationRows 只画真实运行项和失败项；成功项以总数呈现(#106)。
func ExplorationRows(cfg Config, total int, failures []string, running string) []ExplorationRow {
	th := cfg.Theme
	dim := dimStyle(cfg)
	ok := explorationStyle(th.Colors.Ok)
	err := explorationStyle(th.Colors.Err)
	warn := explorationStyle(th.Colors.Warn)
	glyph := ok.Render(th.ToolGlyphOk)
	if running != "" {
		glyph = warn.Render(th.ToolGlyphRun)
	} else if len(failures) > 0 {
		glyph = err.Render(th.ToolGlyphErr)
	}
	head := fmt.Sprintf("  %s 探索 %d 项", glyph, total)
	addCount := func(count int, label string, style lipgloss.Style) {
		if count > 0 {
			head += dim.Render(" · ") + style.Render(fmt.Sprintf("%d %s", count, label))
		}
	}
	active := 0
	if running != "" {
		active = 1
	}
	addCount(total-len(failures)-active, "成功", ok)
	addCount(len(failures), "失败", err)
	addCount(active, "运行中", warn)
	rows := []ExplorationRow{{Text: head}}
	for i, text := range failures {
		lead, follow := "  ├─ ", "  │  "
		if i == len(failures)-1 && active == 0 {
			lead, follow = "  └─ ", "     "
		}
		rows = append(rows, ExplorationRow{Text: text, Lead: dim.Render(lead), Follow: dim.Render(follow)})
	}
	if active > 0 {
		rows = append(rows, ExplorationRow{Text: running, Lead: dim.Render("  └─ "), Follow: "     "})
	}
	return rows
}

func ExplorationRunning(cfg Config, st State) string {
	return explorationStyle(cfg.Theme.Colors.Warn).Render(cfg.Theme.ToolGlyphRun) + " " +
		explorationCall(cfg, st) + dimStyle(cfg).Render(" → 运行中…")
}

func ExplorationFailure(cfg Config, st State) string {
	th := cfg.Theme
	err := explorationStyle(th.Colors.Err)
	reason := st.Output // 使用工具原始错误，短预览可能只剩路径的一部分。
	if reason == "" {
		reason = st.Preview
	}
	line := err.Render(th.ToolGlyphErr) + " " + explorationCall(cfg, st)
	if reason != "" {
		line += dimStyle(cfg).Render(" → ") + err.Render(tui.LinkifyPaths(explorationText(reason), cfg.LinkBase, cfg.Links))
	}
	return line
}

// ExplorationTitle 是查看器独立标题，分页参数留在标题而非可淘汰的明细。
func ExplorationTitle(cfg Config, st State) string {
	th := cfg.Theme
	glyph, color := th.ToolGlyphOk, th.Colors.Ok
	if st.IsErr {
		glyph, color = th.ToolGlyphErr, th.Colors.Err
	}
	line := explorationStyle(color).Render(glyph) + " " + explorationCall(cfg, st)
	if !st.IsErr && st.Preview != "" && (st.Name == "glob" || st.Name == "grep") {
		line += dimStyle(cfg).Render(" → " + tui.LinkifyPaths(explorationText(st.Preview), cfg.LinkBase, cfg.Links))
	}
	if elapsed := th.RenderToolDuration(st.Duration); elapsed != "" {
		line += dimStyle(cfg).Render(" · ") + elapsed
	}
	return line
}

func explorationCall(cfg Config, st State) string {
	primary := "pattern"
	var keys []string
	switch st.Name {
	case "glob":
		keys = []string{"path"}
	case "grep":
		keys = []string{"path", "mode", "head_limit"}
	case "read_file":
		primary = "path"
		keys = []string{"offset", "limit"}
	}
	var args []string
	if value, ok := st.Input[primary]; ok {
		args = append(args, explorationArgument(fmt.Sprint(value)))
	}
	for _, key := range keys {
		if value, ok := st.Input[key]; ok {
			args = append(args, key+"="+explorationArgument(fmt.Sprint(value)))
		}
	}
	input := tui.LinkifyPaths(strings.Join(args, ", "), cfg.LinkBase, cfg.Links)
	return explorationStyle(cfg.Theme.ToolColor(st.Name)).Render(st.Name) + dimStyle(cfg).Render("("+input+")")
}

func explorationArgument(s string) string {
	// #106:保留搜索表达式的语义空白，且不让参数内的控制字符进入终端。
	if strings.TrimSpace(s) != s || strings.HasPrefix(s, "\"") || strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || (r != ' ' && unicode.IsSpace(r))
	}) {
		return strconv.Quote(s)
	}
	return s
}

func explorationText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' ' // 工具错误保留为一项，交给宿主按显示列宽折行。
		}
		return r
	}, tui.Strip(s)))
}

func explorationStyle(color string) lipgloss.Style {
	if color == "" {
		return lipgloss.NewStyle()
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color))
}

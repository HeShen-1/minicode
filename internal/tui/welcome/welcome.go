// Package welcome 是欢迎卡组件(#93 / 规格 #92)。
//
// 欢迎卡 = 欢迎态第一屏,只放屏幕上别处没有的事实,缺失即隐,恒 5 行
// (#93 / #92):4 行双栏卡片(上边框、两行内容、下边框)加 1 行欢迎专用
// 提示,与被它替换的 5 行字标同高,所以首问提交后按块 ID 收起的机制不动。
// 纯函数组件(ADR-0001):显式入参 → 行切片,不持状态、不读全局、不做 IO;
// git 脏计数、上次会话、指令文件、MCP 个数全部由宿主取好作为事实传入。
package welcome

import (
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// Config 渲染所需的配置:当前主题 + 键位提示开关 + help 动作的当前键名。
type Config struct {
	Theme        theme.Theme
	ShowKeyHints bool
	HelpKey      string // keyLabelFor("help"),如 "?";空 = 省略键位面板那条
}

// Git 工作区事实:Branch 空 = 非 git 目录 → 该格留空。
type Git struct {
	Branch         string
	Added, Changed int // + = 未跟踪 + 已暂存新增;~ = 其余改动
}

// Instructions 指令文件事实:Source 空 = 没载入 → 该格留空。
type Instructions struct {
	Source    string // 来源文件名,如 AGENTS.md
	Truncated bool   // 超预算截断
}

// Session 上一次会话:显示名取 Name,否则取首问摘要 Summary。
type Session struct {
	Name, Summary string
	StartedAt     time.Time
}

// Facts 欢迎卡只收屏幕上别处没有的事实;缺的自然隐去。
type Facts struct {
	Git          Git
	Instructions Instructions
	MCPServers   int       // 0 = 不显示
	Version      string    // 空 = 不显示
	Last         *Session  // nil = 留空
	Now          time.Time // 算「距今」用;由调用方传入以保持纯函数
}

const (
	maxWidth     = 80 // 欢迎区封顶列数(#93)
	twoColInner  = 60 // 内宽 ≥ 60 才分两栏,否则整栏丢右栏(不折行、不增高)
	iconMinWidth = 50
	iconWidth    = 8
	iconGap      = "  "
	ellipsis     = "…"
)

// seg 一段着色文本:colour 为空(plain)则不着色。
type seg struct{ colour, text string }

// Render 渲染欢迎卡:恒 5 行(ShowKeyHints 关时 4 行),宽 = min(w, 80);
// w ≤ 0 返回 nil。前 4 行铺满宽度,提示行左对齐不补齐。
func Render(w int, cfg Config, f Facts) []string {
	if w <= 0 {
		return nil
	}
	W := min(w, maxWidth)
	cardWidth := W
	if W >= iconMinWidth {
		// #108：先给图标留列，再按卡片内宽分栏，避免主体折行。
		cardWidth -= iconWidth + len(iconGap)
	}
	inner := max(cardWidth-2, 0)
	two := inner >= twoColInner
	left := inner
	if two {
		left = inner / 2
	}
	right := inner - left - 1
	c := cfg.Theme.Colors

	// 一格 = 1 空格 + 文本(按显示宽度截到 col-2)+ 补齐空格;col ≤ 0 没有内容。
	cell := func(col int, segs []seg) string {
		switch {
		case col < 1:
			return ""
		case col == 1:
			return " "
		}
		text := fitSegs(segs, col-2)
		pad := col - 1 - uniseg.StringWidth(tui.Strip(text))
		return " " + text + strings.Repeat(" ", pad)
	}
	row := func(l, r []seg) string {
		b := strings.Builder{}
		b.WriteString(styled(c.Faint, "│"))
		b.WriteString(cell(left, l))
		if two {
			b.WriteString(styled(c.Faint, "│"))
			b.WriteString(cell(right, r))
		}
		b.WriteString(styled(c.Faint, "│"))
		return b.String()
	}

	if W == 1 { // 退化:只剩一个角 / 一条竖边,仍恒 4(+1)行、每行 1 格
		lines := []string{styled(c.Faint, "╭"), styled(c.Faint, "│"), styled(c.Faint, "│"), styled(c.Faint, "╰")}
		if cfg.ShowKeyHints {
			lines = append(lines, "")
		}
		return lines
	}
	lines := []string{
		styled(c.Faint, border("╭", "┬", "╮", left, right, two)),
		row(gitSegs(cfg, f), sessionSegs(c, f)),
		row(instrSegs(c, f), miscSegs(c, f)),
		styled(c.Faint, border("╰", "┴", "╯", left, right, two)),
	}
	if W >= iconMinWidth {
		for i, icon := range sunMoonIcon(c) {
			lines[i] = icon + iconGap + lines[i]
		}
	}
	if cfg.ShowKeyHints {
		lines = append(lines, hintLine(W, cfg, f, c))
	}
	return lines
}

// sunMoonIcon 沿用 docs/assets/icon.md 的四分块字形(#108)。颜色随主题派生。
func sunMoonIcon(c theme.Colors) [4]string {
	return [4]string{
		" " + styled(c.Fg, "▄█▛▀▘") + "  ",
		styled(c.Fg, "▐█") + "  " + styled(c.Accent, "▟█▙") + " ",
		styled(c.Fg, "▐█") + "  " + styled(c.Accent, "▜█▛") + " ",
		" " + styled(c.Fg, "▀█▙▄▖") + "  ",
	}
}

// styled 单段着色:颜色令牌为空(plain)或文本为空 → 原样,零 SGR。
func styled(colour, s string) string {
	if colour == "" || s == "" {
		return s
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(colour)).Render(s)
}

// border 上下边框:单栏 ╭──╮,双栏在左右栏之间加 ┬ / ┴(与内容行的 │ 对齐)。
func border(l, mid, r string, left, right int, two bool) string {
	if !two {
		return l + strings.Repeat("─", left) + r
	}
	return l + strings.Repeat("─", left) + mid + strings.Repeat("─", right) + r
}

// gitSegs 左栏第 1 行:<字形> <分支> [+n] [~n];非 git 留空。字形取主题的
// StatusGitGlyph(与底栏同源),没配退回 git。
func gitSegs(cfg Config, f Facts) []seg {
	if f.Git.Branch == "" {
		return nil
	}
	c := cfg.Theme.Colors
	glyph := cfg.Theme.StatusGitGlyph
	if glyph == "" {
		glyph = "git"
	}
	out := []seg{{c.Faint, glyph}, {c.Fg, " " + f.Git.Branch}}
	if f.Git.Added > 0 {
		out = append(out, seg{c.Warn, " +" + strconv.Itoa(f.Git.Added)})
	}
	if f.Git.Changed > 0 {
		out = append(out, seg{c.Warn, " ~" + strconv.Itoa(f.Git.Changed)})
	}
	return out
}

// sessionSegs 右栏第 1 行:上次 · <名> · <距今>;没有上次留空。
func sessionSegs(c theme.Colors, f Facts) []seg {
	if f.Last == nil {
		return nil
	}
	name := f.Last.Name
	if name == "" {
		name = f.Last.Summary
	}
	return []seg{{c.Faint, "上次 · "}, {c.Fg, name}, {c.Faint, " · " + age(f.Now, f.Last.StartedAt)}}
}

// instrSegs 左栏第 2 行:<来源> 已载 [· 已截断];没载入留空。
func instrSegs(c theme.Colors, f Facts) []seg {
	if f.Instructions.Source == "" {
		return nil
	}
	out := []seg{{c.Fg, f.Instructions.Source}, {c.Faint, " 已载"}}
	if f.Instructions.Truncated {
		out = append(out, seg{c.Warn, " · 已截断"})
	}
	return out
}

// miscSegs 右栏第 2 行:MCP <n> · v<版本>;两者都没有留空,分隔点只在两项都有时出。
func miscSegs(c theme.Colors, f Facts) []seg {
	var out []seg
	if f.MCPServers > 0 {
		out = append(out, seg{c.Faint, "MCP "}, seg{c.Fg, strconv.Itoa(f.MCPServers)})
	}
	if f.Version != "" {
		if len(out) > 0 {
			out = append(out, seg{c.Faint, " · "})
		}
		out = append(out, seg{c.Fg, "v" + f.Version})
	}
	return out
}

// age 距今:<1m / Nm / Nh / Nd;超过 7 天退回 MM-DD。
func age(now, started time.Time) string {
	d := now.Sub(started)
	switch {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	case d < 7*24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	return started.Format("01-02")
}

// hintLine 欢迎专用提示:两个前导空格 + 条目(2 空格相隔),整行 Dim 色,
// 左对齐不补齐。顺序固定:键位面板 / 有上次才有的 /resume / 没指令文件才有的
// /init;放不下时复用底边框的整条省略规则(从右丢整条,绝不截半条)。
func hintLine(w int, cfg Config, f Facts, c theme.Colors) string {
	var items []string
	if cfg.HelpKey != "" {
		items = append(items, cfg.HelpKey+" 键位面板")
	}
	if f.Last != nil {
		items = append(items, "/resume 续上次")
	}
	if f.Instructions.Source == "" {
		items = append(items, "/init 生成指令文件")
	}
	items = tui.FitHints(items, w-2)
	if len(items) == 0 {
		return "" // 第 5 行只取决于开关,不取决于事实:没有条目也是一行空的
	}
	return "  " + styled(c.Dim, strings.Join(items, "  "))
}

// fitSegs 把一段段纯文本按显示宽度截断(尾部加 …,不劈 grapheme)后再给
// 幸存的段着色:先截纯文本再着色,省略号跟随被截处的颜色。
func fitSegs(segs []seg, limit int) string {
	var plain strings.Builder
	for _, s := range segs {
		plain.WriteString(s.text)
	}
	full := plain.String()
	if uniseg.StringWidth(full) <= limit {
		var b strings.Builder
		for _, s := range segs {
			b.WriteString(styled(s.colour, s.text))
		}
		return b.String()
	}
	// 省略号占 1 格:正文最多留 limit-1 格,在 grapheme 边界切。
	keep := trimDanglingSep(truncateBytes(full, limit-1))
	var b strings.Builder
	rest := keep
	for i, s := range segs {
		if len(rest) >= len(s.text) {
			b.WriteString(styled(s.colour, s.text))
			rest = rest[len(s.text):]
			continue
		}
		b.WriteString(styled(s.colour, s.text[:len(rest)]))
		// 截在本段里:… 跟本段色;分隔点 / 运算符修剪后 rest 已空、正好落在段边界上:
		// … 紧贴的是上一段的文字,跟上一段色——两种情况都是「被截处的颜色」。
		colour := s.colour
		if len(rest) == 0 && i > 0 {
			colour = segs[i-1].colour
		}
		b.WriteString(styled(colour, ellipsis))
		break
	}
	return b.String()
}

// truncateBytes 纯文本按显示宽保留头部(最多 limit 格),在 grapheme 边界切。
func truncateBytes(s string, limit int) string {
	if limit < 1 {
		return ""
	}
	var b strings.Builder
	acc := 0
	rest := s
	for len(rest) > 0 {
		cluster, next, cw, _ := uniseg.FirstGraphemeClusterInString(rest, -1) // 返回序:cluster, rest, 宽度, 新状态
		if acc+cw > limit {
			break
		}
		b.WriteString(cluster)
		acc += cw
		rest = next
	}
	return b.String()
}

// trimDanglingSep 截点落在 " · " 分隔点或 " +n" / " ~n" 计数运算符里时不留半截
// (悬空分隔,#85 同类):去掉尾部空格,再以 " ·" / " +" / " ~" 结尾就连它前面的
// 空格一起去掉,让 … 紧贴上一个值。这三种符号在格里总是带前导空格出现;前面没有
// 空格的尾字符属于值本身(如分支名 c++/parser),不动。
func trimDanglingSep(keep string) string {
	keep = strings.TrimRight(keep, " ")
	for _, suf := range []string{" ·", " +", " ~"} {
		if strings.HasSuffix(keep, suf) {
			return strings.TrimRight(strings.TrimSuffix(keep, suf), " ")
		}
	}
	return keep
}

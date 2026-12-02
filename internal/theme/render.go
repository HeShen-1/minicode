// render.go — theme 的渲染层(评审拆分:theme.go 超 800 红线,先拆再长——
// AGENTS 模块规模条款)。令牌/内置主题/校验留在 theme.go,这里只做「令牌 → 字符串」。
package theme

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/syntax"
)

// ===== 渲染(全部返回字符串;带不带色由颜色字段决定) =====

func styleOf(color string) lipgloss.Style {
	if color == "" {
		return lipgloss.NewStyle()
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color))
}

// HighlightSyntax 按词法 token 给一行代码着色(#56)。
// lang 不在白名单 / 主题无令牌 / 文本为空 → 原样返回(plain 逐字节契约不变)。
func (t Theme) HighlightSyntax(line, lang string) string {
	if lang == "" || line == "" {
		return line
	}
	if t.SyntaxKeyword == "" && t.SyntaxString == "" && t.SyntaxComment == "" {
		return line
	}
	var b strings.Builder
	for _, tok := range syntax.Tokens(line, lang) {
		switch tok.Kind {
		case "keyword":
			b.WriteString(styleOf(t.SyntaxKeyword).Render(tok.Text))
		case "string":
			b.WriteString(styleOf(t.SyntaxString).Render(tok.Text))
		case "comment":
			b.WriteString(styleOf(t.SyntaxComment).Render(tok.Text))
		default:
			b.WriteString(tok.Text)
		}
	}
	return b.String()
}

// RenderPrompt 提示词(Accent;plain 空色 = 无样式)。
func (t Theme) RenderPrompt() string { return styleOf(t.Colors.Accent).Render(t.Prompt) }

// RenderAnswer 回答前缀(Dim);空串主题(纸白/光谱)必须渲染成真空串,
// 不是"零宽的带色序列"。
func (t Theme) RenderAnswer() string {
	if t.Answer == "" {
		return ""
	}
	return styleOf(t.Colors.Dim).Render(t.Answer)
}

// RenderExit 退出语(Accent)。
func (t Theme) RenderExit() string { return styleOf(t.Colors.Accent).Render(t.ExitLine) }

// RenderThinking 思考占位行。plain 保持历史 faint 文本(字节契约);个性主题
// 改成品牌字形 + 暗色「思考中…」,让滚动区里的等待行有归属感而不是裸括号。
func (t Theme) RenderThinking() string {
	if t.Name == "" || t.Name == "plain" {
		return t.faintStyle().Render("  (thinking…)")
	}
	return "  " + styleOf(t.Colors.Accent).Render("✦") + " " + t.faintStyle().Render("思考中…")
}

// faintStyle 是"暗级"样式的单一出口:plain 兼容位优先(SGR 2),
// 其余主题用 Faint 颜色;两者都空 = 不着色。
func (t Theme) faintStyle() lipgloss.Style {
	if t.FaintAttr {
		return lipgloss.NewStyle().Faint(true)
	}
	return styleOf(t.Colors.Faint)
}

// RenderToolLine 工具行:name 用 Accent,input/preview 用 Dim;
// %v/%q 的值格式与主题系统之前完全一致(评测可比)。
// isErr/duration(v2)只喂可选占位符:plain 模板没有它们,字节不变。
// 没有耗时(duration <= 0)的有三类调用方——流式改写运行行(宿主传 0)、DoneLine
// 给拒绝 / 未执行的完成行算历史 base(Duration == 0)、非 TTY 显式主题恰好量到 0
// 的历史路径:占位符置空并收掉尾部分隔符;duration > 0 的输出与之前逐字节相同。
func (t Theme) RenderToolLine(name string, input map[string]any, preview string, isErr bool, duration time.Duration) string {
	return t.RenderToolLineWithSummary(name, input, preview, isErr, duration, "")
}

// RenderToolLineWithSummary 把已着色的差异统计放在预览与耗时之间(#98)。
func (t Theme) RenderToolLineWithSummary(name string, input map[string]any, preview string, isErr bool, duration time.Duration, summary string) string {
	status, statusColor := t.ToolGlyphRun, t.Colors.Warn
	if isErr {
		status, statusColor = t.ToolGlyphErr, t.Colors.Err
	} else if duration > 0 {
		status, statusColor = t.ToolGlyphOk, t.Colors.Ok
	}
	shownName, shownInput, shownPreview := name, fmt.Sprintf("%v", input), strconv.Quote(preview)
	if t.Name != "plain" { // plain 是兼容主题:可读化只给个性主题,字节契约不动
		shownName, shownInput, shownPreview = prettyTool(name, input, preview)
	}
	durationText := ""
	if duration > 0 {
		durationText = styleOf(t.ToolDurationColor).Render(formatDuration(duration))
	}
	previewText := styleOf(t.Colors.Dim).Render(shownPreview)
	if summary != "" {
		shownPreview = strings.TrimRight(shownPreview, " ·")
		previewText = summary
		if shownPreview != "" {
			previewText = styleOf(t.Colors.Dim).Render(shownPreview) + " · " + summary
		}
	}
	line := strings.NewReplacer(
		"{name}", styleOf(t.ToolColor(name)).Render(shownName),
		"{input}", styleOf(t.Colors.Dim).Render(shownInput),
		"{preview}", previewText,
		"{status}", styleOf(statusColor).Render(status),
		"{duration}", durationText,
	).Replace(t.ToolLine)
	if duration <= 0 {
		// formatDuration(0) 为空,但带样式的空串仍会发出一对只有 SGR 的转义:
		// 行尾是 "\x1b[m" 而非空白,调用方再 TrimRight(" ·") 永远剪不到,模板尾部
		// 的 " · {duration}" 就留下悬空分隔符(#85)。占位符处直接给空串并在这里
		// 收尾,与 RenderToolRunning / Waiting / Denied 同一约定。
		return strings.TrimRight(line, " ·")
	}
	return line
}

// RenderToolRunning 运行中的工具行(v3):同一模板,{status}=运行字形,
// {duration} 空,preview 用「运行中…」。只给 alt-screen 非 plain 主题用,
// 行模式不会调用它。
func (t Theme) RenderToolRunning(name string, input map[string]any) string {
	return t.RenderToolRunningElapsed(name, input, "", 0)
}

// RenderToolRunningElapsed 保留运行字形,倒计时提示与耗时独立于终态哨兵(#103)。
func (t Theme) RenderToolRunningElapsed(name string, input map[string]any, notice string, elapsed time.Duration) string {
	shownName, shownInput, _ := prettyTool(name, input, "")
	status := t.ToolGlyphRun
	if status == "" {
		status = "…"
	}
	if notice == "" {
		notice = "运行中…"
	}
	duration := ""
	if elapsed > 0 {
		duration = styleOf(t.ToolDurationColor).Render(formatDuration(elapsed))
	}
	line := strings.NewReplacer(
		"{name}", styleOf(t.ToolColor(name)).Render(shownName),
		"{input}", styleOf(t.Colors.Dim).Render(shownInput),
		"{preview}", styleOf(t.Colors.Dim).Render(notice),
		"{status}", styleOf(t.Colors.Warn).Render(status),
		"{duration}", duration,
	).Replace(t.ToolLine)
	// 运行行没有耗时:模板尾部的 "· {duration}" 会留下悬空分隔符,收掉。
	return strings.TrimRight(line, " ·")
}

// RenderToolWaiting 等待确认的工具行(#65):工具停在权限问询上,命令还没有
// 执行。字形沿用运行字形(工具确实已经开始),文案换成「等待确认」——授权
// 模态开着的那一行不能写「运行中」。只给 alt-screen 非 plain 主题用。
func (t Theme) RenderToolWaiting(name string, input map[string]any) string {
	shownName, shownInput, _ := prettyTool(name, input, "")
	status := t.ToolGlyphRun
	if status == "" {
		status = "…"
	}
	line := strings.NewReplacer(
		"{name}", styleOf(t.ToolColor(name)).Render(shownName),
		"{input}", styleOf(t.Colors.Dim).Render(shownInput),
		"{preview}", styleOf(t.Colors.Dim).Render("等待确认(尚未执行)…"),
		"{status}", styleOf(t.Colors.Warn).Render(status),
		"{duration}", "",
	).Replace(t.ToolLine)
	return strings.TrimRight(line, " ·")
}

// RenderToolDenied 未执行的工具行(#65):人工拒绝或权限规则拒绝,命令根本
// 没有跑。沿用失败字形(绝不伪装成功),改用 Warn 色与「执行了但失败」区分,
// 并且不显示耗时——那段时间是在等人做决定。
func (t Theme) RenderToolDenied(name string, input map[string]any, preview string) string {
	shownName, shownInput, shownPreview := name, fmt.Sprintf("%v", input), strconv.Quote(preview)
	if t.Name != "plain" {
		shownName, shownInput, shownPreview = prettyTool(name, input, preview)
	}
	line := strings.NewReplacer(
		"{name}", styleOf(t.ToolColor(name)).Render(shownName),
		"{input}", styleOf(t.Colors.Dim).Render(shownInput),
		"{preview}", styleOf(t.Colors.Dim).Render(shownPreview),
		"{status}", styleOf(t.Colors.Warn).Render(t.ToolGlyphErr),
		"{duration}", "",
	).Replace(t.ToolLine)
	return strings.TrimRight(line, " ·") // 未执行没有耗时:收掉模板尾部的悬空分隔符
}

// DecorateToolRow 完成行尾加展开提示(v3):▸ 可展开 / ▾ 已展开。
// plain 返回原行(字节契约不动)。
func (t Theme) DecorateToolRow(line string, open bool) string {
	if t.Name == "plain" {
		return line
	}
	arrow := " ▸"
	if open {
		arrow = " ▾"
	}
	return line + styleOf(t.Colors.Dim).Render(arrow)
}

// prettyTool 把 "run_command(map[command:git log …]) → \"[exit 0]\\n…\"" 压成
// "bash git log … → exit 0" 这种能扫读的形状;只服务 TTY 个性主题。
func prettyTool(name string, input map[string]any, preview string) (string, string, string) {
	shown := name
	switch name {
	case "run_command":
		shown = "bash"
		if c, ok := input["command"].(string); ok && c != "" {
			return shown, c, firstLine(preview)
		}
	case "read_file", "write_file", "edit_file":
		if p, ok := input["path"].(string); ok && p != "" {
			return shown, p, firstLine(preview)
		}
	case "grep", "glob":
		if p, ok := input["pattern"].(string); ok && p != "" {
			return shown, p, firstLine(preview)
		}
	}
	if len(input) == 1 {
		for _, v := range input {
			return shown, fmt.Sprintf("%v", v), firstLine(preview)
		}
	}
	return shown, fmt.Sprintf("%v", input), firstLine(preview)
}

// firstLine 结果预览只取首行:命令结果的首行是 "[exit N]",读文件首行是内容开头。
// 去掉方括号让 "exit 0" 更像状态而非数据。
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return strings.Trim(s, "[]")
	}
	return s
}

// formatDuration 进度行耗时文案:<1ms 对瞬时工具,毫秒/秒两级足够扫读。
func formatDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Millisecond {
		return "<1ms"
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// RenderToolDuration 给另有标题格式的工具卡复用主题耗时注脚。
func (t Theme) RenderToolDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return styleOf(t.ToolDurationColor).Render(formatDuration(d))
}

// RenderTurnLine 回合行(整行 Dim)。
func (t Theme) RenderTurnLine(turn, max, in, out int) string {
	dim := styleOf(t.Colors.Dim).Render
	template, maxText := t.TurnLine, strconv.Itoa(max)
	if max <= 0 {
		// 常见的分数模板省略分母;自定义模板单独使用 {max} 时显示无限。
		template = strings.ReplaceAll(template, "/{max}", "")
		maxText = "∞"
	}
	return strings.NewReplacer(
		"{turn}", dim(strconv.Itoa(turn)),
		"{max}", dim(maxText),
		"{in}", dim(strconv.Itoa(in)),
		"{out}", dim(strconv.Itoa(out)),
	).Replace(template)
}

// BannerInfo 启动横幅需要的事实(不 invent:全部来自启动路径真值)。
type BannerInfo struct {
	Version  string
	Provider string
	Model    string
	Profile  string
	Mode     string
	Dir      string
	DirShort string // 展示用短形(~ 折叠/… 尾两段):TTY 横幅用它防整行折行
	IsTTY    bool   // 真终端才有的形态(吉祥物横幅)走这里;管道恒 false
	Clock    string // boot 顶栏时钟(HH:MM:SS),调用方填真值
}

// BannerLines 渲染启动横幅(逐行;plain/line = 历史单行,无样式)。
func (t Theme) BannerLines(info BannerInfo) []string {
	if t.Banner == "off" {
		return nil
	}
	if !info.IsTTY { // 管道 = 历史一行(评测/测试口径,永不带 ANSI)
		return []string{fmt.Sprintf(
			"minicode 已启动 (provider=%s, model=%s, profile=%s, mode=%s, 目录=%s)。输入问题,Ctrl-C 或 exit 退出。",
			info.Provider, info.Model, info.Profile, info.Mode, info.Dir)}
	}
	// TTY 字标统一的是「形态」(#33:和霓虹款一样只留 minicode+版本号),
	// 配色仍归各主题:自带渐变用渐变(spectrum),否则 Accent 实心
	// (phosphor 绿、paperwhite 墨、plain 无色)。
	n := len(blockBanner)
	solid := styleOf(t.Colors.Accent)
	lines := make([]string, 0, n)
	for i, row := range blockBanner {
		r := solid.Render(row)
		if len(t.BannerGradient) >= 2 {
			r = gradientRows(t.BannerGradient, row, i, n)
		}
		if i == n-1 {
			lines = append(lines, r+styleOf(t.Colors.Dim).Render("  v"+info.Version))
			continue
		}
		lines = append(lines, r)
	}
	return lines
}

// dirShort 展示短形目录:没填 DirShort 时退回 Dir(兼容只填必填字段的调用方)。
func (i BannerInfo) dirShort() string {
	if i.DirShort != "" {
		return i.DirShort
	}
	return i.Dir
}

// blockBanner 是 "MINICODE" 的 5 行点阵字模(磷光 boot 横幅用;程序内查表,
// 不依赖终端字体)。字模由设计规格页(.claude/tui-preview.html 方向 A)固化为常量。
var blockBanner = []string{
	"█   █ ███ █   █ ███  ███  ███  ███  ████",
	"██ ██  █  ██  █  █  █    █   █ █  █ █   ",
	"█ █ █  █  █ █ █  █  █    █   █ █  █ ███ ",
	"█   █  █  █  ██  █  █    █   █ █  █ █   ",
	"█   █ ███ █   █ ███  ███  ███  ███  ████",
}

// gradientRows 点阵字标行级渐变(上→下插值;色标不可用退空样式)。
func gradientRows(stops []string, row string, i, n int) string {
	if n < 2 || len(stops) < 2 {
		return row
	}
	pos := float64(i) / float64(n-1)
	seg := pos * float64(len(stops)-1)
	lo := minInt(int(seg), len(stops)-2)
	frac := seg - float64(lo)
	ar, ag, ab, aok := parseHex(stops[lo])
	br, bg, bb, bok := parseHex(stops[lo+1])
	if !aok || !bok {
		return row
	}
	mix := func(a, b int) int { return a + int(float64(b-a)*frac) }
	return styleOf(fmt.Sprintf("#%02X%02X%02X", mix(ar, br), mix(ag, bg), mix(ab, bb))).Render(row)
}

// Gradient 渐变字(wordmark 横幅):对 text 逐 rune 在色标间线性插值,
// 每 rune 一个前景色。色标不足/非法时降级为 Accent 纯色(横幅永不因配置错误而崩)。
func (t Theme) Gradient(text string) string {
	stops := make([][3]int, 0, len(t.BannerGradient))
	for _, c := range t.BannerGradient {
		r, g, b, ok := parseHex(c)
		if !ok {
			stops = nil
			break
		}
		stops = append(stops, [3]int{r, g, b})
	}
	if len(stops) < 2 {
		return styleOf(t.Colors.Accent).Render(text)
	}
	runes := []rune(text)
	var sb strings.Builder
	for i, r := range runes {
		pos := float64(i) / float64(maxInt(len(runes)-1, 1))
		seg := pos * float64(len(stops)-1)
		lo := minInt(int(seg), len(stops)-2)
		frac := seg - float64(lo)
		rgb := [3]int{}
		for ch := range 3 {
			a, b := stops[lo][ch], stops[lo+1][ch]
			rgb[ch] = a + int(float64(b-a)*frac)
		}
		col := fmt.Sprintf("#%02X%02X%02X", rgb[0], rgb[1], rgb[2])
		sb.WriteString(styleOf(col).Render(string(r)))
	}
	return sb.String()
}

func parseHex(c string) (r, g, b int, ok bool) {
	if !strings.HasPrefix(c, "#") {
		return 0, 0, 0, false
	}
	h := c[1:]
	if len(h) == 3 {
		if v, err := strconv.ParseUint(h, 16, 32); err == nil {
			return int(v>>8&0xF) * 17, int(v>>4&0xF) * 17, int(v&0xF) * 17, true
		}
		return 0, 0, 0, false
	}
	if len(h) != 6 {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int(v >> 16 & 0xFF), int(v >> 8 & 0xFF), int(v & 0xFF), true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ModeColor 档位色(#33):work=Ok plan=Warn yolo=Err;未知/空 = 不着色。
func (t Theme) ModeColor(mode string) string {
	switch mode {
	case "work":
		return t.Colors.Ok
	case "plan":
		return t.Colors.Warn
	case "yolo":
		return t.Colors.Err
	}
	return ""
}

// RenderWhisper 耳语行(#33):状态变化时的一行暗级提示,不淡出(line-mode 纪律)。
func (t Theme) RenderWhisper(s string) string {
	return t.faintStyle().Render(s)
}

// ToolColors 逐工具着色(#33 光谱):工具名 → 前景色;未列出的工具退回
// Accent。单色世界(磷光/纸白)不设此表,天然退化为单色。
func (t Theme) ToolColor(name string) string {
	if c, ok := t.ToolColors[name]; ok {
		return c
	}
	return t.Colors.Accent
}

// ChipStyle 底栏徽章(#33 光谱 / #77 反色药丸):前景 = 段色。
// chipBg 空 → 只留前景(反色与内边距由状态行出口按 TTY 决定,样式层不知终端);
// chipBg 非空 → 背景 = 段色 15% 混入 chipBg 85%(整数运算)。基色由用户令牌给,
// 代码里不再写死任何徽章底色。
func ChipStyle(fg, chipBg string) lipgloss.Style {
	st := lipgloss.NewStyle().Foreground(lipgloss.Color(fg))
	if chipBg == "" {
		return st
	}
	r, g, b, ok := parseHex(fg)
	br, bgc, bb, okBase := parseHex(chipBg)
	if !ok || !okBase {
		return st
	}
	mix := func(f, base int) int { return f*15/100 + base*85/100 }
	return st.Background(lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", mix(r, br), mix(g, bgc), mix(b, bb))))
}

// Package theme 是 minicode 的外观令牌系统(「配置即产品」的第一块落地):
// 一切 REPL 铬件——提示词、回答前缀、工具/回合行、状态行、启动横幅、退出语——
// 都从这里取颜色与字形。内置四主题:plain(与历史输出逐字节一致)、
// phosphor(磷光 CRT)、paperwhite(纸白印刷)、spectrum(光谱全彩),
// 用户主题在 .minicode.toml [themes.*] 派生/覆盖(config 包负责装载)。
//
// 设计约束:
//   - 渲染出的字符串只在 TTY 上带 ANSI;非 TTY 由 lipgloss.Writer(colorprofile)
//     在写出口统一降级剥色,包内不感知终端能力。
//   - plain 主题的所有渲染结果 = 主题系统引入前的历史输出(评测/测试口径不动)。
//     手段:plain 的颜色字段全空——空色 style 不产生任何 SGR。
package theme

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

// Colors 是语义色板:角色命名,不按终端 16 色命名(换主题只改值)。
// 值可以是 #RGB/#RRGGBB、0-255 的十进制 ANSI 索引,或基础 ANSI 色名;
// 空串 = 不着色(plain 即全空)。
type Colors struct {
	Fg     string // 正文
	Dim    string // 次级(系统行、回答前缀)
	Faint  string // 最弱(标签、耳语)
	Accent string // 强调(提示符、工具名、退出语)
	Ok     string
	Warn   string
	Err    string
}

// Theme 是一套完整外观令牌。零值不可直接用——请从 Builtin(name) 或
// config 的装载路径拿(内置或用户合并后的成品)。
type Theme struct {
	Name  string
	Desc  string
	Light bool // 明色终端主题(paperwhite);只是声明,不阻止在暗色终端用

	Colors Colors

	// Banner 启动横幅形态:line(今日一行)| quiet(纸白两行)| boot(磷光自检)
	// | wordmark(光谱渐变字标)| off。
	Banner string
	// BannerGradient 是 wordmark 的渐变色标(≥2 个颜色,从左到右插值)。
	BannerGradient []string

	Prompt      string // REPL 提示词(不含前导换行;调用方补 "\n")
	PromptGlyph string // TTY display glyph (#33); empty falls back to Prompt

	// EchoBar:提交回显走反色条(Claude Code 同款,#33);仅 plain 开。
	EchoBar  bool
	Answer   string // 回答前缀("" = 正文直接开始,纸白/光谱的世界观)
	ExitLine string // 退出语

	// 边框输入框(#31):InputFrame 形态,none = 传统行回显(纸白的世界观)。
	// Placeholder 是空缓冲时框内的暗色占位;InputLabel 嵌在顶边(磷光的段落标签)。
	InputFrame  string // none | round | double
	Placeholder string
	InputLabel  string

	// v2 输入框:菜单选中行右侧的 ⏎ 提示色。空 = 不画提示(plain 原样)。
	MenuKeycapColor string

	// ToolLine 工具行模板。必填占位符 {name} {input} {preview};
	// v2 新增可选占位符 {status}(成败字形)与 {duration}(耗时)。plain 模板不含
	// 新占位符,故输出逐字节不变;校验只对必填三项强制,新增项缺席不报错。
	ToolLine string

	// v2 工具行字形与耗时色(仅非 plain 主题设值):
	// 成功/失败/运行三态字形,以及耗时文本的前景。空字形 + 模板含 {status}
	// 会被 Validate 点名(占位符有值却静默空白 = 丢信息)。
	ToolGlyphOk       string
	ToolGlyphErr      string
	ToolGlyphRun      string
	ToolDurationColor string

	// 逐工具着色与底栏徽章(#33 光谱专属):nil = 不启用(单色世界)。
	ToolColors  map[string]string
	StatusChips map[string]string
	TurnLine    string // 回合行模板,占位符 {turn} {max} {in} {out}

	// 状态行:段序 + 分隔符 + 两级颜色。FaintAttr 是 plain 的兼容位:
	// 历史输出里"暗级"(状态行标签、思考占位)是 SGR 2 faint 属性而非颜色,
	// plain 必须逐字节复刻;其余主题置 FaintAttr=false,暗级一律走颜色。
	StatusSegments []string // 词表: host | cwd | git | model | profile | mode | tokens | turn
	StatusSep      string
	// v2 状态行:git 段字形(空 = 用 "git " 标签)与 mode 药丸开关(非 plain 专用)。
	StatusGitGlyph   string
	StatusModePill   bool
	FaintAttr        bool
	StatusLabelColor string
	StatusValueColor string

	// #50 diff 令牌(规格真值:.claude/tui-preview.html「diff 令牌规范」):
	// 新增/删除/上下文/hunk 头/行号栏五种语义色。plain 全空 = 无颜色,纯前缀字符。
	DiffAdd     string
	DiffDel     string
	DiffContext string
	DiffHunk    string
	DiffLineno  string
}

// ===== 内置主题 =====

// Plain 是默认主题:颜色全空、模板 = 历史格式,渲染输出与主题系统引入前逐字节一致。
func Plain() Theme {
	return Theme{
		Name:  "plain",
		Desc:  "无主题(历史输出,评测/管道口径)",
		Light: false,
		// Ok/Warn/Err 仅 TTY 档位指示用(渲染路径不碰,管道逐字节不受影响)
		Colors:           Colors{Fg: "", Dim: "", Faint: "", Accent: "", Ok: "green", Warn: "yellow", Err: "red"},
		Banner:           "line",
		Prompt:           "> ",
		PromptGlyph:      "> ",
		Answer:           "agent> ",
		InputFrame:       "round", // CC 形态边框输入框(#31);管道/测试永不画框
		EchoBar:          true,
		Placeholder:      "试试:帮我看看这个仓库的结构",
		ExitLine:         "再见!",
		ToolLine:         "  [tool] {name}({input}) → {preview}",
		TurnLine:         "  [turn {turn}/{max}] in={in} out={out}",
		StatusSegments:   []string{"host", "cwd", "git", "model", "ctx", "effort"},
		StatusSep:        " | ",
		FaintAttr:        true, // SGR 2,历史行为(host/cwd/git 空字段整段隐去,旧断言只见 5 段)
		StatusLabelColor: "",
		StatusValueColor: "243", // 256 色深灰,历史行为
	}
}

// Phosphor 磷光 CRT(极客风):单色磷光绿 + 开机自检 + 全大写段落标签。
// 色板出处:.claude/tui-preview.html 方向 A。
func Phosphor() Theme {
	return Theme{
		Name:  "phosphor",
		Desc:  "磷光 CRT · 单色绿 · 开机自检(方向 A)",
		Light: false,
		Colors: Colors{
			Fg: "#43E87B", Dim: "#2E9E57", Faint: "#1D6B3B", Accent: "#33FF66",
			Ok: "#B6FFC9", Warn: "#FFB000", Err: "#FF5555",
		},
		Banner:            "boot",
		Prompt:            "▸ ",
		PromptGlyph:       "▸ ",
		InputFrame:        "double",
		Placeholder:       "AWAITING INPUT ─ 试试问点什么",
		InputLabel:        "INPUT",
		MenuKeycapColor:   "#B6FFC9",
		Answer:            "├─ ",
		ExitLine:          "─ SYSTEM HALT",
		ToolLine:          "│ TOOL │ {status} {name}({input}) → {preview} {duration}",
		ToolGlyphOk:       "OK",
		ToolGlyphErr:      "!!",
		ToolGlyphRun:      "··",
		ToolDurationColor: "#2E9E57",
		TurnLine:          "├─ TURN {turn}/{max} · IN {in} · OUT {out}",
		StatusSegments:    []string{"host", "cwd", "git", "model", "ctx", "effort", "mode"},
		StatusSep:         " │ ",
		StatusGitGlyph:    "⌁",
		StatusModePill:    true,
		FaintAttr:         false,
		StatusLabelColor:  "#1D6B3B",
		StatusValueColor:  "#2E9E57",
		DiffAdd:           "#33FF66",
		DiffDel:           "#FF5C5C",
		DiffContext:       "#2E9E57",
		DiffHunk:          "#33FF66",
		DiffLineno:        "#1D6B3B",
	}
}

// Paperwhite 纸白(简约风):面向明色终端,墨色正文 + 耳语灰,动效近零。
// 色板出处:.claude/tui-preview.html 方向 B。
func Paperwhite() Theme {
	return Theme{
		Name:  "paperwhite",
		Desc:  "纸白印刷 · 明色终端 · 耳语灰(方向 B)",
		Light: true,
		Colors: Colors{
			Fg: "#191917", Dim: "#6E6E66", Faint: "#77776F", Accent: "#191917",
			Ok: "#191917", Warn: "#B3423A", Err: "#B3423A",
		},
		Banner:            "wordmark", // #33 反馈:纸白也要 minicode 字标(无渐变=墨色实心)
		Prompt:            "▏ ",
		PromptGlyph:       "▏ ",
		InputFrame:        "none", // 纸白的世界不画框:一条会呼吸的细线就是输入区
		Placeholder:       "写点什么,或输入 / 命令",
		MenuKeycapColor:   "#6E6E66",
		Answer:            "", // 正文直接开始:纸白的世界观没有 "agent>" 这个声音
		ExitLine:          "— 再见 —",
		ToolLine:          "  {status} {name}({input}) → {preview} · {duration}",
		ToolGlyphOk:       "·",
		ToolGlyphErr:      "×",
		ToolGlyphRun:      "…",
		ToolDurationColor: "#6E6E66",
		TurnLine:          "──────────────────────────\n  ¹ in {in} · out {out} · turn {turn}/{max}",
		// 纸白的世界是安静脚注:不抄全套 CC 底栏,只留会话本身的事
		StatusSegments:   []string{"host", "cwd", "git", "model", "ctx", "effort"},
		StatusSep:        " · ",
		StatusGitGlyph:   "⌁",
		FaintAttr:        false,
		StatusLabelColor: "#77776F",
		StatusValueColor: "#6E6E66",
		DiffAdd:          "#1B6E3C",
		DiffDel:          "#B3261E",
		DiffContext:      "#6E6E66",
		DiffHunk:         "#191917",
		DiffLineno:       "#A0A098",
	}
}

// Spectrum 光谱(全彩动效):深紫夜 + 霓虹四色,渐变只上品牌字标。
// 色板出处:.claude/tui-preview.html 方向 C。
func Spectrum() Theme {
	return Theme{
		Name:  "spectrum",
		Desc:  "光谱霓虹 · 深紫夜 · 渐变字标(方向 C)",
		Light: false,
		// 文本禁紫(#33 反馈):正文/强调/次级走中性或青系,渐变去紫段
		Colors: Colors{
			Fg: "#DDE4F2", Dim: "#8A94A8", Faint: "#5A6578", Accent: "#5CE0FF",
			Ok: "#BDFC77", Warn: "#FFC888", Err: "#FF8CAC",
		},
		Banner:            "wordmark",
		BannerGradient:    []string{"#00E5FF", "#FF60FF", "#B8FF5C"},
		Prompt:            "❯ ",
		PromptGlyph:       "❯ ",
		Answer:            "",
		InputFrame:        "round",
		Placeholder:       "想做什么?",
		MenuKeycapColor:   "#5CE0FF",
		ExitLine:          "✦ bye",
		ToolLine:          "  ⌁ {status} {name}({input}) → {preview} · {duration}",
		ToolGlyphOk:       "✔",
		ToolGlyphErr:      "✖",
		ToolGlyphRun:      "◐",
		ToolDurationColor: "#5A6578", // 耗时只是注脚:与 Faint 同色,不跟工具名抢焦点
		TurnLine:          "  ✦ turn {turn}/{max} · in {in} out {out}",
		ToolColors:        map[string]string{"grep": "#00E5FF", "bash": "#B8FF5C", "read_file": "#FF60FF", "edit_file": "#FF5C8A"},
		StatusChips:       map[string]string{"mode": "#FF9CFF", "model": "#6FE3FF", "tokens": "#C9FCAA", "turn": "#FFD3A6"},
		StatusSegments:    []string{"host", "cwd", "git", "model", "ctx", "effort", "mode"},
		StatusSep:         " · ",
		StatusGitGlyph:    "⎇",
		StatusModePill:    true,
		FaintAttr:         false,
		StatusLabelColor:  "#5E5580",
		StatusValueColor:  "#8F87B8",
		DiffAdd:           "#7CFFB2",
		DiffDel:           "#FF6B9D",
		DiffContext:       "#8A94A8",
		DiffHunk:          "#FF60FF",
		DiffLineno:        "#5A6578",
	}
}

// builtins 是内置主题注册表(名字 → 构造器;每次取拷贝,调用方可放心改)。
var builtins = map[string]func() Theme{
	"plain":      Plain,
	"phosphor":   Phosphor,
	"paperwhite": Paperwhite,
	"spectrum":   Spectrum,
}

// Builtin 按名取内置主题(值拷贝);不存在返回 ok=false。
func Builtin(name string) (Theme, bool) {
	f, ok := builtins[name]
	if !ok {
		return Theme{}, false
	}
	return f(), true
}

// BuiltinNames 列出内置主题名(排序稳定,给 /theme 清单用)。
func BuiltinNames() []string {
	names := make([]string, 0, len(builtins))
	for n := range builtins {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// ===== 合并与校验(用户主题的装载路径) =====

// Overlay 把 src 的非零字段覆盖到 t 上(浅合并):用户主题永远以某个基座
// (默认 plain)起步,只写自己想改的令牌,其余继承基座——半份主题也能用。
// 切片字段 len>0 才覆盖(空切片视作"未写",避免误清基座)。
func (t Theme) Overlay(src Theme) Theme {
	out := t
	if src.Name != "" {
		out.Name = src.Name
	}
	if src.Desc != "" {
		out.Desc = src.Desc
	}
	if src.Light {
		out.Light = true
	}
	out.Colors.Fg = nonEmpty(t.Colors.Fg, src.Colors.Fg)
	out.Colors.Dim = nonEmpty(t.Colors.Dim, src.Colors.Dim)
	out.Colors.Faint = nonEmpty(t.Colors.Faint, src.Colors.Faint)
	out.Colors.Accent = nonEmpty(t.Colors.Accent, src.Colors.Accent)
	out.Colors.Ok = nonEmpty(t.Colors.Ok, src.Colors.Ok)
	out.Colors.Warn = nonEmpty(t.Colors.Warn, src.Colors.Warn)
	out.Colors.Err = nonEmpty(t.Colors.Err, src.Colors.Err)
	if src.Banner != "" {
		out.Banner = src.Banner
	}
	if len(src.BannerGradient) > 0 {
		out.BannerGradient = src.BannerGradient
	}
	if src.PromptGlyph != "" {
		out.PromptGlyph = src.PromptGlyph
	}
	if src.Prompt != "" {
		out.Prompt = src.Prompt
	}
	if src.Answer != "" {
		out.Answer = src.Answer
	}
	if src.ExitLine != "" {
		out.ExitLine = src.ExitLine
	}
	if src.InputFrame != "" {
		out.InputFrame = src.InputFrame
	}
	if src.EchoBar {
		out.EchoBar = true
	}
	if src.Placeholder != "" {
		out.Placeholder = src.Placeholder
	}
	if src.InputLabel != "" {
		out.InputLabel = src.InputLabel
	}
	if src.MenuKeycapColor != "" {
		out.MenuKeycapColor = src.MenuKeycapColor
	}
	if src.ToolLine != "" {
		out.ToolLine = src.ToolLine
	}
	if src.ToolGlyphOk != "" {
		out.ToolGlyphOk = src.ToolGlyphOk
	}
	if src.ToolGlyphErr != "" {
		out.ToolGlyphErr = src.ToolGlyphErr
	}
	if src.ToolGlyphRun != "" {
		out.ToolGlyphRun = src.ToolGlyphRun
	}
	if src.ToolDurationColor != "" {
		out.ToolDurationColor = src.ToolDurationColor
	}
	if src.TurnLine != "" {
		if len(src.ToolColors) > 0 {
			out.ToolColors = src.ToolColors
		}
		if len(src.StatusChips) > 0 {
			out.StatusChips = src.StatusChips
		}
		out.TurnLine = src.TurnLine
	}
	if len(src.StatusSegments) > 0 {
		out.StatusSegments = src.StatusSegments
	}
	if src.StatusSep != "" {
		out.StatusSep = src.StatusSep
	}
	if src.StatusGitGlyph != "" {
		out.StatusGitGlyph = src.StatusGitGlyph
	}
	if src.StatusModePill {
		out.StatusModePill = true
	}
	if src.StatusLabelColor != "" {
		out.FaintAttr = false // 显式给了标签色就不再走 faint 兼容位
		out.StatusLabelColor = src.StatusLabelColor
	}
	if src.StatusValueColor != "" {
		out.StatusValueColor = src.StatusValueColor
	}
	if src.DiffAdd != "" {
		out.DiffAdd = src.DiffAdd
	}
	if src.DiffDel != "" {
		out.DiffDel = src.DiffDel
	}
	if src.DiffContext != "" {
		out.DiffContext = src.DiffContext
	}
	if src.DiffHunk != "" {
		out.DiffHunk = src.DiffHunk
	}
	if src.DiffLineno != "" {
		out.DiffLineno = src.DiffLineno
	}
	return out
}

func nonEmpty(base, src string) string {
	if src != "" {
		return src
	}
	return base
}

// Validate 校验令牌合法性:非法值显式报错点名(绝不静默失效——仓库一贯纪律)。
// 内置主题构造即正确,此函数主要面向用户配置装载后的成品。
func (t Theme) Validate() error {
	colors := map[string]string{
		"colors.fg":           t.Colors.Fg,
		"colors.dim":          t.Colors.Dim,
		"colors.faint":        t.Colors.Faint,
		"colors.accent":       t.Colors.Accent,
		"colors.ok":           t.Colors.Ok,
		"colors.warn":         t.Colors.Warn,
		"colors.err":          t.Colors.Err,
		"status_label_color":  t.StatusLabelColor,
		"status_value_color":  t.StatusValueColor,
		"tool_duration_color": t.ToolDurationColor,
		"menu_keycap_color":   t.MenuKeycapColor,
		"diff_add":            t.DiffAdd,
		"diff_del":            t.DiffDel,
		"diff_context":        t.DiffContext,
		"diff_hunk":           t.DiffHunk,
		"diff_lineno":         t.DiffLineno,
	}
	for _, c := range t.BannerGradient {
		colors["banner_gradient"] = c
	}
	for _, c := range t.ToolColors {
		colors["tool_colors"] = c
	}
	for _, c := range t.StatusChips {
		colors["status_chips"] = c
	}
	for name, v := range colors {
		if err := validColor(v); err != nil {
			return fmt.Errorf("theme %q %s: %w", t.Name, name, err)
		}
	}
	switch t.Banner {
	case "line", "quiet", "boot", "wordmark", "off":
	case "":
		return fmt.Errorf("theme %q: banner 为空(合法值: line|quiet|boot|wordmark|off)", t.Name)
	default:
		return fmt.Errorf("theme %q: 未知 banner %q(合法值: line|quiet|boot|wordmark|off)", t.Name, t.Banner)
	}
	// wordmark 渐变可选:无渐变退 Accent 实心(纸白墨色、plain 无色,#33)
	switch t.InputFrame {
	case "", "none", "round", "double":
	default:
		return fmt.Errorf("theme %q: 未知 input_frame %q(合法值: none|round|double)", t.Name, t.InputFrame)
	}
	if err := hasPlaceholders(t.ToolLine, "{name}", "{input}", "{preview}"); err != nil {
		return fmt.Errorf("theme %q tool_line: %w", t.Name, err)
	}
	// 模板用了 {status} 却没给字形 → 状态灯静默空白(丢信息),点名报错。
	if strings.Contains(t.ToolLine, "{status}") &&
		(t.ToolGlyphOk == "" || t.ToolGlyphErr == "" || t.ToolGlyphRun == "") {
		return fmt.Errorf("theme %q: tool_line 含 {status} 时必须给全 tool_glyph_ok/err/run",
			t.Name)
	}
	if err := hasPlaceholders(t.TurnLine, "{turn}", "{max}", "{in}", "{out}"); err != nil {
		return fmt.Errorf("theme %q turn_line: %w", t.Name, err)
	}
	for _, seg := range t.StatusSegments {
		switch seg {
		case "host", "cwd", "git", "model", "ctx", "effort", "profile", "mode", "tokens", "turn":
		default:
			return fmt.Errorf("theme %q: 未知 status_segments 段 %q(合法段: host|cwd|git|model|ctx|effort|profile|mode|tokens|turn)", t.Name, seg)
		}
	}
	return nil
}

// hasPlaceholders 检查模板含全部占位符:缺了就报错点名(模板少占位符 = 静默丢信息)。
func hasPlaceholders(tpl string, want ...string) error {
	for _, w := range want {
		if !strings.Contains(tpl, w) {
			return fmt.Errorf("模板缺占位符 %s(模板: %q)", w, tpl)
		}
	}
	return nil
}

// validColor 校验颜色值:#RGB/#RRGGBB、0-255 十进制、基础 ANSI 色名;空串合法(不着色)。
func validColor(c string) error {
	if c == "" {
		return nil
	}
	if strings.HasPrefix(c, "#") {
		h := c[1:]
		if len(h) != 3 && len(h) != 6 {
			return fmt.Errorf("颜色 %q 不是 #RGB/#RRGGBB", c)
		}
		if _, err := strconv.ParseUint(h, 16, 32); err != nil {
			return fmt.Errorf("颜色 %q 不是合法十六进制", c)
		}
		return nil
	}
	if n, err := strconv.Atoi(c); err == nil && n >= 0 && n <= 255 {
		return nil
	}
	switch c {
	case "default", "black", "red", "green", "yellow", "blue", "magenta", "cyan", "white":
		return nil
	}
	return fmt.Errorf("颜色 %q 无法识别(支持 #RRGGBB / 0-255 / 基础 ANSI 色名)", c)
}

// ===== 渲染(全部返回字符串;带不带色由颜色字段决定) =====

func styleOf(color string) lipgloss.Style {
	if color == "" {
		return lipgloss.NewStyle()
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color))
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
func (t Theme) RenderToolLine(name string, input map[string]any, preview string, isErr bool, duration time.Duration) string {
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
	return strings.NewReplacer(
		"{name}", styleOf(t.ToolColor(name)).Render(shownName),
		"{input}", styleOf(t.Colors.Dim).Render(shownInput),
		"{preview}", styleOf(t.Colors.Dim).Render(shownPreview),
		"{status}", styleOf(statusColor).Render(status),
		"{duration}", styleOf(t.ToolDurationColor).Render(formatDuration(duration)),
	).Replace(t.ToolLine)
}

// RenderToolRunning 运行中的工具行(v3):同一模板,{status}=运行字形,
// {duration} 空,preview 用「运行中…」。只给 alt-screen 非 plain 主题用,
// 行模式不会调用它。
func (t Theme) RenderToolRunning(name string, input map[string]any) string {
	shownName, shownInput, _ := prettyTool(name, input, "")
	status := t.ToolGlyphRun
	if status == "" {
		status = "…"
	}
	line := strings.NewReplacer(
		"{name}", styleOf(t.ToolColor(name)).Render(shownName),
		"{input}", styleOf(t.Colors.Dim).Render(shownInput),
		"{preview}", styleOf(t.Colors.Dim).Render("运行中…"),
		"{status}", styleOf(t.Colors.Warn).Render(status),
		"{duration}", "",
	).Replace(t.ToolLine)
	// 运行行没有耗时:模板尾部的 "· {duration}" 会留下悬空分隔符,收掉。
	return strings.TrimRight(line, " ·")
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

// RenderTurnLine 回合行(整行 Dim)。
func (t Theme) RenderTurnLine(turn, max, in, out int) string {
	dim := styleOf(t.Colors.Dim).Render
	return strings.NewReplacer(
		"{turn}", dim(strconv.Itoa(turn)),
		"{max}", dim(strconv.Itoa(max)),
		"{in}", dim(strconv.Itoa(in)),
		"{out}", dim(strconv.Itoa(out)),
	).Replace(t.TurnLine)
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

// WriteBanner 把横幅写到 w(逐行;REPL 用 lipgloss.Writer 做非 TTY 降级)。
func (t Theme) WriteBanner(w io.Writer, info BannerInfo) {
	for _, line := range t.BannerLines(info) {
		fmt.Fprintln(w, line)
	}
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

// ChipStyle 光谱底栏徽章(#33):前景=段色,背景=段色 15% 混入深紫底
// (#0B0714 的近似,装饰性,不追求逐终端一致)。
func ChipStyle(fg string) lipgloss.Style {
	st := lipgloss.NewStyle().Foreground(lipgloss.Color(fg))
	r, g, b, ok := parseHex(fg)
	if !ok {
		return st
	}
	const br, bg, bb = 0x0B, 0x07, 0x14
	mix := func(f, base int) int { return f*15/100 + base*85/100 }
	return st.Background(lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", mix(r, br), mix(g, bg), mix(b, bb))))
}

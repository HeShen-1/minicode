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
	"slices"
	"strconv"
	"strings"

	"github.com/rivo/uniseg"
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
	// | wordmark(光谱渐变字标)| card(欢迎卡:4 行双栏卡片 + 1 行提示,#93)
	// | off。card 的分派在宿主(主题层不能 import 组件层,ADR-0001)。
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

	// #56 词法/选中令牌(规格真值:.claude/tui-preview.html「syntax / selection」节):
	// 代码/正文的关键字、字符串、注释,以及选中/焦点行。plain 全空 = 无色;
	// selection 为空时降级为历史反色 SGR,逐字节契约不变。
	SyntaxKeyword string
	SyntaxString  string
	SyntaxComment string
	Selection     string

	// #76/#77 徽章底色令牌(配置键 chip_bg):空 = 反色药丸(块 = 段色、字 = 终端
	// 背景,不读终端底色——背景图/半透明下探测色不等于实际像素);非空 = 实心底
	// 基色,背景 = 段色 15% 混入该色 85%。四个内置主题都不设。
	ChipBg string
	// 输入光标令牌(alt-screen 藏了终端光标,由输入框在打字点自画):
	// 格式 "<字形> [#颜色]",如 "█" 或 "▮ #FF60FF";空 = 主题色
	// (Selection → Accent → 纯反色)。#67 起光标是反色覆盖格:只有颜色段
	// 生效(作块色),字形段不再渲染,仅为既有主题文件兼容而保留、照旧校验。
	// 渲染层解析,见 cmd/minicode 的 cursorStyleFor。配置键 cursor。
	Cursor string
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
		SyntaxKeyword:     "#33FF66",
		SyntaxString:      "#FFB000",
		SyntaxComment:     "#1D6B3B",
		Selection:         "#33FF66",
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
		Banner:            "card", // #93:欢迎卡;#33 的纸白字标仍可选(banner = "wordmark",无渐变=墨色实心)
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
		SyntaxKeyword:    "#1B6E3C",
		SyntaxString:     "#8A5A00",
		SyntaxComment:    "#8A8A82",
		Selection:        "#191917",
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
		Banner:            "card", // #93:欢迎卡;渐变色标留给 banner = "wordmark"
		BannerGradient:    []string{"#00E5FF", "#FF60FF", "#B8FF5C"},
		Prompt:            "❯ ",
		PromptGlyph:       "❯ ",
		Answer:            "",
		InputFrame:        "round",
		Placeholder:       "想做什么?",
		MenuKeycapColor:   "#5CE0FF",
		ExitLine:          "✦ bye",
		ToolLine:          "  {status} {name}({input}) → {preview} · {duration}", // 状态圆 ◐ 独占行首:不再叠 ⌁ 闪电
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
		SyntaxKeyword:     "#FF60FF",
		SyntaxString:      "#FFD166",
		SyntaxComment:     "#5A6578",
		Selection:         "#FF60FF",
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
	if src.SyntaxKeyword != "" {
		out.SyntaxKeyword = src.SyntaxKeyword
	}
	if src.SyntaxString != "" {
		out.SyntaxString = src.SyntaxString
	}
	if src.SyntaxComment != "" {
		out.SyntaxComment = src.SyntaxComment
	}
	if src.Selection != "" {
		out.Selection = src.Selection
	}
	if src.Cursor != "" {
		out.Cursor = src.Cursor
	}
	if src.ChipBg != "" {
		out.ChipBg = src.ChipBg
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
		"syntax_keyword":      t.SyntaxKeyword,
		"syntax_string":       t.SyntaxString,
		"syntax_comment":      t.SyntaxComment,
		"selection":           t.Selection,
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
	// chip_bg 不走通用色表:实心底要按 RGB 混色,只认 hex。通用表放行的 0-255 与
	// 色名会让 ChipStyle 静默退化成「无底色、也无反色」的药丸,所以这里点名拒绝。
	if t.ChipBg != "" {
		if _, _, _, ok := parseHex(t.ChipBg); !ok {
			return fmt.Errorf("theme %q chip_bg: 颜色 %q 不是 #RGB/#RRGGBB(实心底要按 RGB 混色,不支持 0-255 / 色名)", t.Name, t.ChipBg)
		}
	}
	// 光标令牌:至少一个字形;可带一个颜色。拆开校验,非法值点名。
	if err := validateCursor(t.Cursor); err != nil {
		return fmt.Errorf("theme %q cursor: %w", t.Name, err)
	}
	switch t.Banner {
	case "line", "quiet", "boot", "wordmark", "card", "off": // card = 欢迎卡(#93)
	case "":
		return fmt.Errorf("theme %q: banner 为空(合法值: line|quiet|boot|wordmark|card|off)", t.Name)
	default:
		return fmt.Errorf("theme %q: 未知 banner %q(合法值: line|quiet|boot|wordmark|card|off)", t.Name, t.Banner)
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

// ParseCursor 拆解光标令牌:返回 (字形, 颜色)。空令牌 = ("", "")。
// 合法形态: "" | "<字形>" | "<字形> <颜色>";多余字段点名报错,不静默吞。
func ParseCursor(tok string) (glyph, color string, err error) {
	fields := strings.Fields(tok)
	switch len(fields) {
	case 0:
		return "", "", nil
	case 1:
		return fields[0], "", nil
	case 2:
		if err := validColor(fields[1]); err != nil {
			return "", "", fmt.Errorf("颜色 %q 无法识别(支持 #RRGGBB / 0-255 / 基础 ANSI 色名)", fields[1])
		}
		return fields[0], fields[1], nil
	}
	return "", "", fmt.Errorf("非法光标令牌 %q(合法: \"█\" 或 \"█ #RRGGBB\")", tok)
}

// validateCursor:形态合法 + 字形必须是单个 grapheme 且显示宽 ≤ 2。
// 只写颜色不写字形("#FF0000")会被当成 7 字符宽的字形,必须拦住。
func validateCursor(tok string) error {
	glyph, _, err := ParseCursor(tok)
	if err != nil {
		return err
	}
	if glyph == "" {
		return nil
	}
	gr := uniseg.NewGraphemes(glyph)
	gr.Next()
	if gr.Next() || uniseg.StringWidth(glyph) > 2 {
		return fmt.Errorf("光标字形 %q 必须是单个字符(如 \"█\"、\"▮\")", glyph)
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

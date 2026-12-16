// Package theme 是 minicode 的外观令牌系统(「配置即产品」的第一块落地):
// 一切 REPL 铬件——提示词、回答前缀、工具/回合行、状态行、启动横幅、退出语——
// 都从这里取颜色与字形。内置 plain(与历史输出逐字节一致)与
// eclipse(弦月夜交互主题,#108),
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
	Light bool // 明色终端主题;只是声明,不阻止在暗色终端用

	Colors Colors

	// Banner 启动横幅形态:line(今日一行)| quiet | boot
	// | wordmark(可渐变字标)| card(欢迎卡:4 行双栏卡片 + 1 行提示,#93)
	// | off。card 的分派在宿主(主题层不能 import 组件层,ADR-0001)。
	Banner string
	// BannerGradient 是 wordmark 的渐变色标(≥2 个颜色,从左到右插值)。
	BannerGradient []string

	Prompt      string // REPL 提示词(不含前导换行;调用方补 "\n")
	PromptGlyph string // TTY display glyph (#33); empty falls back to Prompt

	// EchoBar:提交回显走反色条(Claude Code 同款,#33);仅 plain 开。
	EchoBar  bool
	Answer   string // 回答前缀("" = 正文直接开始)
	ExitLine string // 退出语

	// 边框输入框(#31):InputFrame 形态,none = 传统行回显;rule = 方案 A 上下细横线(无左右竖边)。
	// Placeholder 是空缓冲时框内的暗色占位;InputLabel 嵌在顶边。
	InputFrame  string // none | round | double | rule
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

	// 逐工具着色与底栏徽章(#33):nil = 不启用(单色世界)。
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
	// 基色,背景 = 段色 15% 混入该色 85%。内置主题都不设。
	ChipBg string
	// 输入光标令牌(alt-screen 藏了终端光标,由输入框在打字点自画):
	// 格式 "<字形> [#颜色]",如 "█" 或 "▮ #FF60FF";空 = 主题色
	// (Selection → Accent → 纯反色)。#67 起光标是反色覆盖格:只有颜色段
	// 生效(作块色),字形段不再渲染,仅为既有主题文件兼容而保留、照旧校验。
	// 渲染层解析,见 cmd/minicode 的 cursorStyleFor。配置键 cursor。
	Cursor string
}

// ===== 内置主题 =====

// Plain 是非 TTY 的基线主题:颜色全空、模板 = 历史格式,渲染输出与主题系统引入前逐字节一致。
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

// Eclipse 是弦月夜主题(#108):银色正文与暖金交互令牌沿用品牌图标配色。
func Eclipse() Theme {
	return Theme{
		Name:  "eclipse",
		Desc:  "弦月夜 · 金日银月 · 深板岩夜空",
		Light: false,
		Colors: Colors{
			Fg: "#E2EAF4", Dim: "#8A99AE", Faint: "#526278", Accent: "#FFD166",
			Ok: "#7CE0C3", Warn: "#F5A631", Err: "#F26B7A",
		},
		Banner:            "card", // #93:欢迎卡;渐变色标留给 banner = "wordmark"
		BannerGradient:    []string{"#F5F9FF", "#C4D3E6", "#FFD166"},
		Prompt:            "❯ ",
		PromptGlyph:       "❯ ",
		Answer:            "",
		InputFrame:        "rule", // 方案 A:上下细横线输入区,无左右竖边,杜绝宽字符右角错位
		Placeholder:       "想做什么?",
		MenuKeycapColor:   "#FFD166",
		ExitLine:          "✦ bye",
		ToolLine:          "  {status} {name}({input}) → {preview} · {duration}", // 状态圆 ◐ 独占行首:不再叠 ⌁ 闪电
		ToolGlyphOk:       "✔",
		ToolGlyphErr:      "✖",
		ToolGlyphRun:      "◐",
		ToolDurationColor: "#526278", // 耗时只是注脚:与 Faint 同色,不跟工具名抢焦点
		TurnLine:          "  ✦ turn {turn}/{max} · in {in} out {out}",
		ToolColors: map[string]string{
			"grep": "#8DD8F8", "glob": "#8DD8F8", "read_file": "#8DD8F8",
			"bash": "#FFD166", "edit_file": "#F7A96B", "write_file": "#7CE0C3",
		},
		StatusChips:      map[string]string{"mode": "#FFD166", "model": "#8DD8F8", "tokens": "#7CE0C3", "turn": "#E2EAF4"},
		StatusSegments:   []string{"host", "cwd", "git", "model", "ctx", "effort", "mode"},
		StatusSep:        " · ",
		StatusGitGlyph:   "⎇",
		StatusModePill:   true,
		FaintAttr:        false,
		StatusLabelColor: "#526278",
		StatusValueColor: "#8A99AE",
		DiffAdd:          "#7CE0C3",
		DiffDel:          "#F26B7A",
		DiffContext:      "#8A99AE",
		DiffHunk:         "#FFD166",
		DiffLineno:       "#526278",
		SyntaxKeyword:    "#FFD166",
		SyntaxString:     "#7CE0C3",
		SyntaxComment:    "#526278",
		Selection:        "#FFD166",
	}
}

// Daylight 是日间浅色主题(方案 A):面向浅底终端校准的高对比色板,
// 正文与弦月用深石板灰,暖日与提示符用焦琥珀,探索工具与高亮用钴蓝。
func Daylight() Theme {
	return Theme{
		Name:  "daylight",
		Desc:  "日间浅底 · 极简线性 · 高对比白底色板",
		Light: true,
		Colors: Colors{
			Fg: "#18202C", Dim: "#475569", Faint: "#94A3B8", Accent: "#B45309",
			Ok: "#15803D", Warn: "#B45309", Err: "#B91C1C",
		},
		Banner:            "card",
		BannerGradient:    []string{"#18202C", "#334155", "#B45309"},
		Prompt:            "❯ ",
		PromptGlyph:       "❯ ",
		Answer:            "",
		InputFrame:        "rule",
		Placeholder:       "想做什么?",
		MenuKeycapColor:   "#B45309",
		ExitLine:          "✦ bye",
		ToolLine:          "  {status} {name}({input}) → {preview} · {duration}",
		ToolGlyphOk:       "✔",
		ToolGlyphErr:      "✖",
		ToolGlyphRun:      "◐",
		ToolDurationColor: "#94A3B8",
		TurnLine:          "  ✦ turn {turn}/{max} · in {in} out {out}",
		ToolColors: map[string]string{
			"grep": "#1D4ED8", "glob": "#1D4ED8", "read_file": "#1D4ED8",
			"bash": "#B45309", "edit_file": "#C2410C", "write_file": "#15803D",
		},
		StatusChips:      map[string]string{"mode": "#B45309", "model": "#1D4ED8", "tokens": "#15803D", "turn": "#18202C"},
		StatusSegments:   []string{"host", "cwd", "git", "model", "ctx", "effort", "mode"},
		StatusSep:        " · ",
		StatusGitGlyph:   "⎇",
		StatusModePill:   true,
		FaintAttr:        false,
		StatusLabelColor: "#94A3B8",
		StatusValueColor: "#475569",
		DiffAdd:          "#15803D",
		DiffDel:          "#B91C1C",
		DiffContext:      "#475569",
		DiffHunk:         "#1D4ED8",
		DiffLineno:       "#94A3B8",
		SyntaxKeyword:    "#1D4ED8",
		SyntaxString:     "#15803D",
		SyntaxComment:    "#64748B",
		Selection:        "#1D4ED8",
	}
}

// HasInputFrame 报告主题是否启用带输入区布局(round / double / rule)。
func (t Theme) HasInputFrame() bool {
	return t.InputFrame == "round" || t.InputFrame == "double" || t.InputFrame == "rule"
}

// builtins 是内置主题注册表(名字 → 构造器;每次取拷贝,调用方可放心改)。
var builtins = map[string]func() Theme{
	"plain":    Plain,
	"eclipse":  Eclipse,
	"daylight": Daylight,
}

// Builtin 按名取内置主题(值拷贝);不存在返回 ok=false。
func Builtin(name string) (Theme, bool) {
	f, ok := builtins[name]
	if !ok {
		return Theme{}, false
	}
	return f(), true
}

// IsRemovedBuiltin 标记 #108 移除的主题名，供配置和斜杠命令给出迁移提示。
func IsRemovedBuiltin(name string) bool {
	switch name {
	case "spectrum", "paperwhite", "phosphor":
		return true
	default:
		return false
	}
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
	case "", "none", "round", "double", "rule":
	default:
		return fmt.Errorf("theme %q: 未知 input_frame %q(合法值: none|round|double|rule)", t.Name, t.InputFrame)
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

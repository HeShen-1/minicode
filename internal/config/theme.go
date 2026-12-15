// theme.go 是 [themes.*] 配置段与 internal/theme 的桥:
// TOML 里的用户主题在这里合并/校验成成品 Theme,供 REPL 与 /theme 使用。
//
// 配置形态(.minicode.toml):
//
//	theme = "eclipse"             # 交互终端选主题:内置名或自定义名
//
//	[themes.mine]                 # 自定义主题:非零字段覆盖基座,其余继承
//	base    = "eclipse"           # 基座(默认 plain);覆盖内置同名时记得写 base
//	light   = false
//	prompt  = "❯ "
//	banner  = "wordmark"       # line | quiet | boot | wordmark | card(欢迎卡 #93)| off
//	[themes.mine.colors]
//	fg      = "#EAE6FF"
//	accent  = "#FF60FF"
//
// 未知字段由 loadFile 的 Undecoded 检查报错(typo 无处藏身);
// 非法颜色/缺占位符/未知段名在 Validate 里点名,绝不静默失效。
package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/HeShen-1/minicode/internal/theme"
)

// Version 是产品版本号(启动横幅等展示位使用;发布节奏见 git tag)。
const Version = "0.2.0"

// themeColorsSpec 是 [themes.<name>.colors] 段:语义角色名,值格式见 theme.validColor。
type themeColorsSpec struct {
	Fg     string `toml:"fg"`
	Dim    string `toml:"dim"`
	Faint  string `toml:"faint"`
	Accent string `toml:"accent"`
	Ok     string `toml:"ok"`
	Warn   string `toml:"warn"`
	Err    string `toml:"err"`
}

// themeSpec 是 [themes.<name>] 段。全部可选;零值 = 继承基座。
type themeSpec struct {
	Base              string          `toml:"base"`
	Light             bool            `toml:"light"`
	Colors            themeColorsSpec `toml:"colors"`
	Banner            string          `toml:"banner"`
	BannerGradient    []string        `toml:"banner_gradient"`
	Prompt            string          `toml:"prompt"`
	Answer            string          `toml:"answer"`
	ExitLine          string          `toml:"exit_line"`
	InputFrame        string          `toml:"input_frame"`
	Placeholder       string          `toml:"placeholder"`
	InputLabel        string          `toml:"input_label"`
	MenuKeycapColor   string          `toml:"menu_keycap_color"`
	ToolLine          string          `toml:"tool_line"`
	ToolGlyphOk       string          `toml:"tool_glyph_ok"`
	ToolGlyphErr      string          `toml:"tool_glyph_err"`
	ToolGlyphRun      string          `toml:"tool_glyph_run"`
	ToolDurationColor string          `toml:"tool_duration_color"`
	TurnLine          string          `toml:"turn_line"`
	StatusSegments    []string        `toml:"status_segments"`
	StatusSep         string          `toml:"status_sep"`
	StatusGitGlyph    string          `toml:"status_git_glyph"`
	StatusModePill    bool            `toml:"status_mode_pill"`
	StatusLabelColor  string          `toml:"status_label_color"`
	StatusValueColor  string          `toml:"status_value_color"`
	DiffAdd           string          `toml:"diff_add"`
	DiffDel           string          `toml:"diff_del"`
	DiffContext       string          `toml:"diff_context"`
	DiffHunk          string          `toml:"diff_hunk"`
	DiffLineno        string          `toml:"diff_lineno"`
	DiffLinenoTypo    string          `toml:"diff_linenoe"` // issue #50 原拼写别名,兼容避免既有主题报错
	SyntaxKeyword     string          `toml:"syntax_keyword"`
	SyntaxString      string          `toml:"syntax_string"`
	SyntaxComment     string          `toml:"syntax_comment"`
	Selection         string          `toml:"selection"`
	ChipBg            string          `toml:"chip_bg"` // 徽章底色(#77):空 = 反色药丸,hex = 实心底基色
	Cursor            string          `toml:"cursor"`  // 光标令牌:字形 [+ 颜色],见 theme.ParseCursor
}

// themesFromSpec 把内置主题 + 用户 [themes.*] 合成一张可用主题表。
// 用户主题永远 Overlay 在基座上(默认 plain):半份配置就是半份覆盖。
// 同名覆盖内置:显式写 base = "<同名>" 即从该内置派生。
func themesFromSpec(specs map[string]themeSpec) (map[string]theme.Theme, error) {
	out := map[string]theme.Theme{}
	for _, n := range theme.BuiltinNames() {
		t, _ := theme.Builtin(n)
		out[n] = t
	}
	for name, spec := range specs {
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("[themes.\"] 空主题名")
		}
		// #108：旧内置名显式报错，避免同名自定义配置继续选中已移除的名称。
		if theme.IsRemovedBuiltin(name) {
			return nil, fmt.Errorf("[themes.%s] 主题名 %q 已移除(内置主题: %s)",
				name, name, strings.Join(theme.BuiltinNames(), ", "))
		}
		base := spec.Base
		if base == "" {
			base = "plain"
		}
		bt, ok := theme.Builtin(base)
		if !ok {
			return nil, fmt.Errorf("[themes.%s] base=%q 不是内置主题(可用: %s)",
				name, base, strings.Join(theme.BuiltinNames(), ", "))
		}
		lineno := spec.DiffLineno
		if lineno == "" {
			lineno = spec.DiffLinenoTypo // #50:兼容 issue 原文 diff_linenoe 拼写
		}
		merged := bt.Overlay(theme.Theme{
			Name:  name,
			Light: spec.Light,
			Colors: theme.Colors{
				Fg: spec.Colors.Fg, Dim: spec.Colors.Dim, Faint: spec.Colors.Faint,
				Accent: spec.Colors.Accent, Ok: spec.Colors.Ok, Warn: spec.Colors.Warn, Err: spec.Colors.Err,
			},
			Banner:            spec.Banner,
			BannerGradient:    spec.BannerGradient,
			Prompt:            spec.Prompt,
			Answer:            spec.Answer,
			ExitLine:          spec.ExitLine,
			InputFrame:        spec.InputFrame,
			Placeholder:       spec.Placeholder,
			InputLabel:        spec.InputLabel,
			MenuKeycapColor:   spec.MenuKeycapColor,
			ToolLine:          spec.ToolLine,
			ToolGlyphOk:       spec.ToolGlyphOk,
			ToolGlyphErr:      spec.ToolGlyphErr,
			ToolGlyphRun:      spec.ToolGlyphRun,
			ToolDurationColor: spec.ToolDurationColor,
			TurnLine:          spec.TurnLine,
			StatusSegments:    spec.StatusSegments,
			StatusSep:         spec.StatusSep,
			StatusGitGlyph:    spec.StatusGitGlyph,
			StatusModePill:    spec.StatusModePill,
			StatusLabelColor:  spec.StatusLabelColor,
			StatusValueColor:  spec.StatusValueColor,
			DiffAdd:           spec.DiffAdd,
			DiffDel:           spec.DiffDel,
			DiffContext:       spec.DiffContext,
			DiffHunk:          spec.DiffHunk,
			DiffLineno:        lineno,
			SyntaxKeyword:     spec.SyntaxKeyword,
			SyntaxString:      spec.SyntaxString,
			SyntaxComment:     spec.SyntaxComment,
			Selection:         spec.Selection,
			ChipBg:            spec.ChipBg,
			Cursor:            spec.Cursor,
		})
		if err := merged.Validate(); err != nil {
			return nil, err
		}
		out[name] = merged
	}
	return out, nil
}

// AvailableThemes 返回全部可用主题(内置 + 用户定义),/theme 清单与热切用。
func AvailableThemes() (map[string]theme.Theme, error) {
	fc, err := loadFile()
	if err != nil {
		return nil, err
	}
	return themesFromSpec(fc.Themes)
}

// LoadTheme 解析并校验主题选择:--theme > TOML theme > 配置基线 plain。
// 交互默认主题由 REPL 选择(#108)，第二个返回值供 /theme 使用。
func LoadTheme(override string, tty bool) (theme.Theme, map[string]theme.Theme, error) {
	themes, err := AvailableThemes()
	if err != nil {
		return theme.Theme{}, nil, err
	}
	name := override
	if name == "" {
		// #109：沿用分别读取主题清单与选择键的顺序，旧配置的迁移提示也走这两次读取。
		fc, err := loadFile()
		if err != nil {
			return theme.Theme{}, nil, err
		}
		name = fc.Theme
	}
	if name == "" {
		name = "plain"
	}
	t, ok := themes[name]
	if !ok {
		names := make([]string, 0, len(themes))
		for n := range themes {
			names = append(names, n)
		}
		slices.Sort(names)
		return theme.Theme{}, nil, fmt.Errorf("主题 %q 不存在(可用: %s)", name, strings.Join(names, ", "))
	}
	if !tty {
		t = theme.Plain()
	}
	return t, themes, nil
}

// ThemeKey 供宿主判断是否要用交互默认主题，沿用启动原有的配置读取。
func ThemeKey() string {
	fc, err := loadFile()
	if err != nil {
		return ""
	}
	return fc.Theme
}

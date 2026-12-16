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
// 未知字段由 config 的严格解码报错(typo 无处藏身);
// 非法颜色/缺占位符/未知段名在 Validate 里点名,绝不静默失效。
package uiconfig

import (
	"fmt"
	"slices"
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/theme"
)

// themesFromSpec 把内置主题 + 用户 [themes.*] 合成一张可用主题表。
// 用户主题永远 Overlay 在基座上(默认 plain):半份配置就是半份覆盖。
// 同名覆盖内置:显式写 base = "<同名>" 即从该内置派生。
func themesFromSpec(specs map[string]config.ThemeSpec) (map[string]theme.Theme, error) {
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
	fc, err := config.LoadLegacyUIConfig()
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
		fc, err := config.LoadLegacyUIConfig()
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
	fc, err := config.LoadLegacyUIConfig()
	if err != nil {
		return ""
	}
	return fc.Theme
}

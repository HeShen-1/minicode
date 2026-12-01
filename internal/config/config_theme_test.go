package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfig 把 toml 写进隔离工作目录(MINI_AGENT_DIR),测试各自持有现场。
func writeConfig(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, ".minicode.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 无配置 / 无 theme 键 → plain;显式 theme 键生效;--theme 旗标覆盖 toml。
func TestLoadThemeSelectionPrecedence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir) // 无 toml
	th, _, err := LoadTheme("")
	if err != nil || th.Name != "plain" {
		t.Fatalf("缺省必须 plain, got %s err=%v", th.Name, err)
	}

	writeConfig(t, "theme = \"phosphor\"\n")
	th, _, err = LoadTheme("")
	if err != nil || th.Name != "phosphor" {
		t.Fatalf("toml theme 键必须生效, got %s err=%v", th.Name, err)
	}

	th, _, err = LoadTheme("spectrum") // 旗标 > toml
	if err != nil || th.Name != "spectrum" {
		t.Fatalf("旗标必须覆盖 toml, got %s err=%v", th.Name, err)
	}
}

// 用户主题 = 基座 + 覆盖:没写的字段继承基座;同名覆盖内置需显式 base。
func TestLoadThemeUserThemeDerivesFromBase(t *testing.T) {
	writeConfig(t, `
theme = "mine"

[themes.mine]
base = "spectrum"
prompt = "» "

[themes.mine.colors]
accent = "#FF0000"
`)
	th, all, err := LoadTheme("")
	if err != nil {
		t.Fatal(err)
	}
	if th.Name != "mine" || th.Prompt != "» " || th.Colors.Accent != "#FF0000" {
		t.Fatalf("覆盖字段必须生效: %+v", th)
	}
	if th.Banner != "card" || th.Colors.Fg != "#DDE4F2" { // #93:spectrum 基座默认 card
		t.Fatal("未写字段必须继承 spectrum 基座")
	}
	if _, ok := all["mine"]; !ok {
		t.Fatal("自定义主题必须出现在可用清单里(/theme 热切用)")
	}
	if _, ok := all["phosphor"]; !ok {
		t.Fatal("内置主题仍在清单里")
	}
}

// v2 令牌全部可从 .minicode.toml 装载(配置即产品:能进配置的不硬编码)。
func TestLoadThemeV2Tokens(t *testing.T) {
	writeConfig(t, `
theme = "mine"

[themes.mine]
base = "spectrum"
tool_glyph_ok = "✓"
tool_glyph_err = "✗"
tool_glyph_run = "~"
tool_duration_color = "#00FF00"
status_git_glyph = "⎇"
status_mode_pill = true
menu_keycap_color = "#FFFF00"
cursor = "▮ #FFFF00"
`)
	th, _, err := LoadTheme("")
	if err != nil {
		t.Fatal(err)
	}
	if th.ToolGlyphOk != "✓" || th.ToolGlyphErr != "✗" || th.ToolGlyphRun != "~" ||
		th.ToolDurationColor != "#00FF00" || th.StatusGitGlyph != "⎇" ||
		!th.StatusModePill || th.MenuKeycapColor != "#FFFF00" || th.Cursor != "▮ #FFFF00" {
		t.Fatalf("v2 令牌装载失败: %+v", th)
	}
	// 未写的字段仍继承 spectrum 基座。
	if th.Prompt != "❯ " || th.Banner != "card" { // #93:spectrum 基座默认 card
		t.Fatal("v2 令牌不得破坏基座继承")
	}
}

// 非法 v2 颜色点名报错,绝不静默吞。
func TestLoadThemeRejectsBadV2Color(t *testing.T) {
	writeConfig(t, `
[themes.bad]
tool_duration_color = "#zzz"
`)
	if _, _, err := LoadTheme(""); err == nil || !strings.Contains(err.Error(), "tool_duration_color") {
		t.Fatalf("非法耗时色必须点名, got %v", err)
	}
}

// cursor 令牌:非法值必须点名报错(配置即产品,绝不静默失效)。
func TestLoadThemeRejectsBadCursor(t *testing.T) {
	for _, bad := range []string{`"█ #zzz"`, `"█ red extra"`, `"#FF0000"`} {
		writeConfig(t, `
[themes.bad]
base = "spectrum"
cursor = `+bad+`
`)
		if _, _, err := LoadTheme("bad"); err == nil || !strings.Contains(err.Error(), "cursor") {
			t.Fatalf("非法 cursor %s 必须点名, got %v", bad, err)
		}
	}
}

// #50:diff 令牌可配置、旧拼写别名兼容、非法色点名报错。
func TestLoadThemeDiffTokens(t *testing.T) {
	writeConfig(t, `
[themes.mine]
base = "spectrum"
diff_add = "#123456"
diff_linenoe = "#654321"
`)
	th, _, err := LoadTheme("mine")
	if err != nil || th.DiffAdd != "#123456" || th.DiffLineno != "#654321" {
		t.Fatalf("diff 令牌/别名解析不对: %+v err=%v", th, err)
	}
	writeConfig(t, `
[themes.bad]
base = "spectrum"
diff_del = "#zzz"
`)
	if _, _, err := LoadTheme("bad"); err == nil || !strings.Contains(err.Error(), "diff_del") {
		t.Fatalf("非法 diff 色必须点名, got %v", err)
	}
}

// 未知主题名:报错并列出全部可用名(错误即下一步指引)。
func TestLoadThemeUnknownNameListsAvailable(t *testing.T) {
	writeConfig(t, "theme = \"neon\"\n")
	_, _, err := LoadTheme("")
	if err == nil || !strings.Contains(err.Error(), "plain") || !strings.Contains(err.Error(), "spectrum") {
		t.Fatalf("必须列出可用主题, got %v", err)
	}
}

// 非法值点名报错:坏颜色、缺占位符、坏段名;typo 字段由 Undecoded 拦截。
func TestLoadThemeRejectsBadValuesAndTypos(t *testing.T) {
	writeConfig(t, `
[themes.bad]
base = "plain"
[themes.bad.colors]
fg = "#12345"
`)
	if _, _, err := LoadTheme(""); err == nil || !strings.Contains(err.Error(), "colors.fg") {
		t.Fatalf("坏颜色必须点名: %v", err)
	}

	writeConfig(t, `
[themes.bad2]
base = "plain"
tool_line = "  {name}() → x"
`)
	if _, _, err := LoadTheme(""); err == nil || !strings.Contains(err.Error(), "tool_line") {
		t.Fatalf("缺占位符必须点名: %v", err)
	}

	writeConfig(t, `
[themes.bad3]
base = "plain"
status_segments = ["model", "bogus"]
`)
	if _, _, err := LoadTheme(""); err == nil || !strings.Contains(err.Error(), "status_segments") {
		t.Fatalf("未知段必须点名: %v", err)
	}

	writeConfig(t, `
[themes.typo]
base = "plain"
promt = "» "
`)
	if _, _, err := LoadTheme(""); err == nil || !strings.Contains(err.Error(), "未知配置字段") {
		t.Fatalf("typo 字段必须被 Undecoded 拦截: %v", err)
	}
}

// base 指向非内置名:显式报错(用户主题暂不支持链式派生,v1 边界)。
func TestLoadThemeRejectsNonBuiltinBase(t *testing.T) {
	writeConfig(t, `
[themes.a]
prompt = "a> "

[themes.b]
base = "a"
`)
	_, _, err := LoadTheme("")
	if err == nil || !strings.Contains(err.Error(), "base") {
		t.Fatalf("非内置 base 必须报错: %v", err)
	}
}

// 同名覆盖内置:显式 base = 同名 → 从该内置派生再覆盖。
func TestLoadThemeOverridesBuiltinByName(t *testing.T) {
	writeConfig(t, `
[themes.phosphor]
base = "phosphor"
prompt = "▌ "
`)
	th, _, err := LoadTheme("phosphor")
	if err != nil {
		t.Fatal(err)
	}
	if th.Prompt != "▌ " || th.Banner != "boot" {
		t.Fatalf("同名覆盖必须从内置派生: prompt=%q banner=%q", th.Prompt, th.Banner)
	}
}

// chip_bg 令牌(#77):可从 toml 装载,不写即空(反色药丸);非法值(含通用色表放行的
// 0-255 / 色名)点名主题名与字段,绝不静默吞。
func TestLoadThemeChipBg(t *testing.T) {
	for _, c := range []struct{ name, val string }{
		{"bad", `"nope"`}, {"badblack", `"black"`}, {"badidx", `"9"`},
	} {
		writeConfig(t, "[themes."+c.name+"]\nbase = \"spectrum\"\nchip_bg = "+c.val+"\n")
		if _, _, err := LoadTheme(""); err == nil ||
			!strings.Contains(err.Error(), `"`+c.name+`"`) || !strings.Contains(err.Error(), "chip_bg") {
			t.Errorf("非法 chip_bg %s 必须点名主题与字段, got %v", c.val, err)
		}
	}
	writeConfig(t, `
[themes.solid]
base = "spectrum"
chip_bg = "#1E1E2E"
[themes.kid]
base = "spectrum"
[themes.other]
base = "spectrum"
chip_bg = "#000000"
`)
	_, all, err := LoadTheme("")
	if err != nil {
		t.Fatal(err)
	}
	if all["solid"].ChipBg != "#1E1E2E" || all["kid"].ChipBg != "" || all["other"].ChipBg != "#000000" || all["spectrum"].ChipBg != "" {
		t.Fatalf("chip_bg 装载/继承/覆盖失败: solid=%q kid=%q other=%q spectrum=%q",
			all["solid"].ChipBg, all["kid"].ChipBg, all["other"].ChipBg, all["spectrum"].ChipBg)
	}
}

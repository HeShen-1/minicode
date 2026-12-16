package config

// Version 是产品版本号(启动横幅等展示位使用;发布节奏见 git tag)。
const Version = "0.2.0"

// ThemeColorsSpec 是 [themes.<name>.colors] 段:语义角色名,值格式见 theme.validColor。
type ThemeColorsSpec struct {
	Fg     string `toml:"fg"`
	Dim    string `toml:"dim"`
	Faint  string `toml:"faint"`
	Accent string `toml:"accent"`
	Ok     string `toml:"ok"`
	Warn   string `toml:"warn"`
	Err    string `toml:"err"`
}

// ThemeSpec 是 [themes.<name>] 段。全部可选;零值 = 继承基座。
type ThemeSpec struct {
	Base              string          `toml:"base"`
	Light             bool            `toml:"light"`
	Colors            ThemeColorsSpec `toml:"colors"`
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

// LegacyUIConfig 保留旧宿主的 TOML 数据形状，主题与键位语义由展示层解释。
type LegacyUIConfig struct {
	Theme  string
	Themes map[string]ThemeSpec
	Keys   map[string]string
}

// LoadLegacyUIConfig 共用主配置的严格解码，避免旧宿主与运行配置接受不同的 TOML 字段。
func LoadLegacyUIConfig() (LegacyUIConfig, error) {
	fc, err := loadFile()
	return LegacyUIConfig{Theme: fc.Theme, Themes: fc.Themes, Keys: fc.Keys}, err
}

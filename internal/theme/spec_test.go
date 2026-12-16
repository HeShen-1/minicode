package theme

import (
	"html"
	"os"
	"regexp"
	"strings"
	"testing"
)

// 规格一致性校验:AGENTS.md 规定「主题外观真值规格是 .claude/tui-preview.html,
// 改主题先对规格」。#108 将规格与实现一起收敛为 plain 和 eclipse。
//
// 读取标记过的令牌表，把令牌名映射到 Theme 字段，逐主题比对具体值。
// 色号忽略大小写；模板的文字与空格逐字节比对。

// specPath 规格页相对本包的路径。
const specPath = "../../.claude/tui-preview.html"

// tokenField 令牌名 → Theme 字段取值函数。新增令牌时两边都要登记,
// 漏登记会被下面的「表里令牌全覆盖」断言点名。
var tokenField = map[string]func(Theme) string{
	"fg":                    func(t Theme) string { return t.Colors.Fg },
	"dim":                   func(t Theme) string { return t.Colors.Dim },
	"faint":                 func(t Theme) string { return t.Colors.Faint },
	"accent":                func(t Theme) string { return t.Colors.Accent },
	"ok":                    func(t Theme) string { return t.Colors.Ok },
	"warn":                  func(t Theme) string { return t.Colors.Warn },
	"err":                   func(t Theme) string { return t.Colors.Err },
	"tool_line":             func(t Theme) string { return t.ToolLine },
	"tool_glyph_ok":         func(t Theme) string { return t.ToolGlyphOk },
	"tool_glyph_err":        func(t Theme) string { return t.ToolGlyphErr },
	"tool_glyph_run":        func(t Theme) string { return t.ToolGlyphRun },
	"tool_duration_color":   func(t Theme) string { return t.ToolDurationColor },
	"tool_color_grep":       func(t Theme) string { return t.ToolColors["grep"] },
	"tool_color_glob":       func(t Theme) string { return t.ToolColors["glob"] },
	"tool_color_read_file":  func(t Theme) string { return t.ToolColors["read_file"] },
	"tool_color_bash":       func(t Theme) string { return t.ToolColors["bash"] },
	"tool_color_edit_file":  func(t Theme) string { return t.ToolColors["edit_file"] },
	"tool_color_write_file": func(t Theme) string { return t.ToolColors["write_file"] },
	"status_chip_mode":      func(t Theme) string { return t.StatusChips["mode"] },
	"status_chip_model":     func(t Theme) string { return t.StatusChips["model"] },
	"status_chip_tokens":    func(t Theme) string { return t.StatusChips["tokens"] },
	"status_chip_turn":      func(t Theme) string { return t.StatusChips["turn"] },
	"diff_add":              func(t Theme) string { return t.DiffAdd },
	"diff_del":              func(t Theme) string { return t.DiffDel },
	"diff_context":          func(t Theme) string { return t.DiffContext },
	"diff_hunk":             func(t Theme) string { return t.DiffHunk },
	"diff_lineno":           func(t Theme) string { return t.DiffLineno },
	"syntax_keyword":        func(t Theme) string { return t.SyntaxKeyword },
	"syntax_string":         func(t Theme) string { return t.SyntaxString },
	"syntax_comment":        func(t Theme) string { return t.SyntaxComment },
	"selection":             func(t Theme) string { return t.Selection },
}

// specThemeCols 令牌表表头里的主题列(顺序即列序,跳过前两列「令牌/作用」)。
var specThemeCols = []string{"plain", "eclipse", "daylight"}

var (
	reTable  = regexp.MustCompile(`(?s)<table data-theme-tokens>(.*?)</table>`)
	reHead   = regexp.MustCompile(`<th>([^<]*)</th>`)
	reRow    = regexp.MustCompile(`(?s)<tr>\s*<td><b>([a-z_]+)</b></td>(.*?)</tr>`)
	reCell   = regexp.MustCompile(`(?s)<td>(.*?)</td>`)
	reCode   = regexp.MustCompile(`^<code>([^<]*)</code>`)
	reHex    = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	reNoFill = regexp.MustCompile(`^无色|^反色 SGR|^不输出`) // plain 列的「无值」措辞
)

// parseSpecTokens 抽出规格页全部令牌表:令牌名 → 主题名 → 规格值("" = 无色)。
// #108：只读取带令牌标记的表，避免把同页的欢迎卡或键位表当成令牌表。
func parseSpecTokens(t *testing.T) map[string]map[string]string {
	t.Helper()
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("读规格页: %v", err)
	}
	out := map[string]map[string]string{}
	tables := reTable.FindAllStringSubmatch(string(raw), -1)
	if len(tables) != 3 {
		t.Fatalf("规格令牌表数量 = %d, want 3", len(tables))
	}
	for _, table := range tables {
		head := reHead.FindAllStringSubmatch(table[1], -1)
		if len(head) != 2+len(specThemeCols) {
			t.Fatalf("令牌表列数 = %d, want %d", len(head), 2+len(specThemeCols))
		}
		for i, name := range specThemeCols {
			if col := strings.Fields(head[i+2][1]); len(col) == 0 || col[0] != name {
				t.Fatalf("主题列 %d = %q, want %q", i, head[i+2][1], name)
			}
		}
		for _, m := range reRow.FindAllStringSubmatch(table[1], -1) {
			name := m[1]
			cells := reCell.FindAllStringSubmatch(m[2], -1)
			if len(cells) != 1+len(specThemeCols) {
				t.Fatalf("令牌 %s 的单元格数 = %d, want %d", name, len(cells), 1+len(specThemeCols))
			}
			if _, exists := out[name]; exists {
				t.Fatalf("重复的规格令牌 %q", name)
			}
			vals := map[string]string{}
			for i, th := range specThemeCols {
				cell := strings.TrimSpace(cells[1+i][1])
				if value := reCode.FindStringSubmatch(cell); value != nil {
					vals[th] = normalizeToken(html.UnescapeString(value[1]))
				} else if reNoFill.MatchString(cell) {
					vals[th] = ""
				} else {
					t.Fatalf("规格表格 %s / %s 缺少令牌值: %q", name, th, cell)
				}
			}
			out[name] = vals
		}
	}
	if len(out) == 0 {
		t.Fatal("规格页里一张令牌表都没解析到——表头结构变了?同步更新 parseSpecTokens")
	}
	return out
}

func normalizeToken(value string) string {
	if reHex.MatchString(value) {
		return strings.ToUpper(value)
	}
	return value
}

// TestBuiltinThemesMatchSpec 内置主题的令牌值必须与规格页逐项相等。
func TestBuiltinThemesMatchSpec(t *testing.T) {
	spec := parseSpecTokens(t)
	for token, cols := range spec {
		get, ok := tokenField[token]
		if !ok {
			t.Errorf("规格页令牌 %q 未在 tokenField 登记(新令牌要两边同步)", token)
			continue
		}
		for _, name := range specThemeCols {
			want := cols[name]
			th, ok := Builtin(name)
			if !ok {
				t.Fatalf("规格主题 %q 不在内置清单", name)
			}
			if got := normalizeToken(get(th)); got != want {
				t.Errorf("%s.%s: 规格 %q, 代码 %q —— 改主题先对规格(AGENTS.md)", name, token, want, got)
			}
		}
	}
}

// TestSpecTokensAllCovered 反向:Go 侧登记的令牌必须都出现在规格页,
// 防止 tokenField 里留着已从规格删除的旧令牌。
func TestSpecTokensAllCovered(t *testing.T) {
	spec := parseSpecTokens(t)
	for token := range tokenField {
		if _, ok := spec[token]; !ok {
			t.Errorf("tokenField 里的 %q 在规格页找不到对应行", token)
		}
	}
}

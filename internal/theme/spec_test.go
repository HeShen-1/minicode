package theme

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// 规格一致性校验:AGENTS.md 规定「主题外观真值规格是 .claude/tui-preview.html,
// 改主题先对规格」。#108 将规格与实现一起收敛为 plain 和 eclipse。
//
// 做法:解析规格页里「令牌规范」两张表(diff_*、syntax_*、selection),把
// snake_case 令牌名映射到 Theme 字段,逐主题比对 <code>#HEX</code>。
// 规格列写「无色」(plain)的,要求 Go 侧为空串。

// specPath 规格页相对本包的路径。
const specPath = "../../.claude/tui-preview.html"

// tokenField 令牌名 → Theme 字段取值函数。新增令牌时两边都要登记,
// 漏登记会被下面的「表里令牌全覆盖」断言点名。
var tokenField = map[string]func(Theme) string{
	"diff_add":       func(t Theme) string { return t.DiffAdd },
	"diff_del":       func(t Theme) string { return t.DiffDel },
	"diff_context":   func(t Theme) string { return t.DiffContext },
	"diff_hunk":      func(t Theme) string { return t.DiffHunk },
	"diff_lineno":    func(t Theme) string { return t.DiffLineno },
	"syntax_keyword": func(t Theme) string { return t.SyntaxKeyword },
	"syntax_string":  func(t Theme) string { return t.SyntaxString },
	"syntax_comment": func(t Theme) string { return t.SyntaxComment },
	"selection":      func(t Theme) string { return t.Selection },
}

// specThemeCols 令牌表表头里的主题列(顺序即列序,跳过前两列「令牌/作用」)。
var specThemeCols = []string{"plain", "eclipse"}

var (
	reTable  = regexp.MustCompile(`(?s)<table data-theme-tokens>(.*?)</table>`)
	reHead   = regexp.MustCompile(`<th>([^<]*)</th>`)
	reRow    = regexp.MustCompile(`(?s)<tr>\s*<td><b>([a-z_]+)</b></td>(.*?)</tr>`)
	reCell   = regexp.MustCompile(`(?s)<td>(.*?)</td>`)
	reHex    = regexp.MustCompile(`#[0-9A-Fa-f]{6}`)
	reNoFill = regexp.MustCompile(`^无色|^反色 SGR|^不输出`) // plain 列的「无值」措辞
)

// parseSpecTokens 抽出规格页全部令牌表:令牌名 → 主题名 → 规格值("" = 无色)。
// #108：只读取标记过的两张表，避免把同页的欢迎卡或键位表当成令牌表。
func parseSpecTokens(t *testing.T) map[string]map[string]string {
	t.Helper()
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("读规格页: %v", err)
	}
	out := map[string]map[string]string{}
	tables := reTable.FindAllStringSubmatch(string(raw), -1)
	if len(tables) != 2 {
		t.Fatalf("规格令牌表数量 = %d, want 2", len(tables))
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
				cell := cells[1+i][1]
				if hex := reHex.FindString(cell); hex != "" {
					vals[th] = strings.ToUpper(hex)
				} else if reNoFill.MatchString(strings.TrimSpace(cell)) {
					vals[th] = ""
				} else {
					t.Fatalf("规格表格 %s / %s 看不懂(既无 #HEX 也非无色): %q", name, th, cell)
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

func normalizeColor(c string) string {
	if c == "" {
		return ""
	}
	return strings.ToUpper(c)
}

// TestBuiltinThemesMatchSpec 内置主题的令牌色必须与规格页逐项相等。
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
			if got := normalizeColor(get(th)); got != want {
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

package theme

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// 规格一致性校验:AGENTS.md 规定「主题外观真值规格是 .claude/tui-preview.html,
// 改主题先对规格」。此前没有任何自动校验,代码与规格悄悄分叉过(phosphor 的
// selection 令牌:#56 同一提交里规格写 #33FF66、代码写 #B6FFC9,无人察觉)。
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
var specThemeCols = []string{"plain", "phosphor", "paperwhite", "spectrum"}

var (
	reRow    = regexp.MustCompile(`(?s)<tr>\s*<td><b>([a-z_]+)</b></td>(.*?)</tr>`)
	reCell   = regexp.MustCompile(`(?s)<td>(.*?)</td>`)
	reHex    = regexp.MustCompile(`#[0-9A-Fa-f]{6}`)
	reNoFill = regexp.MustCompile(`^无色|^反色 SGR|^不输出`) // plain 列的「无值」措辞
)

// parseSpecTokens 抽出规格页全部令牌表:令牌名 → 主题名 → 规格值("" = 无色)。
// 两张表结构同构,一律按「首列 <b>令牌</b>」识别,不依赖表所在章节。
func parseSpecTokens(t *testing.T) map[string]map[string]string {
	t.Helper()
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("读规格页: %v", err)
	}
	out := map[string]map[string]string{}
	for _, m := range reRow.FindAllStringSubmatch(string(raw), -1) {
		name, body := m[1], m[2]
		cells := reCell.FindAllStringSubmatch(body, -1)
		// cells[0] 是「作用」列,之后按 specThemeCols 对位。
		if len(cells) < 1+len(specThemeCols) {
			continue // 非令牌表(键位/区表等)或行残缺
		}
		vals := map[string]string{}
		for i, th := range specThemeCols {
			cell := cells[1+i][1]
			if hex := reHex.FindString(cell); hex != "" {
				vals[th] = strings.ToUpper(hex)
				continue
			}
			if reNoFill.MatchString(strings.TrimSpace(cell)) {
				vals[th] = ""
				continue
			}
			t.Fatalf("规格表格 %s / %s 看不懂(既无 #HEX 也非无色): %q", name, th, cell)
		}
		out[name] = vals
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
			th, _ := Builtin(name)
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

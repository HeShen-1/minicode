package welcome

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// 固定时间轴(函数而非包级 var:组件包零包级 var 的纪律,ADR-0001,测试文件同守)。
func now() time.Time { return time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC) }

func ago(d time.Duration) time.Time { return now().Add(-d) }

func ago30s() time.Time { return ago(30 * time.Second) }
func ago3h() time.Time  { return ago(3 * time.Hour) }
func ago2d() time.Time  { return ago(2 * 24 * time.Hour) }
func ago8d() time.Time  { return ago(8 * 24 * time.Hour) }

func fullFact() Facts {
	return Facts{
		Git:          Git{Branch: "main", Added: 2, Changed: 1},
		Instructions: Instructions{Source: "AGENTS.md"},
		MCPServers:   2,
		Version:      "0.2.0",
		Last:         &Session{Name: "修复后台收口", StartedAt: ago3h()},
		Now:          now(),
	}
}

// variants 从满事实出发,逐个维度换成该维度的取值(宽度 × 事实 × 开关矩阵的事实轴)。
func variants() map[string]Facts {
	out := map[string]Facts{"all": fullFact()}
	for name, g := range map[string]Git{
		"clean": {Branch: "main"}, "dirty": {Branch: "main", Added: 2, Changed: 1},
		"added-only": {Branch: "main", Added: 3}, "non-git": {},
	} {
		f := fullFact()
		f.Git = g
		out["git-"+name] = f
	}
	for name, i := range map[string]Instructions{
		"none": {}, "loaded": {Source: "AGENTS.md"}, "truncated": {Source: "CLAUDE.md", Truncated: true},
	} {
		f := fullFact()
		f.Instructions = i
		out["instr-"+name] = f
	}
	for _, n := range []int{0, 2, 12} {
		f := fullFact()
		f.MCPServers = n
		out["mcp-"+strconv.Itoa(n)] = f
	}
	for name, v := range map[string]string{"empty": "", "version": "0.2.0"} {
		f := fullFact()
		f.Version = v
		out["ver-"+name] = f
	}
	for name, s := range map[string]*Session{
		"none":   nil,
		"30s":    {Summary: "刚结束的那次", StartedAt: ago30s()},
		"3h":     {Summary: "三小时前", StartedAt: ago3h()},
		"2d":     {Summary: "两天前", StartedAt: ago2d()},
		"8d":     {Summary: "八天前", StartedAt: ago8d()},
		"name":   {Name: "修复后台收口", Summary: "首问摘要", StartedAt: ago3h()},
		"cjk":    {Summary: "把工具卡的明细展开后按 q 收起的边界情况修一下", StartedAt: ago3h()},
		"emoji":  {Summary: "🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀 ship it 👨‍👩‍👧‍👦 done", StartedAt: ago3h()},
		"future": {Summary: "时钟漂移", StartedAt: now().Add(time.Hour)},
	} {
		f := fullFact()
		f.Last = s
		out["last-"+name] = f
	}
	return out
}

// hasBackground 行里是否有背景 SGR(40–47 / 100–107):按 ; 拆参数逐个看并跳过
// 扩展色(38;2;r;g;b)的分量——真彩前景 38;2;90;101;120 里就含 101,不能用正则整段匹配。
func hasBackground(l string) bool {
	for _, m := range regexp.MustCompile(`\x1b\[([0-9;]*)m`).FindAllStringSubmatch(l, -1) {
		var ps []int
		for _, p := range strings.Split(m[1], ";") {
			n, err := strconv.Atoi(p)
			if err != nil {
				n = -1
			}
			ps = append(ps, n)
		}
		for i := 0; i < len(ps); i++ {
			switch ps[i] {
			case 38, 48, 58:
				if i+1 < len(ps) && ps[i+1] == 5 {
					i += 2
				} else {
					i += 4
				}
			case 100, 101, 102, 103, 104, 105, 106, 107, 40, 41, 42, 43, 44, 45, 46, 47:
				return true
			}
		}
	}
	return false
}

// invariants 逐例断言的硬契约:行数、宽度、无背景 SGR、单栏无右栏事实、提示行只含整条。
func invariants(t *testing.T, w int, cfg Config, lines []string) {
	t.Helper()
	want := 5
	if !cfg.ShowKeyHints {
		want = 4
	}
	if len(lines) != want {
		t.Fatalf("行数 = %d, want %d: %q", len(lines), want, lines)
	}
	W := min(w, 80)
	for i, l := range lines {
		if hasBackground(l) {
			t.Fatalf("line %d 含背景 SGR: %q", i, l)
		}
	}
	for i := range 4 {
		if dw := uniseg.StringWidth(ansi.Strip(lines[i])); dw != W {
			t.Fatalf("line %d 显示宽度 = %d, want %d: %q", i, dw, W, ansi.Strip(lines[i]))
		}
	}
	if W-2 < twoColInner {
		for i := range 4 {
			for _, s := range []string{"上次", "MCP", "v0"} {
				if strings.Contains(ansi.Strip(lines[i]), s) {
					t.Fatalf("单栏(宽 %d)不该出现右栏事实 %q: %q", W, s, ansi.Strip(lines[i]))
				}
			}
		}
	}
	if cfg.ShowKeyHints {
		hint := ansi.Strip(lines[4])
		if dw := uniseg.StringWidth(hint); dw > W {
			t.Fatalf("提示行宽 %d > 卡片宽 %d: %q", dw, W, hint)
		}
		for _, item := range strings.Split(strings.TrimPrefix(hint, "  "), "  ") {
			if item == "" {
				continue
			}
			ok := (cfg.HelpKey != "" && item == cfg.HelpKey+" 键位面板") ||
				item == "/resume 续上次" || item == "/init 生成指令文件"
			if !ok {
				t.Fatalf("提示行含半条或未知条目 %q: %q", item, hint)
			}
		}
	}
}

// 矩阵:宽度 × 事实 × 开关 × 主题,每例过全部不变量。
func TestRenderInvariants(t *testing.T) {
	vs := variants()
	for _, th := range []theme.Theme{theme.Spectrum(), theme.Plain()} {
		for _, w := range []int{160, 80, 62, 61, 40, 20, 3, 2, 1} {
			for _, f := range vs {
				for _, hk := range []struct {
					show bool
					key  string
				}{{true, "?"}, {false, "?"}, {true, ""}} {
					cfg := Config{Theme: th, ShowKeyHints: hk.show, HelpKey: hk.key}
					lines := Render(w, cfg, f)
					invariants(t, w, cfg, lines)
				}
			}
		}
	}
	if Render(0, Config{}, fullFact()) != nil || Render(-1, Config{}, fullFact()) != nil {
		t.Fatal("w ≤ 0 必须 nil")
	}
}

func stripped(w int, cfg Config, f Facts) []string {
	var out []string
	for _, l := range Render(w, cfg, f) {
		out = append(out, ansi.Strip(l))
	}
	return out
}

func TestRenderCells(t *testing.T) {
	cfg := Config{Theme: theme.Spectrum(), ShowKeyHints: true, HelpKey: "?"}
	t.Run("80 wide full", func(t *testing.T) {
		got := stripped(80, cfg, fullFact())
		want := []string{
			"╭" + strings.Repeat("─", 39) + "┬" + strings.Repeat("─", 38) + "╮",
			"│ ⎇ main +2 ~1" + strings.Repeat(" ", 26) + "│ 上次 · 修复后台收口 · 3h" + strings.Repeat(" ", 13) + "│",
			"│ AGENTS.md 已载" + strings.Repeat(" ", 24) + "│ MCP 2 · v0.2.0" + strings.Repeat(" ", 23) + "│",
			"╰" + strings.Repeat("─", 39) + "┴" + strings.Repeat("─", 38) + "╯",
			"  ? 键位面板  /resume 续上次",
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("row %d:\n got %q\nwant %q", i, got[i], want[i])
			}
		}
	})
	t.Run("160 capped to 80", func(t *testing.T) {
		for i, l := range stripped(160, cfg, fullFact()) {
			if l != stripped(80, cfg, fullFact())[i] {
				t.Fatalf("row %d: 160 列必须与 80 列相同: %q", i, l)
			}
		}
	})
	t.Run("62 two columns", func(t *testing.T) {
		got := stripped(62, cfg, fullFact())
		if !strings.HasPrefix(got[0], "╭"+strings.Repeat("─", 30)+"┬") {
			t.Fatalf("内宽 60 分两栏: %q", got[0])
		}
		if !strings.HasPrefix(got[1], "│ ⎇ main +2 ~1") || !strings.Contains(got[1], "│ 上次 · 修复后台收口 · 3h") {
			t.Fatalf("row 2: %q", got[1])
		}
	})
	t.Run("61 single column drops right facts", func(t *testing.T) {
		got := stripped(61, cfg, fullFact())
		if strings.Contains(got[0], "┬") {
			t.Fatalf("内宽 59 不该分栏: %q", got[0])
		}
		if !strings.HasPrefix(got[1], "│ ⎇ main +2 ~1") || !strings.HasPrefix(got[2], "│ AGENTS.md 已载") {
			t.Fatalf("左栏事实必须保留: %q / %q", got[1], got[2])
		}
	})
	t.Run("missing facts leave blank cells", func(t *testing.T) {
		f := fullFact()
		f.Git = Git{Branch: "main"}
		if r := stripped(80, cfg, f)[1]; !strings.HasPrefix(r, "│ ⎇ main  ") || strings.Contains(r, "+") || strings.Contains(r, "~") {
			t.Fatalf("clean 只显示分支名: %q", r)
		}
		f.Git = Git{}
		if r := stripped(80, cfg, f)[1]; !strings.HasPrefix(r, "│"+strings.Repeat(" ", 39)+"│ 上次") {
			t.Fatalf("非 git 留空: %q", r)
		}
		f = fullFact()
		f.Version, f.MCPServers = "", 0
		if r := stripped(80, cfg, f)[2]; !strings.HasSuffix(r, "│"+strings.Repeat(" ", 38)+"│") {
			t.Fatalf("MCP 与版本都缺留空: %q", r)
		}
		f.MCPServers, f.Version = 1, ""
		if !strings.Contains(stripped(80, cfg, f)[2], "│ MCP 1") || strings.Contains(stripped(80, cfg, f)[2], "·") {
			t.Fatal("只有 MCP 时不该有分隔点")
		}
		f.MCPServers, f.Version = 0, "0.2.0"
		if r := stripped(80, cfg, f)[2]; !strings.Contains(r, "│ v0.2.0") || strings.Contains(r, "·") {
			t.Fatalf("只有版本时不该有分隔点: %q", r)
		}
		f = fullFact()
		f.Instructions = Instructions{}
		if r := stripped(80, cfg, f)[2]; !strings.HasPrefix(r, "│"+strings.Repeat(" ", 39)+"│") {
			t.Fatalf("没指令文件留空: %q", r)
		}
	})
	t.Run("truncated instruction", func(t *testing.T) {
		f := fullFact()
		f.Instructions = Instructions{Source: "CLAUDE.md", Truncated: true}
		if r := stripped(80, cfg, f)[2]; !strings.HasPrefix(r, "│ CLAUDE.md 已载 · 已截断") {
			t.Fatalf("row 3: %q", r)
		}
	})
	t.Run("ages", func(t *testing.T) {
		for want, at := range map[string]time.Time{"<1m": ago30s(), "1m": ago(90 * time.Second), "30m": ago(30 * time.Minute), "3h": ago3h(), "2d": ago2d(), "11-23": ago8d()} {
			f := fullFact()
			f.Last = &Session{Summary: "x", StartedAt: at}
			if !strings.Contains(stripped(80, cfg, f)[1], "· "+want) {
				t.Fatalf("age %s: %q", want, stripped(80, cfg, f)[1])
			}
		}
		f := fullFact()
		f.Last = &Session{Summary: "x", StartedAt: now()}
		if !strings.Contains(stripped(80, cfg, f)[1], "· <1m") {
			t.Fatal("不足 1 分钟 = <1m")
		}
		f.Last = &Session{Summary: "x", StartedAt: now().Add(-90 * time.Minute)}
		if !strings.Contains(stripped(80, cfg, f)[1], "· 1h") {
			t.Fatal("90 分钟 = 1h")
		}
	})
	t.Run("name over summary", func(t *testing.T) {
		f := fullFact()
		f.Last = &Session{Name: "显示名", Summary: "首问", StartedAt: ago3h()}
		r := stripped(80, cfg, f)[1]
		if !strings.Contains(r, "显示名") || strings.Contains(r, "首问") {
			t.Fatalf("row 2: %q", r)
		}
	})
	t.Run("hint line rules", func(t *testing.T) {
		f := fullFact() // 有上次、有指令文件 → 键位面板 + resume
		if h := stripped(80, cfg, f)[4]; h != "  ? 键位面板  /resume 续上次" {
			t.Fatalf("hint: %q", h)
		}
		f.Last = nil
		if h := stripped(80, cfg, f)[4]; h != "  ? 键位面板" {
			t.Fatalf("hint 无上次: %q", h)
		}
		f.Instructions = Instructions{}
		if h := stripped(80, cfg, f)[4]; h != "  ? 键位面板  /init 生成指令文件" {
			t.Fatalf("hint 无指令: %q", h)
		}
		f.Last = &Session{Summary: "s", StartedAt: ago3h()}
		if h := stripped(80, cfg, f)[4]; h != "  ? 键位面板  /resume 续上次  /init 生成指令文件" {
			t.Fatalf("hint 全三段顺序: %q", h)
		}
		noKey := Config{Theme: theme.Plain(), ShowKeyHints: true}
		if h := stripped(80, noKey, fullFact())[4]; h != "  /resume 续上次" {
			t.Fatalf("HelpKey 空 → 省略键位面板: %q", h)
		}
		// 放不下从右整条丢:宽 20(前导 2 后 18 格)只放得下「? 键位面板  /resume 续上次」(28 格放不下)。
		if h := stripped(20, cfg, f)[4]; h != "  ? 键位面板" {
			t.Fatalf("hint 窄屏: %q", h)
		}
		// 宽 10:前导 2 + 10 = 12 > 10 → 一条都放不下,仍是第 5 行(空)。
		if lines := Render(10, cfg, f); len(lines) != 5 || lines[4] != "" {
			t.Fatalf("hint 放不下任何条目仍是 5 行: %q", lines)
		}
		off := Config{Theme: theme.Plain(), ShowKeyHints: false, HelpKey: "?"}
		if lines := Render(80, off, f); len(lines) != 4 {
			t.Fatalf("开关关 = 4 行: %q", lines)
		}
	})
	t.Run("truncation keeps graphemes", func(t *testing.T) {
		// sessionCell 取右栏「上次」格的纯文本(整格:从「上次」起到右竖边,去补齐空格)。
		sessionCell := func(w int, f Facts) string {
			r := ansi.Strip(Render(w, cfg, f)[1])
			i := strings.Index(r, "上次")
			if i < 0 {
				return "" // 单栏:右栏整栏不显示
			}
			return strings.TrimRight(strings.TrimSuffix(r[i:], "│"), " ")
		}
		// 栏宽与 Render 同一口径:双栏左 = inner/2、右 = inner − 左 − 1;单栏只有左 = inner。
		leftCol := func(w int) int {
			if w-2 < twoColInner {
				return w - 2
			}
			return (w - 2) / 2
		}
		rightCol := func(w int) int {
			if w-2 < twoColInner {
				return 0
			}
			return (w - 2) - leftCol(w) - 1
		}
		// 紧凑:… 占 1 格,边界上至多再让出 1 格给放不下的宽 grapheme;再多就是把状态当宽度了。
		// 注:截点落进分隔点/运算符(" · " / " +" / " ~")时会因 trimDanglingSep 多让出至多 3 格,
		// 这类边界用例不走 tight,改走精确字符串断言。
		tight := func(name string, w, col int, cell string) {
			t.Helper()
			if col == 0 {
				if cell != "" {
					t.Fatalf("%s @%d: 单栏不该有右栏: %q", name, w, cell)
				}
				return
			}
			if !strings.HasSuffix(cell, "…") || !utf8.ValidString(cell) {
				t.Fatalf("%s @%d: cell %q (col %d)", name, w, cell, col)
			}
			if dw := uniseg.StringWidth(tui.Strip(cell)); dw > col-2 || dw < col-3 {
				t.Fatalf("%s @%d: cell %q 宽 %d, want %d..%d (col %d)", name, w, cell, dw, col-3, col-2, col)
			}
			if strings.HasSuffix(cell, " ·") || strings.HasSuffix(cell, "·…") {
				t.Fatalf("%s @%d: 不该以悬空分隔点结尾: %q", name, w, cell)
			}
		}
		for name, s := range map[string]*Session{
			"cjk":      {Summary: "把工具卡的明细展开后按 q 收起的边界情况修一下", StartedAt: ago3h()},
			"cjk-pure": {Summary: "把工具卡的明细展开后按退出键收起的边界情况修一下并补测试", StartedAt: ago3h()}, // 28 字,无一个 ASCII
			"emoji":    {Summary: "🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀🚀 ship it 👨‍👩‍👧‍👦 done", StartedAt: ago3h()},
			"ascii":    {Summary: "a-very-long-session-summary-that-never-fits", StartedAt: ago3h()},
			"ascii42":  {Summary: "abcdefghijklmnopqrstuvwxyz0123456789ABCDE", StartedAt: ago3h()}, // 42 字
		} {
			f := fullFact()
			f.Last = s
			for _, w := range []int{80, 62, 40} {
				cell := sessionCell(w, f) // 纯 CJK 曾经在这里 panic(把 uniseg 的状态当宽度)
				tight(name, w, rightCol(w), cell)
				if name == "emoji" && strings.Contains(cell, "👨‍") {
					t.Fatalf("%s @%d: 劈开了 ZWJ 家庭 emoji: %q", name, w, cell)
				}
			}
			// @80 截点在名字里:名字必须留下实质内容(不是「上次 ·…」)。
			if cell := sessionCell(80, f); !strings.HasPrefix(cell, "上次 · "+s.Summary[:12]) || !strings.HasSuffix(cell, "…") {
				t.Fatalf("%s @80: 截断后名字不能为空: %q", name, cell)
			}
		}
		// 左栏同样:纯 CJK 分支名(无 ASCII)在 80 / 62 / 40 都不 panic,格宽守上限、不劈字。
		for _, w := range []int{80, 62, 40} {
			f := fullFact()
			f.Git = Git{Branch: strings.Repeat("功能分支", 8), Added: 2, Changed: 1}
			lines := Render(w, cfg, f)
			invariants(t, w, cfg, lines)
			r := ansi.Strip(lines[1])
			i := len("│ ")
			left := strings.TrimRight(r[i:i+strings.Index(r[i:], "│")], " ")
			tight("cjk-branch", w, leftCol(w), left)
			if !strings.HasPrefix(left, "⎇ 功能分支功能分支") || !utf8.ValidString(left) {
				t.Fatalf("CJK 分支 @%d: %q", w, left)
			}
		}
	})
}

// sgr 主题色令牌经 lipgloss 着色时实际发出的 SGR 前缀。
func sgr(colour string) string {
	r := lipgloss.NewStyle().Foreground(lipgloss.Color(colour)).Render("x")
	return r[:strings.Index(r, "x")]
}

func TestRenderColours(t *testing.T) {
	th := theme.Spectrum()
	cfg := Config{Theme: th, ShowKeyHints: true, HelpKey: "?"}
	f := fullFact()
	f.Instructions = Instructions{Source: "AGENTS.md", Truncated: true}
	lines := Render(80, cfg, f)
	for i, l := range lines {
		if hasBackground(l) {
			t.Fatalf("line %d 背景 SGR: %q", i, l)
		}
	}
	warn, faint, fg, dim := sgr(th.Colors.Warn), sgr(th.Colors.Faint), sgr(th.Colors.Fg), sgr(th.Colors.Dim)
	for _, want := range []string{" +2", " ~1"} {
		if !strings.Contains(lines[1], warn+want) {
			t.Fatalf("Warn 必须恰在 %q 上: %q", want, lines[1])
		}
	}
	if !strings.Contains(lines[2], warn+" · 已截断") {
		t.Fatalf("已截断必须 Warn: %q", lines[2])
	}
	// Warn 只出现在这三段上:去掉它们后再无 Warn 序列。
	rest := strings.ReplaceAll(strings.ReplaceAll(lines[1], warn, "\x00"), faint, "") + strings.ReplaceAll(lines[2], warn, "\x00")
	if n := strings.Count(rest, "\x00"); n != 3 {
		t.Fatalf("Warn 段数 = %d, want 3", n)
	}
	if !strings.HasPrefix(lines[0], faint+"╭") || !strings.HasPrefix(lines[4], "  "+dim) {
		t.Fatalf("边框 Faint / 提示行 Dim: %q / %q", lines[0], lines[4])
	}
	if !strings.Contains(lines[1], faint+"⎇") || !strings.Contains(lines[1], fg+" main") {
		t.Fatalf("字形 Faint、分支 Fg: %q", lines[1])
	}
	// plain 主题(颜色令牌全空)零 SGR。
	for i, l := range Render(80, Config{Theme: theme.Plain(), ShowKeyHints: true, HelpKey: "?"}, f) {
		if strings.Contains(l, "\x1b[") {
			t.Fatalf("plain line %d 带 SGR: %q", i, l)
		}
	}
	// 没配字形退回 git。
	if !strings.Contains(ansi.Strip(Render(80, Config{Theme: theme.Plain()}, Facts{Git: Git{Branch: "main"}})[1]), "│ git main") {
		t.Fatal("StatusGitGlyph 空 → git")
	}
	if !strings.Contains(ansi.Strip(Render(80, cfg, Facts{Git: Git{Branch: "main"}})[1]), "│ ⎇ main") {
		t.Fatal("字形取主题 StatusGitGlyph")
	}
}

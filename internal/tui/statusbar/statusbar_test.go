package statusbar

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
)

// 组件缝(#82):状态行的测试只经显式入参(Config + State + 宽度)渲染并断言字节,
// 不读不写任何全局。期望字节随迁自 cmd/minicode/statusline_test.go,一条不丢。

// plainLine 在默认宿主环境(plain 主题、非 TTY,与适配器的零值全局一致)下不限宽渲染。
func plainLine(s State) string { return Render(Config{Theme: theme.Plain()}, s, 0)[0] }

// 状态行五项(#24):model | profile | 权限档位 | 会话累计 in/out tokens | turn n/N。
// 渲染是纯函数:state → string;测试用 ansi.Strip 剥掉 lipgloss 样式后比对纯文本。
func TestRenderStatusLineContent(t *testing.T) {
	st := State{
		Model:     "glm-5.3-flash",
		Profile:   "default",
		Mode:      permission.ModeWork,
		TokensIn:  120,
		TokensOut: 45,
		CtxUsed:   120, // #39:ctx 只看最近一轮 prompt
		Turn:      3,
		MaxTurns:  20,
	}
	plain := ansi.Strip(plainLine(st))
	want := "glm-5.3-flash | ctx 120"
	if plain != want {
		t.Fatalf("状态行五项:\n got %q\nwant %q", plain, want)
	}
}

// 启动时(零状态)也要有一行:turn 0/20,tokens 为 0。
func TestRenderStatusLineAtStartup(t *testing.T) {
	st := State{Model: "glm-5.3-flash", Profile: "default",
		Mode: permission.ModeDefault, MaxTurns: 20}
	plain := ansi.Strip(plainLine(st))
	if !strings.Contains(plain, "ctx 0") && strings.HasSuffix(plain, "turn 0/20") {
		t.Fatalf("启动态状态行: got %q", plain)
	}
	if plain != "glm-5.3-flash | ctx 0" {
		t.Fatalf("启动态完整行: got %q", plain)
	}
}

// lipgloss 暗色/暗淡样式:渲染输出必须携带 faint SGR(\x1b[2m);
// 打印时经 colorprofile.Writer 自动降级(非 TTY 无码),渲染层恒有样式。
func TestRenderStatusLineStyledDim(t *testing.T) {
	st := State{Model: "m", Profile: "p", Mode: permission.ModeYolo, MaxTurns: 20}
	if !strings.Contains(plainLine(st), "\x1b[2m") {
		t.Fatal("状态行必须带暗淡样式(ANSI faint)")
	}
}

// v2 状态行:git 字形与 mode 药丸只对非 plain 主题生效,plain 原样。
func TestStatusLineV2Tokens(t *testing.T) {
	st := State{
		Model: "glm", Profile: "default", Mode: permission.ModeWork, MaxTurns: 20,
		GitBranch: "main", User: "river", Host: "host", Cwd: "~/p",
	}
	if got := ansi.Strip(plainLine(st)); !strings.Contains(got, "git main") {
		t.Fatalf("plain 的 git 段必须保留文字标签: %q", got)
	}

	got := Render(Config{Theme: theme.Eclipse(), TTY: true}, st, 0)[0]
	stripped := ansi.Strip(got)
	if !strings.Contains(stripped, "⎇ main") || strings.Contains(stripped, "git main") {
		t.Fatalf("eclipse 的 git 字形应替掉文字标签: %q", stripped)
	}
	if p := pillSGR(t, got, " work "); !p.reverse || p.hasBg {
		t.Fatalf("mode 药丸默认应为反色药丸、无底色: %+v in %q", p, got)
	}
}

// 徽章画法(#77):默认反色药丸、设 chip_bg 为实心底、非 TTY 不加内边距/反色。
func TestStatusLineChipReverse(t *testing.T) {
	st := State{
		Model: "glm", Profile: "default", Mode: permission.ModeWork, MaxTurns: 20,
		GitBranch: "main", User: "river", Host: "host", Cwd: "~/p", Turn: 3, TokensIn: 1200, TokensOut: 300,
	}
	// 固定布局顶栏会吞掉 model 段,这里要它出场(IdentityInHeader=false)。
	tty := func(th theme.Theme) Config { return Config{Theme: th, TTY: true} }

	// eclipse 默认:model 徽章是反色药丸;档位药丸按档位着色(#79:work = Ok 绿,
	// 不再被 StatusChips["mode"] 的固定色抢先),同样是反色药丸(无 48;)。
	sp := theme.Eclipse()
	sp.StatusSegments = []string{"model", "mode"}
	got := Render(tty(sp), st, 0)[0]
	for text, fg := range map[string]string{" glm ": "38;2;141;216;248", " work ": "38;2;124;224;195"} {
		p := pillSGR(t, got, text)
		if !p.reverse || p.hasBg || !strings.Contains(p.sgr, fg) {
			t.Errorf("eclipse 默认徽章 %q 应为反色药丸(段色 %s): %+v", text, fg, p)
		}
	}

	// 设 chip_bg:出 48;2; 且值 = 段色 15% 混 chip_bg 85%,无反色。
	solid := sp.Overlay(theme.Theme{Name: "solid", ChipBg: "#1E1E2E"})
	got = Render(tty(solid), st, 0)[0]
	for text, bg := range map[string]string{" glm ": "48;2;46;57;76", " work ": "48;2;43;58;68"} {
		p := pillSGR(t, got, text)
		if p.reverse || !p.hasBg || !strings.Contains(p.sgr, bg) {
			t.Errorf("chip_bg 实心底徽章 %q: %+v, want %s", text, p, bg)
		}
	}

	// 非 TTY:不加内边距、不加反色、不新增底色,逐字节等于基线。
	for _, c := range []struct {
		name string
		th   theme.Theme
		want string
	}{
		{"with chips", customChipTheme(), customChipNonTTYBaseline},
		{"without chips", customLabelTheme(), customLabelNonTTYBaseline},
	} {
		if got := Render(Config{Theme: c.th}, st, 0)[0]; got != c.want {
			t.Errorf("%s 非 TTY 基线逐字节不一致:\n got %q\nwant %q", c.name, got, c.want)
		}
	}

	// 非 TTY + chip_bg 非空:只有 ChipStyle 生效——出底色、无反色,段文本不加内边距。
	got = Render(Config{Theme: customChipTheme().Overlay(theme.Theme{Name: "solid", ChipBg: "#1E1E2E"})}, st, 0)[0]
	for text, bg := range map[string]string{"glm": "48;2;41;59;77", "work": "48;2;63;48;77"} {
		p := pillSGR(t, got, text)
		if p.reverse || !p.hasBg || !strings.Contains(p.sgr, bg) || p.txt != text {
			t.Errorf("非 TTY 实心底徽章 %q 应无内边距、无反色: %+v, want %s", text, p, bg)
		}
	}
}

// #79:eclipse 档位药丸按档位着色(work=Ok plan=Warn yolo=Err),default 不画药丸。
func TestStatusLineEclipseModePillByMode(t *testing.T) {
	sp := theme.Eclipse()
	sp.StatusSegments = []string{"mode"}
	cfg := Config{Theme: sp, TTY: true}
	st := State{Mode: permission.ModeWork}
	for mode, fg := range map[permission.Mode]string{
		permission.ModeWork: "38;2;124;224;195",
		permission.ModePlan: "38;2;245;166;49",
		permission.ModeYolo: "38;2;242;107;122",
	} {
		st.Mode = mode
		p := pillSGR(t, Render(cfg, st, 0)[0], " "+string(mode)+" ")
		if !p.reverse || p.hasBg || p.txt != " "+string(mode)+" " || !strings.Contains(p.sgr, fg) {
			t.Errorf("%s 档应为 %s 反色药丸: %+v", mode, fg, p)
		}
	}

	// default 档:不出药丸,走原文本分支(无内边距、无反色)。
	st.Mode = permission.ModeDefault
	got := Render(cfg, st, 0)[0]
	if plain := ansi.Strip(got); !strings.Contains(plain, "default") || strings.Contains(plain, " default ") {
		t.Errorf("default 档文本应为无内边距的 %q: %q", "default", plain)
	}
	if p := pillSGR(t, got, "default"); p.reverse || p.hasBg {
		t.Errorf("default 档不该是药丸: %+v", p)
	}
}

// #108：保留原逐字节断言，以自定义令牌构造同样的输入。
func customChipTheme() theme.Theme {
	return theme.Eclipse().Overlay(theme.Theme{
		StatusLabelColor: "#5E5580", StatusValueColor: "#8F87B8",
		TurnLine:    theme.Eclipse().TurnLine,
		StatusChips: map[string]string{"model": "#6FE3FF", "mode": "#FF9CFF"},
	})
}

func customLabelTheme() theme.Theme {
	return theme.Theme{
		StatusSegments: []string{"host", "cwd", "git", "model", "ctx", "effort", "mode"},
		StatusSep:      " │ ", StatusGitGlyph: "⌁",
		StatusLabelColor: "#1D6B3B", StatusValueColor: "#2E9E57",
	}
}

const customChipNonTTYBaseline = "\x1b[38;2;94;85;128m\x1b[38;2;143;135;184mriver@host\x1b[m · \x1b[38;2;143;135;184m~/p\x1b[m · \x1b[38;2;94;85;128m⎇ \x1b[m\x1b[38;2;143;135;184mmain\x1b[m · \x1b[38;2;111;227;255mglm\x1b[m · \x1b[38;2;94;85;128mctx \x1b[m\x1b[38;2;143;135;184m0\x1b[m · \x1b[38;2;255;156;255mwork\x1b[m\x1b[m"

const customLabelNonTTYBaseline = "\x1b[38;2;29;107;59m\x1b[38;2;46;158;87mriver@host\x1b[m │ \x1b[38;2;46;158;87m~/p\x1b[m │ \x1b[38;2;29;107;59m⌁ \x1b[m\x1b[38;2;46;158;87mmain\x1b[m │ \x1b[38;2;46;158;87mglm\x1b[m │ \x1b[38;2;29;107;59mctx \x1b[m\x1b[38;2;46;158;87m0\x1b[m │ \x1b[38;2;46;158;87mwork\x1b[m\x1b[m"

type pillInfo struct {
	sgr            string
	txt            string // 这一段 SGR 覆盖的文本(已去色)
	reverse, hasBg bool
}

// pillSGR 找到覆盖 text 的那一段 SGR 文本(空白与文字必须同段),解析其参数。
func pillSGR(t *testing.T, line, text string) pillInfo {
	t.Helper()
	i := strings.Index(ansi.Strip(line), text)
	if i < 0 {
		t.Fatalf("行内找不到 %q: %q", text, line)
	}
	off := 0
	for _, part := range strings.Split(line, "\x1b[") {
		if part == "" {
			continue
		}
		params, txt, _ := strings.Cut(part, "m")
		if off <= i && i+len(text) <= off+len(txt) {
			p := decodeSGR(params)
			p.txt = txt
			return p
		}
		off += len(txt)
	}
	t.Fatalf("%q 跨 SGR 段: %q", text, line)
	return pillInfo{}
}

// decodeSGR 解析一段 SGR 参数,报告是否含反色属性 7 与背景序列 48;;跳过
// 38/48;2;r;g;b 与 38/48;5;n 的颜色分量(子串匹配会被分量里的 7 误判)。
func decodeSGR(sgr string) pillInfo {
	parts := strings.Split(sgr, ";")
	p := pillInfo{sgr: sgr}
	for k := 0; k < len(parts); k++ { // 循环体内按颜色参数个数跳步,不用 range
		switch parts[k] {
		case "7":
			p.reverse = true
		case "48":
			p.hasBg = true
			k += colorArgs(parts, k)
		case "38":
			k += colorArgs(parts, k)
		}
	}
	return p
}

// colorArgs 返回 38/48 之后的参数个数:真彩(2;r;g;b)4 个、256 色(5;n)2 个——
// 颜色索引或分量里的 7 不能当成反色属性;模式字节缺席时只跳 1 个。
func colorArgs(parts []string, k int) int {
	if k+1 >= len(parts) {
		return 0
	}
	switch parts[k+1] {
	case "2":
		return 4
	case "5":
		return 2
	}
	return 1
}

// decodeSGR 表驱动:反色(7)与背景(48;)必须解析参数判断,颜色索引/分量里的 7 不算。
func TestDecodeSGR(t *testing.T) {
	for _, c := range []struct {
		sgr            string
		reverse, hasBg bool
	}{
		{"38;5;7", false, false},
		{"48;5;7", false, true},
		{"38;2;7;0;0", false, false},
		{"38;2;255;7;255", false, false},
		{"7;38;2;255;156;255", true, false},
		{"7;48;5;7", true, true},
		{"", false, false},
	} {
		if p := decodeSGR(c.sgr); p.reverse != c.reverse || p.hasBg != c.hasBg {
			t.Errorf("decodeSGR(%q) = reverse %v hasBg %v, want reverse %v hasBg %v",
				c.sgr, p.reverse, p.hasBg, c.reverse, c.hasBg)
		}
	}
}

// 轮次上限有 / 无(#25):状态行与徽章纯文本都只此一个 turn 口径。
func TestUnlimitedTurnRendering(t *testing.T) {
	th := theme.Plain()
	th.StatusSegments = []string{"turn"}
	for _, tc := range []struct {
		max  int
		want string
	}{{0, "turn 21"}, {30, "turn 21/30"}} {
		s := State{Turn: 21, MaxTurns: tc.max}
		if got := ansi.Strip(Render(Config{Theme: th}, s, 0)[0]); got != tc.want {
			t.Errorf("status max=%d: got %q, want %q", tc.max, got, tc.want)
		}
		if got := rawSeg("turn", s, 0); got != tc.want {
			t.Errorf("chip max=%d: got %q, want %q", tc.max, got, tc.want)
		}
	}
}

// ctx 矩形进度条(用户 2026-11-23):10 格,分段色 0–40% 绿 / 41–60% 黄 / 61–100% 红;
// 非 TTY 纯文本无 SGR(字节契约),TTY 且主题有色才上色。
func TestCtxBarShapeAndColor(t *testing.T) {
	if got := ctxBars(0); got != "░░░░░░░░░░" {
		t.Fatalf("0%% 应全空, got %q", got)
	}
	if got := ctxBars(100); got != "██████████" {
		t.Fatalf("100%% 应全满, got %q", got)
	}
	if got := ctxBars(42); got != "█████░░░░░" {
		t.Fatalf("42%% 应 5 格(向上取整), got %q", got)
	}
	for pct, want := range map[int]int{0: 0, 40: 0, 41: 1, 60: 1, 61: 2, 100: 2} {
		c := ctxBarColor(pct, theme.Theme{Colors: theme.Colors{Ok: "ok", Warn: "warn", Err: "err"}})
		if c != []string{"ok", "warn", "err"}[want] {
			t.Fatalf("%d%% 应为段 %d, got %q", pct, want, c)
		}
	}

	if got := ctxBarStyled(70, theme.Plain(), false); got != ctxBars(70) {
		t.Fatalf("非 TTY 应为纯文本, got %q", got)
	}
	if got := ctxBarStyled(70, theme.Theme{Colors: theme.Colors{Err: "9"}}, true); got == ctxBars(70) || !strings.Contains(got, "\x1b[") {
		t.Fatalf("TTY 且有色应带 SGR, got %q", got)
	}
	if ansi.Strip(ctxBarStyled(70, theme.Theme{Colors: theme.Colors{Err: "9"}}, true)) != ctxBars(70) {
		t.Fatalf("上色不应改文本, got %q", ctxBarStyled(70, theme.Theme{Colors: theme.Colors{Err: "9"}}, true))
	}
	if got := ctxBarStyled(70, theme.Plain(), true); got != ctxBars(70) {
		t.Fatalf("主题无色应退回纯文本, got %q", got)
	}
}

// 回归(#39):百分比只用最近一轮 prompt(CtxUsed)/窗口,超过窗口夹到 100%
// (期望值随迁自 cmd/minicode/ctx_test.go 对 ctxPercent 的断言)。
func TestCtxPercent(t *testing.T) {
	if got := ctxPercent(State{CtxWindow: 100000, CtxUsed: 20000}); got != 20 {
		t.Fatalf("ctx 百分比应为 20%%, got %d%%", got)
	}
	if got := ctxPercent(State{CtxWindow: 1000, CtxUsed: 1500}); got != 100 {
		t.Fatalf("应夹到 100%%, got %d%%", got)
	}
	if got := ctxPercent(State{CtxWindow: 0, CtxUsed: 1500}); got != 0 {
		t.Fatalf("窗口未知应为 0(调用方走 k 记法), got %d%%", got)
	}
}

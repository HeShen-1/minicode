package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
)

// 状态行五项(#24):model | profile | 权限档位 | 会话累计 in/out tokens | turn n/N。
// 渲染是纯函数:state → string;测试用 ansi.Strip 剥掉 lipgloss 样式后比对纯文本。
func TestRenderStatusLineContent(t *testing.T) {
	st := statusState{
		Model:     "glm-5.3-flash",
		Profile:   "default",
		Mode:      permission.ModeWork,
		TokensIn:  120,
		TokensOut: 45,
		CtxUsed:   120, // #39:ctx 只看最近一轮 prompt
		Turn:      3,
		MaxTurns:  20,
	}
	plain := ansi.Strip(renderStatusLine(st))
	want := "glm-5.3-flash | ctx 120"
	if plain != want {
		t.Fatalf("状态行五项:\n got %q\nwant %q", plain, want)
	}
}

// 启动时(零状态)也要有一行:turn 0/20,tokens 为 0。
func TestRenderStatusLineAtStartup(t *testing.T) {
	st := statusState{Model: "glm-5.3-flash", Profile: "default",
		Mode: permission.ModeDefault, MaxTurns: 20}
	plain := ansi.Strip(renderStatusLine(st))
	if !strings.Contains(plain, "ctx 0") && strings.HasSuffix(plain, "turn 0/20") {
		t.Fatalf("启动态状态行: got %q", plain)
	}
	if plain != "glm-5.3-flash | ctx 0" {
		t.Fatalf("启动态完整行: got %q", plain)
	}
}

// turn 口径统一(#25):同一回合,回合日志 [turn n/20] 与状态行必须显示同一个
// 数字、同一语义。token 保持会话累计(input+output 口径);turn 不再会话累计,
// 只保留当前/上一问的 loop 轮次 —— 恰好一个 turn 数字,口径唯一。
func TestFoldRunUnifiesTurnSemantics(t *testing.T) {
	st := statusState{Model: "m", Profile: "p", Mode: permission.ModeDefault, MaxTurns: 20}
	foldRun(&st, agent.RunResult{Turns: 3, TokensIn: 100, TokensOut: 40})
	foldRun(&st, agent.RunResult{Turns: 2, TokensIn: 50, TokensOut: 30,
		LastUsage: llm.Usage{Input: 50, Output: 30}}) // 最近一轮 prompt = 50
	plain := ansi.Strip(renderStatusLine(st))
	if !strings.Contains(plain, "ctx 50") && strings.HasSuffix(plain, "turn 2/20") {
		t.Fatalf("token 会话累计、turn 取当前/上一问的 loop 轮次:\n got %q", plain)
	}
	if strings.Contains(plain, "turn 5/") {
		t.Fatalf("turn 不得会话累计(那是第二套口径): %q", plain)
	}
}

// /new 归零(#25):新会话开始时 turn 与 token 一起回到 0,状态行立即体现。
func TestFoldRunResetOnNewSession(t *testing.T) {
	st := statusState{Model: "m", Profile: "p", Mode: permission.ModeDefault, MaxTurns: 20}
	foldRun(&st, agent.RunResult{Turns: 7, TokensIn: 500, TokensOut: 200})
	resetSessionCounters(&st)
	plain := ansi.Strip(renderStatusLine(st))
	if !strings.Contains(plain, "ctx 0") && strings.HasSuffix(plain, "turn 0/20") {
		t.Fatalf("/new 后状态行必须归零: %q", plain)
	}
}

// lipgloss 暗色/暗淡样式:渲染输出必须携带 faint SGR(\x1b[2m);
// 打印时经 colorprofile.Writer 自动降级(非 TTY 无码),渲染层恒有样式。
func TestRenderStatusLineStyledDim(t *testing.T) {
	st := statusState{Model: "m", Profile: "p", Mode: permission.ModeYolo, MaxTurns: 20}
	if !strings.Contains(renderStatusLine(st), "\x1b[2m") {
		t.Fatal("状态行必须带暗淡样式(ANSI faint)")
	}
}

// v2 状态行:git 字形与 mode 药丸只对非 plain 主题生效,plain 原样。
func TestStatusLineV2Tokens(t *testing.T) {
	st := statusState{
		Model: "glm", Profile: "default", Mode: permission.ModeWork, MaxTurns: 20,
		GitBranch: "main", User: "river", Host: "host", Cwd: "~/p",
	}
	withTheme(t, theme.Plain())
	if got := ansi.Strip(renderStatusLine(st)); !strings.Contains(got, "git main") {
		t.Fatalf("plain 的 git 段必须保留文字标签: %q", got)
	}

	withTheme(t, theme.Phosphor())
	oldTTY := statusTTY
	statusTTY = true
	defer func() { statusTTY = oldTTY }()
	got := renderStatusLine(st)
	stripped := ansi.Strip(got)
	if !strings.Contains(stripped, "⌁ main") || strings.Contains(stripped, "git main") {
		t.Fatalf("phosphor 的 git 字形应替掉文字标签: %q", stripped)
	}
	if p := pillSGR(t, got, " work "); !p.reverse || p.hasBg {
		t.Fatalf("mode 药丸默认应为反色药丸、无底色: %+v in %q", p, got)
	}
}

// 徽章画法(#77):默认反色药丸、设 chip_bg 为实心底、非 TTY 不加内边距/反色。
func TestStatusLineChipReverse(t *testing.T) {
	st := statusState{
		Model: "glm", Profile: "default", Mode: permission.ModeWork, MaxTurns: 20,
		GitBranch: "main", User: "river", Host: "host", Cwd: "~/p", Turn: 3, TokensIn: 1200, TokensOut: 300,
	}
	oldTTY, oldHdr := statusTTY, identityInHeader
	defer func() { statusTTY, identityInHeader = oldTTY, oldHdr }()
	statusTTY, identityInHeader = true, false // 固定布局顶栏会吞掉 model 段,这里要它出场

	// spectrum 默认:model 徽章是反色药丸;档位药丸按档位着色(#79:work = Ok 绿,
	// 不再被 StatusChips["mode"] 的固定粉抢先),同样是反色药丸(无 48;)。
	sp := theme.Spectrum()
	sp.StatusSegments = []string{"model", "mode"}
	withTheme(t, sp)
	got := renderStatusLine(st)
	for text, fg := range map[string]string{" glm ": "38;2;111;227;255", " work ": "38;2;189;252;119"} {
		p := pillSGR(t, got, text)
		if !p.reverse || p.hasBg || !strings.Contains(p.sgr, fg) {
			t.Errorf("spectrum 默认徽章 %q 应为反色药丸(段色 %s): %+v", text, fg, p)
		}
	}

	// 设 chip_bg:出 48;2; 且值 = 段色 15% 混 chip_bg 85%,无反色。
	solid := sp.Overlay(theme.Theme{Name: "solid", ChipBg: "#1E1E2E"})
	withTheme(t, solid)
	got = renderStatusLine(st)
	for text, bg := range map[string]string{" glm ": "48;2;41;59;77", " work ": "48;2;53;62;56"} {
		p := pillSGR(t, got, text)
		if p.reverse || !p.hasBg || !strings.Contains(p.sgr, bg) {
			t.Errorf("chip_bg 实心底徽章 %q: %+v, want %s", text, p, bg)
		}
	}

	// 非 TTY:不加内边距、不加反色、不新增底色,逐字节等于基线。
	statusTTY = false
	for _, c := range []struct {
		name string
		th   theme.Theme
		want string
	}{
		{"spectrum", theme.Spectrum(), spectrumNonTTYBaseline},
		{"phosphor", theme.Phosphor(), phosphorNonTTYBaseline},
	} {
		withTheme(t, c.th)
		if got := renderStatusLine(st); got != c.want {
			t.Errorf("%s 非 TTY 基线逐字节不一致:\n got %q\nwant %q", c.name, got, c.want)
		}
	}

	// 非 TTY + chip_bg 非空:只有 ChipStyle 生效——出底色、无反色,段文本不加内边距。
	withTheme(t, theme.Spectrum().Overlay(theme.Theme{Name: "solid", ChipBg: "#1E1E2E"}))
	got = renderStatusLine(st)
	for text, bg := range map[string]string{"glm": "48;2;41;59;77", "work": "48;2;63;48;77"} {
		p := pillSGR(t, got, text)
		if p.reverse || !p.hasBg || !strings.Contains(p.sgr, bg) || p.txt != text {
			t.Errorf("非 TTY 实心底徽章 %q 应无内边距、无反色: %+v, want %s", text, p, bg)
		}
	}
}

// #79:spectrum 档位药丸按档位着色(work=Ok plan=Warn yolo=Err),default 不画药丸。
func TestStatusLineSpectrumModePillByMode(t *testing.T) {
	oldTTY, oldHdr := statusTTY, identityInHeader
	defer func() { statusTTY, identityInHeader = oldTTY, oldHdr }()
	statusTTY, identityInHeader = true, false
	sp := theme.Spectrum()
	sp.StatusSegments = []string{"mode"}
	withTheme(t, sp)
	st := statusState{Mode: permission.ModeWork}
	for mode, fg := range map[permission.Mode]string{
		permission.ModeWork: "38;2;189;252;119",
		permission.ModePlan: "38;2;255;200;136",
		permission.ModeYolo: "38;2;255;140;172",
	} {
		st.Mode = mode
		p := pillSGR(t, renderStatusLine(st), " "+string(mode)+" ")
		if !p.reverse || p.hasBg || p.txt != " "+string(mode)+" " || !strings.Contains(p.sgr, fg) {
			t.Errorf("%s 档应为 %s 反色药丸: %+v", mode, fg, p)
		}
	}

	// default 档:不出药丸,走原文本分支(无内边距、无反色)。
	st.Mode = permission.ModeDefault
	got := renderStatusLine(st)
	if plain := ansi.Strip(got); !strings.Contains(plain, "default") || strings.Contains(plain, " default ") {
		t.Errorf("default 档文本应为无内边距的 %q: %q", "default", plain)
	}
	if p := pillSGR(t, got, "default"); p.reverse || p.hasBg {
		t.Errorf("default 档不该是药丸: %+v", p)
	}
}

// 非 TTY(statusTTY=false)逐字节基线:改前 spectrum 的 model 徽章带写死的深紫底,
// 按 #76「非 TTY 只在 chip_bg 非空时带底色」该底色随之去掉(其余字节不动);
// phosphor 不设 StatusChips,与改前完全一致。
const spectrumNonTTYBaseline = "\x1b[38;2;94;85;128m\x1b[38;2;143;135;184mriver@host\x1b[m · \x1b[38;2;143;135;184m~/p\x1b[m · \x1b[38;2;94;85;128m⎇ \x1b[m\x1b[38;2;143;135;184mmain\x1b[m · \x1b[38;2;111;227;255mglm\x1b[m · \x1b[38;2;94;85;128mctx \x1b[m\x1b[38;2;143;135;184m0\x1b[m · \x1b[38;2;255;156;255mwork\x1b[m\x1b[m"

const phosphorNonTTYBaseline = "\x1b[38;2;29;107;59m\x1b[38;2;46;158;87mriver@host\x1b[m │ \x1b[38;2;46;158;87m~/p\x1b[m │ \x1b[38;2;29;107;59m⌁ \x1b[m\x1b[38;2;46;158;87mmain\x1b[m │ \x1b[38;2;46;158;87mglm\x1b[m │ \x1b[38;2;29;107;59mctx \x1b[m\x1b[38;2;46;158;87m0\x1b[m │ \x1b[38;2;46;158;87mwork\x1b[m\x1b[m"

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

func TestUnlimitedTurnRendering(t *testing.T) {
	th := theme.Plain()
	th.StatusSegments = []string{"turn"}
	withTheme(t, th)
	for _, tc := range []struct {
		max  int
		want string
	}{{0, "turn 21"}, {30, "turn 21/30"}} {
		s := statusState{Turn: 21, MaxTurns: tc.max}
		if got := ansi.Strip(renderStatusLine(s)); got != tc.want {
			t.Errorf("status max=%d: got %q, want %q", tc.max, got, tc.want)
		}
		if got := rawSeg("turn", s); got != tc.want {
			t.Errorf("chip max=%d: got %q, want %q", tc.max, got, tc.want)
		}
		if got := statusTabLines(theme.BannerInfo{}, s, "plain"); !anyContains(got, "turn  "+turnValue(s.Turn, s.MaxTurns)) {
			t.Errorf("viewer max=%d: got %v, want %q", tc.max, got, tc.want)
		}
	}
	// 撞到显式配置的上限:答复下方由 harness 点名,不指望模型自述
	if got, want := turnLimitNote(30), "(已达 30 轮上限,以上为收尾总结,可继续提问)"; got != want {
		t.Errorf("turn-limit note: got %q, want %q", got, want)
	}
}

// ctx 矩形进度条(用户 2026-11-23):10 格,分段色 0–40 绿 / 41–60 黄 / 61–100 红;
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

	oldTTY, oldTh := statusTTY, statusTheme
	statusTTY, statusTheme = false, theme.Plain()
	defer func() { statusTTY, statusTheme = oldTTY, oldTh }()
	if got := ctxBarStyled(70); got != ctxBars(70) {
		t.Fatalf("非 TTY 应为纯文本, got %q", got)
	}
	statusTTY = true
	statusTheme = theme.Theme{Colors: theme.Colors{Err: "9"}}
	if got := ctxBarStyled(70); got == ctxBars(70) || !strings.Contains(got, "\x1b[") {
		t.Fatalf("TTY 且有色应带 SGR, got %q", got)
	}
	if ansi.Strip(ctxBarStyled(70)) != ctxBars(70) {
		t.Fatalf("上色不应改文本, got %q", ctxBarStyled(70))
	}
	statusTheme = theme.Plain() // plain 无分段色 → 不上色
	if got := ctxBarStyled(70); got != ctxBars(70) {
		t.Fatalf("主题无色应退回纯文本, got %q", got)
	}
}

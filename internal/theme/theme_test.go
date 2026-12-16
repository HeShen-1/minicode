package theme

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// plain 是兼容契约:全部渲染 = 主题系统引入前的历史字符串,不带任何 SGR。
// 评测与管道口径系于此。
func TestPlainRendersHistoricalOutputByteForByte(t *testing.T) {
	p := Plain()
	if got := p.RenderPrompt(); got != "> " {
		t.Fatalf("prompt: got %q", got)
	}
	if got := p.RenderAnswer(); got != "agent> " {
		t.Fatalf("answer: got %q", got)
	}
	if got := p.RenderExit(); got != "再见!" {
		t.Fatalf("exit: got %q", got)
	}
	if got := p.RenderThinking(); got != "\x1b[2m  (thinking…)\x1b[m" {
		t.Fatalf("thinking 必须是 SGR2 faint(lipgloss v2 的 \\x1b[m 复位,历史行为), got %q", got)
	}
	// v2 的 isErr/duration 只喂可选占位符;plain 模板没有它们,字节仍与历史一致。
	if got := p.RenderToolLine("grep", map[string]any{"pattern": "func "}, `x"y`, false, 200*time.Millisecond); got != `  [tool] grep(map[pattern:func ]) → "x\"y"` {
		t.Fatalf("tool line: got %q", got)
	}
	if got := p.RenderTurnLine(2, 20, 100, 5); got != "  [turn 2/20] in=100 out=5" {
		t.Fatalf("turn line: got %q", got)
	}
	lines := p.BannerLines(BannerInfo{Provider: "default", Model: "glm-5.3-flash", Profile: "default", Mode: "default", Dir: "/tmp/p"})
	want := "minicode 已启动 (provider=default, model=glm-5.3-flash, profile=default, mode=default, 目录=/tmp/p)。输入问题,Ctrl-C 或 exit 退出。"
	if len(lines) != 1 || lines[0] != want {
		t.Fatalf("banner: got %q", lines)
	}
}

// 非 plain 的思考行要有品牌字形与可读文案;plain 的 SGR2 历史形态由上一个
// 测试锁死,这里只校验富主题分叉。
func TestRenderThinkingBrandedForRichThemes(t *testing.T) {
	got := ansi.Strip(Eclipse().RenderThinking())
	if !strings.Contains(got, "思考中…") || strings.Contains(got, "(thinking…)") {
		t.Fatalf("eclipse 思考行应品牌化, got %q", got)
	}
}

// 纸白回合脚注是「细线 + 次行」,不是字面量 \n;模板里的转义必须是真换行。
func TestCustomTurnLineIsTwoRows(t *testing.T) {
	got := ansi.Strip(Eclipse().Overlay(Theme{TurnLine: "  ─ {turn}/{max}\n  ¹ in {in} · out {out}"}).RenderTurnLine(1, 20, 1244, 356))
	if strings.Contains(got, `\n`) || !strings.Contains(got, "\n  ¹ in 1244 · out 356") {
		t.Fatalf("自定义回合行应为两行脚注, got %q", got)
	}
}

// 内置主题必须全部通过校验(构造即正确)。
func TestBuiltinsValidate(t *testing.T) {
	if got := BuiltinNames(); !slices.Equal(got, []string{"daylight", "eclipse", "plain"}) {
		t.Fatalf("内置清单为 %v", got)
	}
	for _, name := range []string{"phosphor", "paperwhite", "spectrum"} {
		if _, ok := Builtin(name); ok {
			t.Errorf("旧主题 %q 仍然可用", name)
		}
	}
	for _, n := range BuiltinNames() {
		th, ok := Builtin(n)
		if !ok {
			t.Fatalf("Builtin(%q) 不存在", n)
		}
		if err := th.Validate(); err != nil {
			t.Errorf("内置主题 %s 校验失败: %v", n, err)
		}
		if th.Name != n {
			t.Errorf("主题名不一致: %s vs %s", th.Name, n)
		}
	}
}

// Overlay:非零字段覆盖,零字段继承基座;显式标签色会关掉 faint 兼容位。
func TestOverlayOverridesOnlySetFields(t *testing.T) {
	base := Eclipse()
	got := base.Overlay(Theme{Name: "mine", Prompt: "» ", Colors: Colors{Accent: "#FF0000"}})
	if got.Prompt != "» " {
		t.Fatalf("覆盖 prompt: got %q", got.Prompt)
	}
	if got.Colors.Accent != "#FF0000" {
		t.Fatalf("覆盖 accent: got %q", got.Colors.Accent)
	}
	if got.Colors.Fg != base.Colors.Fg || got.ToolLine != base.ToolLine || got.Banner != base.Banner {
		t.Fatal("未写字段必须继承基座")
	}
	if got.Name != "mine" {
		t.Fatalf("名字取覆盖值: got %q", got.Name)
	}
}

// Validate 把用户配置的典型错误点名报错。
func TestValidateNamesTheBadToken(t *testing.T) {
	cases := []struct {
		name string
		th   Theme
		want string
	}{
		{"bad color", Plain().Overlay(Theme{Colors: Colors{Fg: "#12"}}), "colors.fg"},
		{"named color ok 覆盖反例", Plain().Overlay(Theme{Colors: Colors{Fg: "chartreuse"}}), "colors.fg"},
		{"bad banner", Plain().Overlay(Theme{Banner: "neon"}), "banner"},
		{"missing placeholder", Plain().Overlay(Theme{ToolLine: "  {name}() → x"}), "tool_line"},
		{"bad segment", Plain().Overlay(Theme{StatusSegments: []string{"model", "bogus"}}), "status_segments"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.th.Validate()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("必须点名 %s, got %v", c.want, err)
			}
		})
	}
	if err := (Plain().Overlay(Theme{Colors: Colors{Fg: "240"}})).Validate(); err != nil {
		t.Fatalf("256 色索引合法: %v", err)
	}
	if err := (Plain().Overlay(Theme{Colors: Colors{Fg: "magenta"}})).Validate(); err != nil {
		t.Fatalf("ANSI 色名合法: %v", err)
	}
}

// Gradient:合法色标逐 rune 上色;非法/不足时降级为 Accent 纯色,绝不崩。
func TestGradientColorsEveryRuneAndDegrades(t *testing.T) {
	sp := Eclipse()
	g := sp.Gradient("minicode")
	if !strings.Contains(g, "\x1b[38;2;") {
		t.Fatalf("wordmark 必须逐 rune 24-bit 上色, got %q", g)
	}
	if stripped := ansi.Strip(g); stripped != "minicode" {
		t.Fatalf("剥色后文本本体不得丢, got %q", stripped)
	}
	broken := sp.Overlay(Theme{BannerGradient: []string{"#6B50FF", "oops"}})
	fb := broken.Gradient("minicode")
	if want := styleOf(sp.Colors.Accent).Render("minicode"); fb != want {
		t.Fatalf("非法色标必须整体降级为 Accent 单色(整词一个序列), got %q want %q", fb, want)
	}
}

// #108：交互默认主题的字形、色板和字标渐变由规格锁定。
func TestEclipseSignature(t *testing.T) {
	th := Eclipse()
	if th.Light || th.Banner != "card" || th.Prompt != "❯ " || th.PromptGlyph != "❯ " || th.Answer != "" {
		t.Fatalf("eclipse 欢迎卡和提示符: %+v", th)
	}
	want := Colors{
		Fg: "#E2EAF4", Dim: "#8A99AE", Faint: "#526278", Accent: "#FFD166",
		Ok: "#7CE0C3", Warn: "#F5A631", Err: "#F26B7A",
	}
	if th.Colors != want {
		t.Errorf("色板 = %+v, want %+v", th.Colors, want)
	}
	if !slices.Equal(th.BannerGradient, []string{"#F5F9FF", "#C4D3E6", "#FFD166"}) {
		t.Errorf("字标渐变 = %v", th.BannerGradient)
	}
}

// card 进 banner 合法值枚举(#93):覆盖层上可用;字标仍可选。
func TestBannerCardAccepted(t *testing.T) {
	for _, base := range []Theme{Plain(), Eclipse()} {
		if err := base.Overlay(Theme{Banner: "card"}).Validate(); err != nil {
			t.Fatalf("%s + banner=card 必须合法: %v", base.Name, err)
		}
		if err := base.Overlay(Theme{Banner: "wordmark"}).Validate(); err != nil {
			t.Fatalf("%s + banner=wordmark 必须合法: %v", base.Name, err)
		}
	}
}

// boot 横幅:5 行点阵字模每行等宽(尾部空格补齐)——字模常量不许歪。
func TestBlockBannerRowsAligned(t *testing.T) {
	width := len([]rune(blockBanner[0]))
	if width == 0 {
		t.Fatal("字模为空")
	}
	for i, row := range blockBanner {
		if got := len([]rune(row)); got != width {
			t.Fatalf("字模第 %d 行宽 %d, want %d", i, got, width)
		}
	}
}

// line 横幅的双形态(#31):管道 = 历史一行(评测口径逐字节);TTY = 吉祥物三行。
func TestLineBannerMascotOnlyOnTTY(t *testing.T) {
	p := Plain()
	info := BannerInfo{Version: "9.9.9", Provider: "default", Model: "glm-5.3-flash",
		Profile: "default", Mode: "default", Dir: "/tmp/p"}
	pipe := p.BannerLines(info)
	if len(pipe) != 1 || !strings.HasPrefix(pipe[0], "minicode 已启动 (provider=") {
		t.Fatalf("管道必须历史一行, got %q", pipe)
	}
	info.IsTTY = true
	tty := p.BannerLines(info)
	if len(tty) != 5 { // 点阵字标五行(#33 反馈:无主题标识改成 minicode)
		t.Fatalf("TTY 点阵五行, got %q", tty)
	}
	if !strings.Contains(tty[4], "v9.9.9") {
		t.Fatalf("末行右侧带版本, got %q", tty)
	}
	_ = tty // 字标带渐变 SGR(#33:全主题统一霓虹款);管道口径仍无 SGR
}

// 非 plain 主题把 "map[command:…] → \"[exit 0]\\n…\"" 压成可读的 bash/命令/exit 0。
func TestPrettyToolLine(t *testing.T) {
	sp := Eclipse()
	line := ansi.Strip(sp.RenderToolLine("run_command",
		map[string]any{"command": "git log --oneline"}, "[exit 0]\ncommit abc", false, 14*time.Millisecond))
	if !strings.Contains(line, "bash") || !strings.Contains(line, "git log --oneline") ||
		!strings.Contains(line, "exit 0") {
		t.Fatalf("命令行应可读: %q", line)
	}
	if strings.Contains(line, "map[") || strings.Contains(line, "[exit 0]") || strings.Contains(line, "\\n") {
		t.Fatalf("命令行不该残留 map 与转义: %q", line)
	}
	// #65 组合:主题层只做通用可读化;真实输出短预览由 TTY 的 toolView 在渲染
	// 边界拼装,显式主题的管道输出仍保持原来的「exit 0」口径。
	if strings.Contains(line, "commit abc") {
		t.Fatalf("主题层不该把工具输出拼进预览: %q", line)
	}
	empty := ansi.Strip(sp.RenderToolLine("run_command", map[string]any{"command": "true"}, "[exit 0]\n", false, time.Millisecond))
	if !strings.Contains(empty, "exit 0") || strings.Contains(empty, "· ·") {
		t.Fatalf("空输出不应拼出悬空预览: %q", empty)
	}
	// plain 仍走历史 map 格式(字节契约见 TestPlainRendersHistoricalOutputByteForByte)。
	if got := ansi.Strip(Plain().RenderToolLine("run_command", map[string]any{"command": "ls"}, "[exit 0]", false, time.Millisecond)); !strings.Contains(got, "map[command:ls]") {
		t.Fatalf("plain 工具行格式被改: %q", got)
	}
}

// 没有耗时(duration <= 0,#85):{duration} 为空时模板尾部的分隔符必须一起收掉。
// 流式改写的运行行(#48)不能以悬空分隔符结尾。
func TestToolLineZeroDurationDropsSeparator(t *testing.T) {
	in := map[string]any{"command": "cat a.go"}
	cases := []struct {
		name  string
		th    Theme
		want  string // 去色后的整行
		glyph string // 运行字形:没有耗时仍是运行态
		tail  string // 原始行尾
	}{
		{"plain", Plain(), `  [tool] run_command(map[command:cat a.go]) → "see b.go"`, "", `"see b.go"`},
		{"eclipse", Eclipse(), "  ◐ bash(cat a.go) → see b.go", "◐", "see b.go\x1b[m"},
	}
	for _, c := range cases {
		raw := c.th.RenderToolLine("run_command", in, "see b.go", false, 0)
		if got := ansi.Strip(raw); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
		// 原始行以 preview 的样式复位收尾:没有多出来的 SGR 对与分隔符。
		if !strings.HasSuffix(raw, c.tail) {
			t.Errorf("%s: 行尾应为 %q, got %q", c.name, c.tail, raw)
		}
		if c.glyph != "" && !strings.Contains(ansi.Strip(raw), c.glyph) {
			t.Errorf("%s: 没有耗时应保留运行字形 %q, got %q", c.name, c.glyph, raw)
		}
	}
	// 1ns 是宿主 toolView.FinishBackground 在耗时 <= 0 时用的下限(#86):必须仍渲染出耗时与完成字形。
	sp := Eclipse()
	if got := ansi.Strip(sp.RenderToolLine("run_command", in, "see b.go", false, time.Nanosecond)); !strings.HasSuffix(got, "see b.go · <1ms") || !strings.Contains(got, sp.ToolGlyphOk) {
		t.Errorf("duration=1ns 应渲染 <1ms 与完成字形, got %q", got)
	}
}

// v2 工具行:状态字形与耗时只对含占位符的主题生效(plain 契约见上)。
func TestToolLineStatusAndDuration(t *testing.T) {
	sp := Eclipse()
	ok := sp.RenderToolLine("grep", map[string]any{}, "12 files", false, 200*time.Millisecond)
	if stripped := ansi.Strip(ok); !strings.Contains(stripped, sp.ToolGlyphOk) || !strings.Contains(stripped, "200ms") {
		t.Fatalf("成功态应有 %q 与 200ms, got %q", sp.ToolGlyphOk, stripped)
	}
	errLine := sp.RenderToolLine("read_file", map[string]any{}, "not found", true, 12*time.Millisecond)
	if stripped := ansi.Strip(errLine); !strings.Contains(stripped, sp.ToolGlyphErr) {
		t.Fatalf("失败态应有 %q, got %q", sp.ToolGlyphErr, stripped)
	}
	run := sp.RenderToolLine("bash", map[string]any{}, "", false, 0)
	if stripped := ansi.Strip(run); !strings.Contains(stripped, sp.ToolGlyphRun) {
		t.Fatalf("duration=0 应为运行态 %q, got %q", sp.ToolGlyphRun, stripped)
	}
	// 成功走 Ok 色(#7CE0C3)、失败走 Err 色(#F26B7A),24bit SGR 值不同。
	if !strings.Contains(ok, "124;224;195") || !strings.Contains(errLine, "242;107;122") {
		t.Fatalf("状态灯着色错误: ok=%q err=%q", ok, errLine)
	}
}

// {status}/{duration} 是可选占位符:只有 {status} 缺字形才报错;新令牌色非法也点名。
func TestToolLineV2Validation(t *testing.T) {
	bad := Plain().Overlay(Theme{ToolLine: "  {name} {input} {preview} {status}"})
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "tool_glyph_ok") {
		t.Fatalf("含 {status} 缺字形必须点名, got %v", err)
	}
	badColor := Plain().Overlay(Theme{ToolDurationColor: "#zzz"})
	if err := badColor.Validate(); err == nil || !strings.Contains(err.Error(), "tool_duration_color") {
		t.Fatalf("非法耗时色必须点名, got %v", err)
	}
	// 只写必填三占位符的自定义模板仍合法(不强迫用 v2 占位符)。
	if err := (Plain().Overlay(Theme{ToolLine: "  {name} {input} {preview}"})).Validate(); err != nil {
		t.Fatalf("可选占位符不该强制: %v", err)
	}
}

func TestTurnLineWithoutLimit(t *testing.T) {
	for _, name := range BuiltinNames() {
		th, _ := Builtin(name)
		got := ansi.Strip(th.RenderTurnLine(21, 0, 100, 5))
		if !strings.Contains(got, "21") || strings.Contains(got, "21/0") {
			t.Errorf("%s unlimited turn: %q", name, got)
		}
	}
	th := Plain()
	th.TurnLine = "{turn} max={max} in={in} out={out}"
	if got := th.RenderTurnLine(21, 0, 100, 5); got != "21 max=∞ in=100 out=5" {
		t.Fatalf("custom unlimited turn: %q", got)
	}
}

// 光标令牌(alt-screen 自画光标):解析与校验。非法值点名,不静默吞。
func TestCursorToken(t *testing.T) {
	for _, c := range []struct{ tok, g, col string }{
		{"", "", ""}, {"█", "█", ""}, {"▮ #FF60FF", "▮", "#FF60FF"}, {"▎ red", "▎", "red"}, {"  ", "", ""},
	} {
		g, col, err := ParseCursor(c.tok)
		if err != nil || g != c.g || col != c.col {
			t.Errorf("ParseCursor(%q) = %q,%q,%v; want %q,%q", c.tok, g, col, err, c.g, c.col)
		}
	}
	for _, bad := range []string{"█ #zzz", "█ red extra", "#FF0000", "██", "a█"} {
		th := Eclipse()
		th.Cursor = bad
		if err := th.Validate(); err == nil || !strings.Contains(err.Error(), "cursor") {
			t.Errorf("cursor %q 应被点名拒绝, got %v", bad, err)
		}
	}
	if err := (Theme{Name: "x", Banner: "off", InputFrame: "none", ToolLine: "{name}{input}{preview}", TurnLine: "{turn}{max}{in}{out}"}).Validate(); err != nil {
		t.Fatalf("空 cursor 合法: %v", err)
	}
}

// ChipStyle(#77):chip_bg 空 = 只留段色前景(反色由状态行出口按 TTY 决定);
// 非空 = 前景段色 + 背景「段色 15% 混 chip_bg 85%」,与写死底色时的公式一致。
func TestChipStyle(t *testing.T) {
	cases := []struct {
		name, fg, chipBg, wantSgr string
	}{
		{"empty chip_bg keeps fg only", "#FF0000", "", "38;2;255;0;0"},
		{"solid mix", "#FF0000", "#000000", "38;2;255;0;0;48;2;38;0;0"},
		{"solid mix 2", "#6FE3FF", "#1E1E2E", "38;2;111;227;255;48;2;41;59;77"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ChipStyle(c.fg, c.chipBg).Render("x")
			if !strings.HasPrefix(got, "\x1b["+c.wantSgr+"m") || !strings.HasSuffix(got, "x\x1b[m") {
				t.Fatalf("got %q, want SGR %q", got, c.wantSgr)
			}
		})
	}
}

// chip_bg 的 Overlay 继承与覆盖(#77):空继承基座,设值覆盖。
func TestOverlayChipBg(t *testing.T) {
	base := Eclipse().Overlay(Theme{ChipBg: "#1E1E2E"})
	if got := base.Overlay(Theme{Name: "kid"}).ChipBg; got != "#1E1E2E" {
		t.Fatalf("子主题未设 chip_bg 必须继承基座: got %q", got)
	}
	if got := base.Overlay(Theme{Name: "kid", ChipBg: "#000000"}).ChipBg; got != "#000000" {
		t.Fatalf("子主题设 chip_bg 必须覆盖: got %q", got)
	}
	for _, n := range BuiltinNames() { // 内置主题(四个)都不设 chip_bg = 默认反色药丸
		if th, _ := Builtin(n); th.ChipBg != "" {
			t.Fatalf("内置主题 %s 不设 chip_bg(默认反色药丸)", n)
		}
	}
}

// 非法 chip_bg 必须点名主题名 + 字段名(#77)。只认 hex:通用色表放行的 0-255 与
// 色名会让实心底静默退化成「无底色、无反色」,必须同样点名拒绝。
func TestValidateNamesBadChipBg(t *testing.T) {
	for _, bad := range []string{"nope", "1", "9", "255", "black", "default", "#12", "#GGHHII"} {
		th := Eclipse().Overlay(Theme{Name: "mine", ChipBg: bad})
		err := th.Validate()
		if err == nil || !strings.Contains(err.Error(), `"mine"`) || !strings.Contains(err.Error(), "chip_bg") {
			t.Errorf("非法 chip_bg %q 必须点名主题与字段, got %v", bad, err)
		}
	}
	for _, good := range []string{"", "#1E1E2E", "#123"} { // 空 = 反色药丸;3 位与 6 位 hex 都能混色
		if err := (Eclipse().Overlay(Theme{ChipBg: good})).Validate(); err != nil {
			t.Errorf("合法 chip_bg %q 应放行, got %v", good, err)
		}
	}
}

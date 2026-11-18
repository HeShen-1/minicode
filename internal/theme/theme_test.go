package theme

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// plain 是兼容契约:全部渲染 = 主题系统引入前的历史字符串,不带任何 SGR。
// 评测与管道口径系于此。
func TestPlainRendersHistoricalOutputByteForByte(t *testing.T) {
	p := Plain()
	if got := p.RenderPrompt(); got != "你> " {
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
	if got := p.RenderToolLine("grep", map[string]any{"pattern": "func "}, `x"y`); got != `  [tool] grep(map[pattern:func ]) → "x\"y"` {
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

// 内置主题必须全部通过校验(构造即正确)。
func TestBuiltinsValidate(t *testing.T) {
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
	base := Spectrum()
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
		{"bad segment", Plain().Overlay(Theme{StatusSegments: []string{"model", "ctx"}}), "status_segments"},
		{"wordmark 无渐变", Plain().Overlay(Theme{Banner: "wordmark"}), "banner_gradient"},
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
	sp := Spectrum()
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

// 三款个性主题的签名元素各就各位(防未来改动悄悄磨平个性)。
func TestThemeSignatures(t *testing.T) {
	if p := Phosphor(); p.Banner != "boot" || p.StatusSep != " │ " || !strings.Contains(p.ToolLine, "│ TOOL │") {
		t.Fatal("phosphor: boot 横幅 / │ 分隔 / TOOL 标签是签名")
	}
	if pw := Paperwhite(); !pw.Light || pw.Answer != "" || pw.Banner != "quiet" {
		t.Fatal("paperwhite: light / 空回答前缀 / quiet 横幅是签名")
	}
	if s := Spectrum(); s.Banner != "wordmark" || len(s.BannerGradient) < 2 || s.Prompt != "❯ " {
		t.Fatal("spectrum: wordmark 横幅 / 渐变色标 / ❯ 提示符是签名")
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
	info := BannerInfo{Version: "0.1.0", Provider: "default", Model: "glm-5.3-flash",
		Profile: "default", Mode: "default", Dir: "/tmp/p"}
	pipe := p.BannerLines(info)
	if len(pipe) != 1 || !strings.HasPrefix(pipe[0], "minicode 已启动 (provider=") {
		t.Fatalf("管道必须历史一行, got %q", pipe)
	}
	info.IsTTY = true
	tty := p.BannerLines(info)
	if len(tty) != 3 {
		t.Fatalf("TTY 吉祥物三行, got %q", tty)
	}
	if !strings.Contains(tty[1], "minicode v0.1.0") || !strings.Contains(tty[2], "glm-5.3-flash") {
		t.Fatalf("吉祥物右侧带版本与模型, got %q", tty)
	}
	for _, l := range tty {
		if strings.Contains(l, "\x1b[") {
			t.Fatalf("plain 吉祥物无 SGR(与管道同口径), got %q", l)
		}
	}
}

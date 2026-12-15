package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/theme"
)

// 欢迎卡的宿主分派(#93):card 主题 + TTY → 卡片;其它主题与非 TTY 交主题层,
// 字节不变。事实来自闭包捕获的目录 / 会话根 / 按键表,这里全部用临时目录。
func bannerFixture(t *testing.T, th theme.Theme) (base string, fn func(theme.BannerInfo) []string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home) // sessions.Dir() 落在临时 HOME:没有历史会话
	base = t.TempDir()
	t.Setenv("MINI_AGENT_DIR", base)
	withTheme(t, th)
	rec := sessions.New(sessions.Dir())
	t.Cleanup(rec.Close)
	src := &lineSource{} // Width() 非 TTY 兜底 80
	fn = newBannerFn(base, rec, nil, config.UISpec{ShowKeyHints: true}, src)
	return base, fn
}

var ttyInfo = theme.BannerInfo{Version: "0.2.0", Provider: "p", Model: "m", Profile: "default",
	Mode: "work", Dir: "/tmp/x", DirShort: "~/x", IsTTY: true, Clock: "00:00:00"}

func stripAll(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = ansi.Strip(l)
	}
	return out
}

func TestBannerDispatchCardOnTTY(t *testing.T) {
	_, fn := bannerFixture(t, theme.Eclipse())
	got := stripAll(fn(ttyInfo))
	if len(got) != 5 {
		t.Fatalf("card 主题 TTY 必须 5 行, got %d: %q", len(got), got)
	}
	if !strings.HasPrefix(got[0], " ▄█▛▀▘    ╭") || !strings.HasSuffix(got[0], "╮") ||
		!strings.HasPrefix(got[1], "▐█  ▟█▙   │") || !strings.HasSuffix(got[1], "│") ||
		!strings.HasPrefix(got[2], "▐█  ▜█▛   │") || !strings.HasSuffix(got[2], "│") ||
		!strings.HasPrefix(got[3], " ▀█▙▄▖    ╰") || !strings.HasSuffix(got[3], "╯") {
		t.Fatalf("前 4 行必须是卡片边框/内容: %q", got)
	}
	// 非 git、无会话、无指令文件:两格空,版本在;提示行只剩键位面板 + /init。
	if !strings.Contains(got[2], "v0.2.0") {
		t.Fatalf("版本格: %q", got[2])
	}
	if got[4] != "  ? 键位面板  /init 生成指令文件" {
		t.Fatalf("提示行(HelpKey 取真实按键表): %q", got[4])
	}
}

func TestBannerDispatchWordmarkAndPipe(t *testing.T) {
	_, fn := bannerFixture(t, theme.Plain())
	info := ttyInfo
	got := fn(info)
	want := theme.Plain().BannerLines(info)
	if len(got) != len(want) {
		t.Fatalf("plain 必须仍是字标: %d vs %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("plain 字标 row %d 字节变了", i)
		}
	}

	_, fn = bannerFixture(t, theme.Eclipse())
	info.IsTTY = false
	got = fn(info)
	want = theme.Plain().BannerLines(info)
	if len(got) != 1 || len(want) != 1 || got[0] != want[0] {
		t.Fatalf("非 TTY 必须是历史一行: %q", got)
	}

	// wordmark 覆盖后欢迎态与今天逐字节相同。
	_, fn = bannerFixture(t, theme.Eclipse().Overlay(theme.Theme{Banner: "wordmark"}))
	info.IsTTY = true
	got = fn(info)
	want = theme.Eclipse().Overlay(theme.Theme{Banner: "wordmark"}).BannerLines(info)
	if len(got) != len(want) || got[0] != want[0] || got[4] != want[4] {
		t.Fatalf("banner = wordmark 必须逐字节相同: %q", got)
	}
}

func TestBannerFactsFromDisk(t *testing.T) {
	base, fn := bannerFixture(t, theme.Eclipse())
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = base
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+filepath.Join(base, "gitcfg"), "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("config", "user.email", "t@t")
	run("config", "user.name", "t")
	for name, body := range map[string]string{"base.txt": "base\n", "mod.txt": "v1\n"} {
		if err := os.WriteFile(filepath.Join(base, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", ".")
	run("commit", "-q", "-m", "base")
	for name := range map[string]struct{}{"staged.txt": {}, "untracked.txt": {}, "mod.txt": {}} {
		if err := os.WriteFile(filepath.Join(base, name), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "staged.txt")
	if err := os.WriteFile(filepath.Join(base, "mod.txt"), []byte("y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := stripAll(fn(ttyInfo))
	if !strings.Contains(got[1], "⎇ main +2 ~1") {
		t.Fatalf("git 格必须来自真实仓库: %q", got[1])
	}
	if !strings.Contains(got[1], "⎇ main") {
		t.Fatalf("字形取主题 StatusGitGlyph: %q", got[1])
	}

	// AGENTS.md → 指令文件格有内容,提示行不再有 /init。
	if err := os.WriteFile(filepath.Join(base, "AGENTS.md"), []byte("# 规矩\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got = stripAll(fn(ttyInfo))
	if !strings.Contains(got[2], "AGENTS.md 已载") || strings.Contains(got[4], "/init") {
		t.Fatalf("指令文件格 / 提示行: %q / %q", got[2], got[4])
	}
}

// reprintTheme 走闭包:重印后重新登记 5 个横幅块 ID。alt 布局下首问能收起;
// line-mode(矮屏 / 无框主题)横幅直接写屏进 scrollback,CollapseBanner 按既有契约是 no-op
// (box_state.go:「line-mode 字标是直接打到屏幕的历史字节,这里 no-op」),本票不动收起机制,
// 这里钉住的是「照样登记 5 块、账本不被收起动」。
func TestBannerReprintRegistersCardIDs(t *testing.T) {
	newScreen := func(t *testing.T, fn func(theme.BannerInfo) []string) (*replScreen, *bytes.Buffer) {
		t.Helper()
		var buf bytes.Buffer
		r := &replScreen{bx: newInputBox(&buf, func() int { return 80 }),
			src: &lineSource{restore: func() {}}, banner: fn}
		r.scr = newScreenProfile(&buf, colorprofile.TrueColor)
		return r, &buf
	}
	t.Run("alt layout", func(t *testing.T) {
		_, fn := bannerFixture(t, theme.Eclipse())
		r, buf := newScreen(t, fn)
		alt := wideBodyLayout(80, 24)
		r.alt, r.trans = &alt, newTranscript(buf, alt.regionTop(), alt.bodyBottom())
		r.trans.SetFrame(r.scr)
		r.bx.SetLayout(r.alt, r.trans, altFooterRows-2)
		r.reprintTheme(ttyInfo)
		if len(r.bx.bannerIDs) != 5 {
			t.Fatalf("重印后必须登记 5 个横幅块 ID, got %d", len(r.bx.bannerIDs))
		}
		before := len(r.trans.blocks)
		r.bx.CollapseBanner()
		if len(r.trans.blocks) != before-5 {
			t.Fatalf("首问提交应收起 5 块: before=%d after=%d", before, len(r.trans.blocks))
		}
	})
	t.Run("line-mode", func(t *testing.T) {
		_, fn := bannerFixture(t, theme.Eclipse())
		r, buf := newScreen(t, fn)
		// 没有 alt:transcript 从第 1 行起(publish 在 line-mode 给输入框的 alt 就是 nil)。
		r.trans = newTranscript(buf, 1, 24)
		r.trans.SetFrame(r.scr)
		r.bx.SetLayout(nil, r.trans, 24)
		r.reprintTheme(ttyInfo)
		if len(r.bx.bannerIDs) != 5 {
			t.Fatalf("line-mode 重印后同样登记 5 个横幅块 ID, got %d", len(r.bx.bannerIDs))
		}
		out := buf.String()
		clrIdx := strings.Index(out, "\x1b[2J\x1b[H")
		cardIdx := strings.Index(out, "╭")
		if clrIdx < 0 || cardIdx < 0 || clrIdx >= cardIdx {
			t.Fatalf("line-mode 横幅必须直接写屏(清屏后跟卡片), got %q", out)
		}
		before := len(r.trans.blocks)
		r.bx.CollapseBanner()
		if len(r.trans.blocks) != before {
			t.Fatalf("line-mode 下 CollapseBanner 是 no-op(横幅已在 scrollback),账本不该变: before=%d after=%d", before, len(r.trans.blocks))
		}
	})
}

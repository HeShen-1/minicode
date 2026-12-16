package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// 每个测试结束还原主题:热切测试污染的是包级 statusTheme。
func withTheme(t *testing.T, th theme.Theme) {
	t.Helper()
	old := statusTheme
	SetStatusTheme(th)
	t.Cleanup(func() { SetStatusTheme(old) })
}

// plain 主题下,状态行与历史形态逐字节一致:整线 SGR2 faint 包裹、值 256 色 243。
func TestPlainChromeUnchanged(t *testing.T) {
	withTheme(t, theme.Plain())
	line := renderStatusLine(statusbar.State{Model: "m", Profile: "p", Mode: permission.ModeDefault, TokensIn: 1, TokensOut: 2, CtxUsed: 1, Turn: 3, MaxTurns: 20})
	if plain := ansi.Strip(line); plain != "m | ctx 1" {
		t.Fatalf("剥色后文本形态, got %q", plain)
	}
	if !strings.Contains(line, "\x1b[2m") || !strings.Contains(line, "\x1b[38;5;243m") {
		t.Fatalf("plain 必须保留历史的 faint+243 双层样式, got %q", line)
	}
}

// 换主题后:状态行分隔符/颜色变、提示词变、回答前缀变——热切对渲染即时生效。
func TestThemedChromeRendersThemeTokens(t *testing.T) {
	withTheme(t, theme.Eclipse())
	line := renderStatusLine(statusbar.State{Model: "glm", Profile: "default", Mode: permission.ModeYolo, TokensIn: 7, TokensOut: 8, CtxUsed: 7, Turn: 1, MaxTurns: 20})
	if plain := ansi.Strip(line); !strings.Contains(plain, "glm · ctx 7") {
		t.Fatalf("eclipse 状态行用 · 分隔, got %q", plain)
	}
	if !strings.Contains(line, "\x1b[38;2;") {
		t.Fatal("eclipse 状态行必须真彩色")
	}

	if got := ansi.Strip(theme.Eclipse().RenderPrompt()); got != "❯ " {
		t.Fatalf("eclipse 提示符, got %q", got)
	}
	if got := answerPrefix("hello"); got != "\n" {
		t.Fatalf("eclipse 回答前缀为空(正文直接开始), got %q", got)
	}
	if got := answerPrefix("hello\n"); got != "" {
		t.Fatalf("多行粘贴同样为空, got %q", got)
	}
}

// /theme:清单列出全部主题并标记当前;/theme <名> 热切成功;未知名报错不崩。
func TestRunSlashThemeListAndSwitch(t *testing.T) {
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	captureStatusLine(t, &buf)
	themes := map[string]theme.Theme{"plain": theme.Plain(), "eclipse": theme.Eclipse()}
	st := &slashState{
		status: &statusbar.State{Mode: permission.ModeDefault},
		themes: themes,
		out:    &buf,
	}

	if !runSlash("/theme", st) {
		t.Fatal("/theme 必须本地消化")
	}
	out := buf.String()
	if !strings.Contains(out, "当前主题:plain") || !strings.Contains(out, "eclipse") {
		t.Fatalf("清单必须含当前主题与全部可用主题, got %q", out)
	}

	buf.Reset()
	if !runSlash("/theme eclipse", st) {
		t.Fatal("/theme <名> 必须本地消化")
	}
	if !strings.Contains(buf.String(), "已切换主题:eclipse") {
		t.Fatalf("热切成功文案, got %q", buf.String())
	}
	if statusTheme.Name != "eclipse" {
		t.Fatalf("热切必须替换包级主题, got %s", statusTheme.Name)
	}

	st.themes["custom"] = theme.Eclipse().Overlay(theme.Theme{Name: "custom"})
	for name, want := range map[string]string{
		"nope":       "未知主题 nope。/theme 查看可用清单。\n",
		"spectrum":   "未知主题 spectrum。可用主题: daylight, eclipse, plain。\n",
		"paperwhite": "未知主题 paperwhite。可用主题: daylight, eclipse, plain。\n",
		"phosphor":   "未知主题 phosphor。可用主题: daylight, eclipse, plain。\n",
	} {
		buf.Reset()
		if !runSlash("/theme "+name, st) {
			t.Fatalf("未知主题 %q 未消化", name)
		}
		if got := buf.String(); got != want {
			t.Errorf("未知主题报错 = %q, want %q", got, want)
		}
		if statusTheme.Name != "eclipse" {
			t.Fatal("失败的热切不得改变当前主题")
		}
	}
	SetStatusTheme(theme.Plain())
	st.src = &lineSource{}
	buf.Reset()
	if !runSlash("/theme eclipse", st) || statusTheme.Name != "plain" {
		t.Fatal("管道内不能切换渲染主题")
	}
}

// replChrome 进度行:按主题渲染并带换行(经注入 writer,生产环境由
// lipgloss.Writer 按终端能力降级)。
func TestReplChromeToolAndTurnLines(t *testing.T) {
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	c := replChrome{w: &buf}
	c.ToolCalled("grep", map[string]any{"pattern": "func "}, "hit", false, 200*time.Millisecond)
	c.TurnStats(2, 20, 100, 5)
	out := buf.String()
	if !strings.Contains(out, `  [tool] grep(map[pattern:func ]) → "hit"`) {
		t.Fatalf("plain 工具行 = 历史格式, got %q", out)
	}
	if !strings.Contains(out, "  [turn 2/20] in=100 out=5") {
		t.Fatalf("plain 回合行 = 历史格式, got %q", out)
	}
}

// 富主题的逐模型轮次统计必须静默:本问结束由 repl 统一落收据,
// 滚动区里不再每几行插一条 token 账。
func TestReplChromeTurnStatsQuietInRich(t *testing.T) {
	withTheme(t, theme.Eclipse())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	c := replChrome{w: &buf, tool: newToolView(tr, func() int { return 80 }, t.TempDir())}
	c.TurnStats(2, 20, 100, 5)
	if buf.Len() != 0 {
		t.Fatalf("富主题逐轮统计应静默, got %q", buf.String())
	}
}

// 底栏新段(#31):host/cwd/git 进词表;空字段整段隐去(旧状态、旧断言零变化);
// 非空时按段序渲染,分隔符不悬挂。
func TestStatusLineNewSegments(t *testing.T) {
	withTheme(t, theme.Plain())
	s := statusbar.State{Model: "glm", Profile: "p", Mode: permission.ModeYolo, TokensIn: 1, TokensOut: 2, CtxUsed: 1, Turn: 3, MaxTurns: 20}
	if got := ansi.Strip(renderStatusLine(s)); got != "glm | ctx 1" {
		t.Fatalf("空环境字段必须退回旧五段, got %q", got)
	}
	s.User, s.Host, s.Cwd, s.GitBranch = "river", "box", "~/w/P/minicode", "main"
	if got := ansi.Strip(renderStatusLine(s)); got != "river@box | ~/w/P/minicode | git main | glm | ctx 1" {
		t.Fatalf("满配底栏形态, got %q", got)
	}
	// 半配:只有 host 没有 git → 两个段都干干净净地消失
	s.GitBranch = ""
	if got := ansi.Strip(renderStatusLine(s)); got != "river@box | ~/w/P/minicode | glm | ctx 1" {
		t.Fatalf("空 git 段应隐去, got %q", got)
	}
}

// gitBranch:常规 ref、detached、worktree 指针、非 git 目录四种现场。
func TestGitBranch(t *testing.T) {
	dir := t.TempDir()
	if got := gitBranch(dir); got != "" {
		t.Fatalf("非 git 目录给空串, got %q", got)
	}
	osMkdir := func(p string) { t.Helper(); _ = os.MkdirAll(p, 0o755) }
	osWrite := func(p, body string) { t.Helper(); _ = os.WriteFile(p, []byte(body), 0o644) }

	osMkdir(dir + "/.git")
	osWrite(dir+"/.git/HEAD", "ref: refs/heads/feature/x\n")
	if got := gitBranch(dir); got != "feature/x" {
		t.Fatalf("分支名, got %q", got)
	}
	osWrite(dir+"/.git/HEAD", "0123456789abcdef\n")
	if got := gitBranch(dir); got != "0123456" {
		t.Fatalf("detached 短 sha, got %q", got)
	}
	// worktree:.git 是指针文件(新现场:目录不能原地改写成文件)
	wtRoot := t.TempDir()
	osMkdir(wtRoot + "/wt")
	osWrite(wtRoot+"/wt/HEAD", "ref: refs/heads/wt\n")
	osWrite(wtRoot+"/.git", "gitdir: "+wtRoot+"/wt\n")
	if got := gitBranch(wtRoot); got != "wt" {
		t.Fatalf("worktree 指针, got %q", got)
	}
}

// displayCwd:家目录折 ~,超长折 …/尾两段。
func TestDisplayCwd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := displayCwd(home + "/work/Python/minicode"); got != "~/work/Python/minicode" {
		t.Fatalf("家目录折叠, got %q", got)
	}
	long := "/very/long/path/that/goes/on/and/on/forever/project"
	if got := displayCwd(long); got != "…/forever/project" {
		t.Fatalf("超长折叠, got %q", got)
	}
}

// 底栏宽度预算(#31 修):超宽从右整段丢弃(turn/tokens 先牺牲),单段仍超宽
// 硬截断加 …;零宽 = 历史行为不截断。
func TestStatusLineWidthBudget(t *testing.T) {
	withTheme(t, theme.Plain())
	s := statusbar.State{Model: "glm-5.3-flash", Profile: "default", Mode: permission.ModeDefault,
		TokensIn: 1, TokensOut: 2, CtxUsed: 1, Turn: 3, MaxTurns: 20,
		User: "river", Host: "box", Cwd: "~/w/P/minicode", GitBranch: "main"}
	full := ansi.Strip(renderStatusLineW(s, 0))
	if !strings.Contains(full, "ctx 1") { // 默认六段(#33):turn/mode 需自定义加回
		t.Fatalf("零宽不截断, got %q", full)
	}
	// 卡在满行中部:丢掉右侧段落,保留左侧,无折行
	w := uniseg.StringWidth(full) - 12
	got := ansi.Strip(renderStatusLineW(s, w))
	if uniseg.StringWidth(got) > w {
		t.Fatalf("截断后必须 ≤ 预算, got %d > %d: %q", uniseg.StringWidth(got), w, got)
	}
	if strings.Contains(got, "turn 3/20") || !strings.Contains(got, "river@box") {
		t.Fatalf("右侧先丢、host 保到最后, got %q", got)
	}
	// 极窄:单段硬截断加 …,仍不超宽
	got = ansi.Strip(renderStatusLineW(s, 10))
	if uniseg.StringWidth(got) > 10 || !strings.HasSuffix(got, "…") {
		t.Fatalf("极窄硬截断, got %q", got)
	}
}

// 空缓冲光标落行首(col 2),不落进占位符中间。
func TestCursorColEmptyBufferAtLineStart(t *testing.T) {
	if got := cursorCol(theme.Plain(), "", 60); got != 2 {
		t.Fatalf("空缓冲光标 = 行首 2, got %d", got)
	}
	if got := cursorCol(theme.Plain(), "hi", 60); got != 2+uniseg.StringWidth("> ")+2 {
		t.Fatalf("非空 = 2 + prompt + 文本宽, got %d", got)
	}
}

// TTY 横幅瘦身(实机反馈"形态冗余"):信息不与底栏重复——只留模型与退出
// 提示;目录/档位/git 全在底栏。
func TestMascotBannerSlim(t *testing.T) {
	info := theme.BannerInfo{Version: config.Version, Model: "glm-5.3-flash", Profile: "default",
		Mode: "default", Dir: "/home/river/work/Python/minicode", DirShort: "~/w/P/minicode", IsTTY: true}
	lines := theme.Plain().BannerLines(info)
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, "default · default") || strings.Contains(joined, "minicode · default") {
		t.Fatalf("横幅不重复档位信息, got %q", joined)
	}
	// 点阵字标(#33:全主题统一霓虹款);版本贴末行,信息行不再有
	stripped := ansi.Strip(joined)
	if !strings.Contains(stripped, "████  v"+config.Version) {
		t.Fatalf("版本贴点阵末行右侧, got %q", stripped)
	}
}

// 模型重试提示(#63):暗级耳语一行,plain 主题剥色后是纯文本,措辞与 llm 层摘要一致。
func TestRetryingWhisperLine(t *testing.T) {
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	(replChrome{w: &buf}).Retrying(llm.RetryNotice{Attempt: 2, Max: 10, Delay: 2900 * time.Millisecond, Reason: "HTTP 529"})
	if got, want := ansi.Strip(buf.String()), "✦ HTTP 529,3s 后重试 2/10\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

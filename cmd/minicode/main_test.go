package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
	"github.com/spf13/cobra"
)

func TestUIHostRejectsUnsupportedFlags(t *testing.T) {
	const child = "MINICODE_TEST_UI_HOST_FLAG_ROUTE"
	if route := os.Getenv(child); route != "" {
		first := slices.Index(os.Args, "--") + 1
		os.Args = append(os.Args[:1], os.Args[first:]...)
		if route == "interactive" {
			// 直接进入 TTY 分支的入口，管道仍用来单独采集 stderr。
			root := newRoot()
			root.RunE = func(cmd *cobra.Command, _ []string) error { return runNewUI(cmd) }
			if err := root.Execute(); err != nil {
				os.Exit(cliExitCode(err))
			}
			return
		}
		main()
		return
	}

	dir := t.TempDir()
	env := append(os.Environ(), "HOME="+dir, "USERPROFILE="+dir, "MINI_AGENT_DIR="+dir,
		"MINICODE_CONFIG="+filepath.Join(dir, "missing.toml"), "MINICODE_TRUST_STORE="+filepath.Join(dir, "trust.json"),
		"ANTHROPIC_API_KEY=test-dummy", "ANTHROPIC_AUTH_TOKEN=test-dummy", "ANTHROPIC_BASE_URL=http://127.0.0.1:1")
	cases := []struct {
		name, route, diagnostic string
		args                    []string
	}{
		{"pipe no-session", "root", "--no-session", []string{"--no-session"}},
		{"pipe no-session false", "root", "--no-session", []string{"--no-session=false"}},
		{"pipe model", "root", "--model", []string{"--model=test-model"}},
		{"pipe max-turns", "root", "--max-turns", []string{"--max-turns=1"}},
		{"pipe timeout", "root", "--timeout", []string{"--timeout=0s"}},
		{"pipe lang", "root", "--lang", []string{"--lang=zh"}},
		{"legacy override", "root", "--no-session", []string{"--legacy-ui", "--no-session"}},
		{"explicit theme", "root", "--model", []string{"--theme=plain", "--model=test-model"}},
		{"print legacy", "root", "--print conflicts with --legacy-ui", []string{"-p", "hi", "--legacy-ui"}},
		{"print lang", "root", "--print conflicts with --lang", []string{"-p", "hi", "--lang=zh"}},
		{"interactive timeout", "interactive", "--timeout requires --print", []string{"--timeout=1s"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			args := append([]string{"-test.run=^TestUIHostRejectsUnsupportedFlags$", "--"}, tc.args...)
			cmd := exec.CommandContext(ctx, os.Args[0], args...)
			cmd.Env = append(slices.Clone(env), child+"="+tc.route)
			cmd.Stdin = strings.NewReader("exit\n")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.Output()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 2 || len(stdout) != 0 ||
				!strings.Contains(stderr.String(), tc.diagnostic) {
				t.Fatalf("expected exit 2 and diagnostic %q, got %v; stdout=%q stderr=%q",
					tc.diagnostic, err, stdout, stderr.String())
			}
			if !strings.Contains(stderr.String(), "--print") && !strings.Contains(stderr.String(), "default interactive TUI") {
				t.Fatalf("missing supported alternative: %q", stderr.String())
			}
		})
	}
}

// 打字机:TextDelta 原文直通(边到边出,不做缓冲/合并)。
func TestStreamPrinterTextDelta(t *testing.T) {
	var buf bytes.Buffer
	p := &streamPrinter{w: &buf, th: theme.Plain()}
	p.TextDelta("你好")
	p.TextDelta("世界")
	if buf.String() != "你好世界" {
		t.Fatalf("正文增量必须原文直通, got %q", buf.String())
	}
	if !p.wroteText {
		t.Fatal("流出正文后 wroteText 必须置位")
	}
}

// thinking 占位:一段思考只渲染一次暗色占位行,内容永不展开;正文到来复位,
// 再来一段思考再渲染一次(每段各占一行,留位不展开,#11)。
func TestStreamPrinterThinkingPlaceholder(t *testing.T) {
	var buf bytes.Buffer
	p := &streamPrinter{w: &buf, th: theme.Plain()}
	p.ThinkingDelta("内心活动内容一")
	p.ThinkingDelta("内心活动内容二")
	out := buf.String()
	if strings.Count(out, "(thinking…)") != 1 {
		t.Fatalf("一段思考只渲染一次占位, got %q", out)
	}
	if strings.Contains(out, "内心活动") {
		t.Fatal("thinking 内容不得展开")
	}
	if !strings.Contains(out, "\x1b[2m") {
		t.Fatalf("占位必须是暗色(ANSI dim), got %q", out)
	}

	// 正文到来复位;下一段思考重新占位
	p.TextDelta("正文")
	p.ThinkingDelta("又想")
	if strings.Count(buf.String(), "(thinking…)") != 2 {
		t.Fatalf("每段思考各占一行, got %q", buf.String())
	}
}

// 富主题:思考行换成品牌字形 + 中文占位;plain 不在富路径。
func TestStreamPrinterThinkingRich(t *testing.T) {
	var buf bytes.Buffer
	p := &streamPrinter{w: &buf, tty: true, th: theme.Eclipse(), rich: true, flow: &turnFlow{}}
	p.ThinkingDelta("内心活动")
	out := tui.Strip(buf.String())
	if !strings.Contains(out, "思考中…") || strings.Contains(out, "(thinking…)") {
		t.Fatalf("富主题思考行应可读, got %q", out)
	}
	if strings.Contains(out, "内心活动") {
		t.Fatal("thinking 内容不得展开")
	}
}

// 工具批次与后续正文之间补一个空行:同一批次多次 ToolCalled 只补一次,
// 正文到来后标志复位;无工具时不多出空行。
func TestStreamPrinterGapAfterTools(t *testing.T) {
	var buf bytes.Buffer
	flow := &turnFlow{}
	p := &streamPrinter{w: &buf, tty: true, th: theme.Eclipse(), rich: true, flow: flow}
	p.TextDelta("开头")
	if strings.HasPrefix(buf.String(), "\n") {
		t.Fatal("没有工具行时不得补空行")
	}
	flow.toolSinceText = true
	p.TextDelta("工具后")
	if !strings.HasPrefix(buf.String(), "\n") {
		t.Fatalf("工具批次后第一段正文应另起一块, got %q", buf.String())
	}
	if flow.toolSinceText {
		t.Fatal("补过空行后标志应复位")
	}
}

// 回答前另起一行(#25):TTY 的 Enter 不回显换行,流式回答的 "agent> " 会直接
// 粘在已键入文字后("> helloagent>")。提交行不带换行尾时补一个;多行粘贴
// 自带换行尾时不再补,避免回答前多出空行。
func TestAnswerPrefixStartsAnswerOnItsOwnLine(t *testing.T) {
	if got, want := answerPrefix("hello"), "\nagent> "; got != want {
		t.Fatalf("普通提交行必须补换行再出 agent>, got %q want %q", got, want)
	}
	if got, want := answerPrefix("hello\n"), "agent> "; got != want {
		t.Fatalf("粘贴自带换行尾时不得重复补行, got %q want %q", got, want)
	}
}

// sessions 子命令的输出契约:一行 = 时间 + id + 首问,新 → 旧;
// 空项目给一句指引而不是空屏。
func TestListSessionsOutput(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("MINI_AGENT_DIR", filepath.Join(root, "proj"))

	cwd := filepath.Join(root, "proj")
	dir := filepath.Join(root, ".minicode", "sessions", sessions.ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := `{"type":"session_meta","ts":"2026-11-16T15:30:00+08:00","cwd":"%[1]s","started_at":"2026-11-16T15:30:00+08:00","profile":"default","model":"glm-5.3-flash"}` + "\n"
	msg := `{"type":"message","ts":"2026-11-16T15:30:01+08:00","message":{"role":"user","blocks":[{"type":"text","text":"冒烟测试首问"}]}}` + "\n"
	ans := `{"type":"message","ts":"2026-11-16T15:30:05+08:00","message":{"role":"assistant","blocks":[{"type":"text","text":"好的"}]}}` + "\n"
	body := fmt.Sprintf(meta, cwd) + msg + ans
	if err := os.WriteFile(filepath.Join(dir, "20261116-153000_smoke.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := listSessions(&out); err != nil {
		t.Fatalf("listSessions: %v", err)
	}
	line := out.String()
	for _, want := range []string{"2026-11-16 15:30:00", "20261116-153000_smoke", "冒烟测试首问"} {
		if !strings.Contains(line, want) {
			t.Fatalf("sessions output missing %q:\n%s", want, line)
		}
	}
}

// 长首问限长显示(#26):列表摘要超 40 rune 截断加 …,完整首问不得整段打出,
// 否则终端里把时间/id 列挤乱。List 返回的数据不截断,只限显示层。
func TestListSessionsCapsLongSummary(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("MINI_AGENT_DIR", filepath.Join(root, "proj"))

	cwd := filepath.Join(root, "proj")
	dir := filepath.Join(root, ".minicode", "sessions", sessions.ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("这是一个很长的问题用来测试摘要限长", 8) // 136 rune
	meta := `{"type":"session_meta","ts":"2026-11-17T09:00:00+08:00","cwd":"%[1]s","started_at":"2026-11-17T09:00:00+08:00","profile":"default","model":"glm-5.3-flash"}` + "\n"
	msg := fmt.Sprintf(`{"type":"message","ts":"2026-11-17T09:00:01+08:00","message":{"role":"user","blocks":[{"type":"text","text":%q}]}}`+"\n", long)
	body := fmt.Sprintf(meta, cwd) + msg
	if err := os.WriteFile(filepath.Join(dir, "20261117-090000_long.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := listSessions(&out); err != nil {
		t.Fatalf("listSessions: %v", err)
	}
	line := out.String()
	if strings.Contains(line, long) {
		t.Fatal("完整长首问不得整段打出(会把列挤乱)")
	}
	if !strings.Contains(line, "…") {
		t.Fatalf("截断摘要必须带 … 标记, got %q", line)
	}
	// 摘要列 = 40 rune 前缀 + …
	prefix := string([]rune(long)[:40]) + "…"
	if !strings.Contains(line, prefix) {
		t.Fatalf("应显示 40 rune 前缀 + …, 缺 %q:\n%s", prefix, line)
	}
}

// 空项目:给指引,不出错、不空屏。
func TestListSessionsEmptyProject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MINI_AGENT_DIR", filepath.Join(t.TempDir(), "proj"))

	var out bytes.Buffer
	if err := listSessions(&out); err != nil {
		t.Fatalf("listSessions: %v", err)
	}
	if !strings.Contains(out.String(), "还没有历史会话") {
		t.Fatalf("empty project must print guidance, got %q", out.String())
	}
}

// 提示行单一事实来源(Review #12/#13):空缓冲时与历史提示逐字节一致
// (非交互/评测路径零变化);有预打内容时重绘必须带出缓冲,不再"看不见
// 但还在缓冲里"。
func TestReplPromptRedrawsBuffer(t *testing.T) {
	if got := replPrompt(&lineSource{parser: newInputParser()}); got != "\n> " {
		t.Fatalf("空缓冲提示行必须等于 plain 的新基线 \"> \", got %q", got)
	}
	ls := &lineSource{parser: newInputParser()}
	ls.parser.feed([]byte("预打的字"))
	if got := replPrompt(ls); got != "\n> 预打的字" {
		t.Fatalf("重绘应带出编辑缓冲, got %q", got)
	}
}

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
	if !strings.Contains(got, "48;2;") { // 前景+底色合并在同一条 SGR
		t.Fatalf("mode 药丸应有底色 SGR: %q", got)
	}
}

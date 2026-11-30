package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// 状态行渲染本体的测试住在 internal/tui/statusbar(#83 组件缝);这里留经适配器
// 入口的跨面断言:会话展示状态的改写(foldRun / 归零)与宿主侧职责。

// turn 口径统一(#25):同一回合,回合日志 [turn n/20] 与状态行必须显示同一个
// 数字、同一语义。token 保持会话累计(input+output 口径);turn 不再会话累计,
// 只保留当前/上一问的 loop 轮次 —— 恰好一个 turn 数字,口径唯一。
func TestFoldRunUnifiesTurnSemantics(t *testing.T) {
	st := statusbar.State{Model: "m", Profile: "p", Mode: permission.ModeDefault, MaxTurns: 20}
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
	st := statusbar.State{Model: "m", Profile: "p", Mode: permission.ModeDefault, MaxTurns: 20}
	foldRun(&st, agent.RunResult{Turns: 7, TokensIn: 500, TokensOut: 200})
	resetSessionCounters(&st)
	plain := ansi.Strip(renderStatusLine(st))
	if !strings.Contains(plain, "ctx 0") && strings.HasSuffix(plain, "turn 0/20") {
		t.Fatalf("/new 后状态行必须归零: %q", plain)
	}
}

// 轮次上限有 / 无(#25):查看器状态页与宿主侧的上限提示(随 TestUnlimitedTurnRendering
// 迁出状态栏渲染后的宿主半边,断言原样保留)。
func TestUnlimitedTurnViewerAndLimitNote(t *testing.T) {
	for _, tc := range []struct {
		max  int
		want string
	}{{0, "turn 21"}, {30, "turn 21/30"}} {
		s := statusbar.State{Turn: 21, MaxTurns: tc.max}
		if got := statusTabLines(theme.BannerInfo{}, s, "plain"); !anyContains(got, "turn  "+statusbar.TurnValue(s.Turn, s.MaxTurns)) {
			t.Errorf("viewer max=%d: got %v, want %q", tc.max, got, tc.want)
		}
	}
	// 撞到显式配置的上限:答复下方由 harness 点名,不指望模型自述
	if got, want := turnLimitNote(30), "(已达 30 轮上限,以上为收尾总结,可继续提问)"; got != want {
		t.Errorf("turn-limit note: got %q, want %q", got, want)
	}
}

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

// 回归(#39):100k 窗口,三问 prompt 10k/15k/20k → 20%,不是累计 45%。
func TestCtxUsesLastPromptNotCumulative(t *testing.T) {
	withTheme(t, theme.Plain())
	s := statusState{CtxWindow: 100000, Mode: permission.ModeDefault, MaxTurns: 20}
	for _, in := range []int{10000, 15000, 20000} {
		foldRun(&s, agent.RunResult{
			Turns: 1, TokensIn: in, TokensOut: 100,
			LastUsage: llm.Usage{Input: in, Output: 100},
		})
	}
	if s.CtxUsed != 20000 {
		t.Fatalf("CtxUsed 应取最近一轮 prompt, got %d", s.CtxUsed)
	}
	if got := ctxPercent(s); got != 20 {
		t.Fatalf("ctx 百分比应为 20%%, got %d%%", got)
	}
	plain := ansi.Strip(renderStatusLine(s))
	if !strings.Contains(plain, "ctx 20%") {
		t.Fatalf("状态行应显示 20%%: %q", plain)
	}
	if strings.Contains(plain, "45%") {
		t.Fatalf("不该用会话累计 45%%: %q", plain)
	}

	// 窗口未知:显示最近 prompt 的 k 记法,不显示百分比。
	s.CtxWindow = 0
	plain = ansi.Strip(renderStatusLine(s))
	if strings.Contains(plain, "%") {
		t.Fatalf("窗口为 0 不该显示百分比: %q", plain)
	}
	if !strings.Contains(plain, "ctx 20k") {
		t.Fatalf("未知窗口应显示最近 prompt 的 k 记法: %q", plain)
	}
}

// 超过窗口夹到 100%;缓存字段随最近一轮带进 statusState。
func TestCtxClampAndCachePassthrough(t *testing.T) {
	s := statusState{CtxWindow: 1000}
	foldRun(&s, agent.RunResult{TokensIn: 1500, LastUsage: llm.Usage{
		Input: 1500, CacheRead: 900, CacheCreation: 100,
	}})
	if got := ctxPercent(s); got != 100 {
		t.Fatalf("应夹到 100%%, got %d", got)
	}
	if s.CacheRead != 900 || s.CacheCreation != 100 {
		t.Fatalf("缓存字段未透传: %+v", s)
	}
}

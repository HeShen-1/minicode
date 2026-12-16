package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/sessions"
)

// statsTZ 固定时区:断言的日期与时间不随机器时区漂移。
var statsTZ = time.FixedZone("CST", 8*3600)

// writeStatsSession 写一场带 usage 的会话 fixture,与 REPL 同款事件序。
func writeStatsSession(t *testing.T, root, cwd, question string, startedAt time.Time, turns ...llm.Usage) {
	t.Helper()
	rec := sessions.New(root)
	rec.Open(sessions.Meta{Cwd: cwd, StartedAt: startedAt, Profile: "default", Model: "glm"}, question)
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: question}}})
	for i, u := range turns {
		rec.TurnStart(i + 1)
		rec.TurnEnd(i+1, u)
	}
	rec.Close()
}

// statsReport 是 stats 子命令的完整渲染缝:fixture 会话 + 固定 now,
// 总览/按天/Top 三段逐行核对(数字是手算的,不重算实现逻辑)。
func TestStatsReportRendersTotalsDaysTop(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	q := func(s string) string { return s }
	writeStatsSession(t, root, cwd, q("帮我看看这段代码的边界条件"),
		time.Date(2026, 11, 15, 9, 0, 0, 0, statsTZ),
		llm.Usage{Input: 1000, Output: 200})
	writeStatsSession(t, root, cwd, q("第二个问题"),
		time.Date(2026, 11, 17, 18, 0, 0, 0, statsTZ),
		llm.Usage{Input: 100, Output: 50},
		llm.Usage{Input: 50, Output: 10})
	now := time.Date(2026, 11, 17, 20, 0, 0, 0, statsTZ)

	var out, errOut bytes.Buffer
	if err := statsReport(&out, &errOut, root, cwd, now, 30); err != nil {
		t.Fatalf("statsReport: %v", err)
	}
	if errOut.Len() != 0 {
		t.Fatalf("干净目录不该有 stderr 警告, got %q", errOut.String())
	}
	text := out.String()
	wantLines := []string{
		"minicode 用量 · 近 30 天",
		"会话 2 场",
		"输入 1,150 tokens",
		"输出 260 tokens",
		"范围 2026-11-15 09:00 → 11-17 18:00",
		"按天(新 → 旧)",
		"11-17",
		"150 in · 60 out · 1 场",
		"11-15",
		"1,000 in · 200 out · 1 场",
		"Top 5(按 in+out)",
		"11-17 18:00  第二个问题",
		"11-15 09:00  帮我看看这段代码的边界条件",
	}
	if strings.Contains(text, "\x1b") {
		t.Fatalf("stats plain summary must not emit ANSI escapes: %q", text)
	}
	for _, w := range wantLines {
		if !strings.Contains(text, w) {
			t.Fatalf("输出缺行 %q;实际:\n%s", w, text)
		}
	}
}

// 摘要超 40 rune 截断加 …:渲染层走 displaySummary,与 sessions 列表同款。
func TestStatsReportTruncatesLongSummary(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	long := strings.Repeat("汉", 45)
	writeStatsSession(t, root, cwd, long,
		time.Date(2026, 11, 17, 10, 0, 0, 0, statsTZ),
		llm.Usage{Input: 10, Output: 1})
	now := time.Date(2026, 11, 17, 20, 0, 0, 0, statsTZ)

	var out, errOut bytes.Buffer
	if err := statsReport(&out, &errOut, root, cwd, now, 30); err != nil {
		t.Fatalf("statsReport: %v", err)
	}
	if !strings.Contains(out.String(), strings.Repeat("汉", 40)+"…") {
		t.Fatalf("长摘要必须 40 rune 截断加 …;实际:\n%s", out.String())
	}
}

// 空项目:与 sessions 子命令同一句指引,exit 0。
func TestStatsReportEmptyProjectGuidance(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := statsReport(&out, &errOut, t.TempDir(), "/home/river/work/proj-x",
		time.Date(2026, 11, 17, 20, 0, 0, 0, statsTZ), 30); err != nil {
		t.Fatalf("空项目不是错误: %v", err)
	}
	if got, want := strings.TrimSpace(out.String()), "本项目还没有历史会话(正常聊一场就有了)。"; got != want {
		t.Fatalf("空项目指引 = %q, want %q", got, want)
	}
}

// 有历史但全在窗口外:指路 --days,而不是误导性的"还没有会话"。
func TestStatsReportAllSessionsOutOfWindow(t *testing.T) {
	var out, errOut bytes.Buffer
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	writeStatsSession(t, root, cwd, "旧会话",
		time.Date(2026, 10, 1, 10, 0, 0, 0, statsTZ),
		llm.Usage{Input: 5, Output: 1})

	if err := statsReport(&out, &errOut, root, cwd,
		time.Date(2026, 11, 17, 20, 0, 0, 0, statsTZ), 1); err != nil {
		t.Fatalf("窗口外不是错误: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "最近 1 天没有会话") || !strings.Contains(got, "历史共 1 场") {
		t.Fatalf("窗口外指引 = %q", got)
	}
}

// --days 非法值:CLI 层拒绝,不进聚合。
func TestStatsReportRejectsBadDays(t *testing.T) {
	var out, errOut bytes.Buffer
	err := statsReport(&out, &errOut, t.TempDir(), "/p", time.Now(), 0)
	if err == nil || !strings.Contains(err.Error(), "--days") {
		t.Fatalf("days=0 必须报错并点名 --days, got %v", err)
	}
}

func TestStatsReportSanitizesSummaryANSIAndNewlines(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	evil := "\x1b[31mspoof\x1b[0m\ninjected-line\r\nend"
	writeStatsSession(t, root, cwd, evil,
		time.Date(2026, 11, 17, 10, 0, 0, 0, statsTZ),
		llm.Usage{Input: 10, Output: 1})
	now := time.Date(2026, 11, 17, 20, 0, 0, 0, statsTZ)

	var out, errOut bytes.Buffer
	if err := statsReport(&out, &errOut, root, cwd, now, 30); err != nil {
		t.Fatalf("statsReport: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "\x1b") || strings.Contains(got, "\r") {
		t.Fatalf("statsReport leaked control characters: %q", got)
	}
	if !strings.Contains(got, "spoof injected-line end") {
		t.Fatalf("statsReport did not collapse sanitized summary on one line:\n%s", got)
	}
}

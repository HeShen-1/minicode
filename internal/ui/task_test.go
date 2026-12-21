package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

func TestTaskLiveProgressConcurrentCallIDsAndWidthFit(t *testing.T) {
	for _, w := range []int{40, 80} {
		m := NewModel(Config{InitialWidth: w, InitialHeight: 24, IsDark: true, Lang: i18n.LangEN}, nil)
		m.running = true

		// 启动两个并发 task 子代理，各自携带独立 CallID。
		var blocks []string
		m.applyStreamEvent(runner.Event{
			Kind: runner.EventToolStart,
			Tool: &runner.ToolEvent{CallID: "task-1", Name: "task", Text: "audit auth package"},
		}, &blocks)
		m.applyStreamEvent(runner.Event{
			Kind: runner.EventToolStart,
			Tool: &runner.ToolEvent{CallID: "task-2", Name: "task", Text: "check storage layer"},
		}, &blocks)

		// 交叉发送 EventToolProgress：按 CallID 精确更新，绝不相互覆盖。
		m.applyStreamEvent(runner.Event{
			Kind: runner.EventToolProgress,
			Tool: &runner.ToolEvent{CallID: "task-1", Name: "task", Text: "turn 1 · Read auth.go"},
		}, &blocks)
		m.applyStreamEvent(runner.Event{
			Kind: runner.EventToolProgress,
			Tool: &runner.ToolEvent{CallID: "task-2", Name: "task", Text: "turn 2 · Grep sqlite"},
		}, &blocks)

		if got := m.activeTools["task-1"].Progress; got != "turn 1 · Read auth.go" {
			t.Fatalf("width=%d task-1 progress = %q", w, got)
		}
		if got := m.activeTools["task-2"].Progress; got != "turn 2 · Grep sqlite" {
			t.Fatalf("width=%d task-2 progress = %q", w, got)
		}

		activeView := m.renderActiveTools(4)
		plainActive := ansi.Strip(activeView)
		if !strings.Contains(plainActive, "Task") || !strings.Contains(plainActive, "turn 1") || !strings.Contains(plainActive, "turn 2") {
			t.Fatalf("width=%d active view missing both concurrent tasks:\n%s", w, plainActive)
		}
		for idx, line := range strings.Split(activeView, "\n") {
			if cw := ansi.StringWidth(line); cw > w {
				t.Fatalf("width=%d active line %d exceeds width (%d > %d): %q", w, idx, cw, w, ansi.Strip(line))
			}
		}

		// task-1 完成后从活跃区移除并生成单行定稿提交，task-2 保持活跃不受影响。
		m.applyStreamEvent(runner.Event{
			Kind: runner.EventToolFinish,
			Tool: &runner.ToolEvent{
				CallID: "task-1",
				Name:   "task",
				Status: sessions.ToolOK,
				Text:   "2 turns · 3 tools · 1.2s · 1.4k tok · audit auth package",
			},
		}, &blocks)

		if _, exists := m.activeTools["task-1"]; exists {
			t.Fatalf("width=%d finished task-1 still in activeTools", w)
		}
		if got := m.activeTools["task-2"].Progress; got != "turn 2 · Grep sqlite" {
			t.Fatalf("width=%d task-2 disturbed when task-1 finished: %q", w, got)
		}
		if len(blocks) != 1 {
			t.Fatalf("width=%d expected 1 committed block, got %d", w, len(blocks))
		}
		if strings.Contains(blocks[0], "\n") {
			t.Fatalf("width=%d OK task commit must be single-line, got:\n%s", w, ansi.Strip(blocks[0]))
		}
		if cw := ansi.StringWidth(blocks[0]); cw > w {
			t.Fatalf("width=%d committed line exceeds width (%d > %d): %q", w, cw, w, ansi.Strip(blocks[0]))
		}
		plainCommit := ansi.Strip(blocks[0])
		if !strings.HasPrefix(plainCommit, "● Task ") || !strings.Contains(plainCommit, "2 turns · 3 tools") {
			t.Fatalf("width=%d unexpected task commit: %q", w, plainCommit)
		}
	}
}

func TestTaskProgressAndSummarySanitizeUntrustedControlChars(t *testing.T) {
	m := NewModel(Config{InitialWidth: 80, InitialHeight: 24, IsDark: true, Lang: i18n.LangEN}, nil)
	m.running = true

	var blocks []string
	maliciousProgress := "turn 1 · \x1b]52;c;ZGF0YQ==\x07\x1b[31mRead\x1b[0m \u202esecret.go\r\nsecond"
	m.applyStreamEvent(runner.Event{
		Kind: runner.EventToolStart,
		Tool: &runner.ToolEvent{CallID: "task-evil", Name: "task", Text: "init"},
	}, &blocks)
	m.applyStreamEvent(runner.Event{
		Kind: runner.EventToolProgress,
		Tool: &runner.ToolEvent{CallID: "task-evil", Name: "task", Text: maliciousProgress},
	}, &blocks)

	activeRaw := m.renderActiveTools(4)
	for _, forbidden := range []string{"\x1b]52", "\x07", "\u202e", "\r"} {
		if strings.Contains(activeRaw, forbidden) {
			t.Fatalf("active task progress leaked untrusted sequence %q in %q", forbidden, activeRaw)
		}
	}

	maliciousSummary := "1 turn · 0.3s · \x1b]8;;https://evil.test\x1b\\click\x1b]8;;\x1b\\ \x1b[31mred\x1b[0m \u202espoof"
	rendered := RenderToolCommit(runner.ToolEvent{
		CallID: "task-evil",
		Name:   "task",
		Status: sessions.ToolOK,
		Text:   maliciousSummary,
	}, 80, NewPalette(true), i18n.For(i18n.LangEN))
	for _, forbidden := range []string{"\x1b]8;;", "\x1b[31mred", "\x07", "\u202e"} {
		if strings.Contains(rendered, forbidden) {
			t.Fatalf("RenderToolCommit leaked untrusted sequence %q in %q", forbidden, rendered)
		}
	}
	if strings.Contains(rendered, "\n") {
		t.Fatalf("sanitized single-line OK task summary must stay one line: %q", rendered)
	}
}

func TestTaskCommitMarkersForOKInterruptedFailedAndPlainMode(t *testing.T) {
	msg := i18n.For(i18n.LangEN)
	for _, plainMode := range []bool{false, true} {
		pal := NewPalette(true)
		pal.Plain = plainMode

		cases := []struct {
			name       string
			status     sessions.ToolTerminalStatus
			text       string
			wantPrefix string
			singleLine bool
		}{
			{
				name:       "ok",
				status:     sessions.ToolOK,
				text:       "2 turns · 1 tool · 0.8s · 420 tok · summarize docs",
				wantPrefix: "● Task ",
				singleLine: true,
			},
			{
				name:       "interrupted",
				status:     sessions.ToolInterrupted,
				text:       "1 turn · 0.2s · scan repo · interrupted",
				wantPrefix: "▸ Task ",
				singleLine: true,
			},
			{
				name:       "failed",
				status:     sessions.ToolFailed,
				text:       "0.1s · check api · failed: unknown provider alias \"evil\"",
				wantPrefix: "✗ Task ",
				singleLine: false,
			},
		}

		for _, tc := range cases {
			for _, w := range []int{40, 80} {
				out := RenderToolCommit(runner.ToolEvent{
					CallID: "c-" + tc.name,
					Name:   "task",
					Status: tc.status,
					Text:   tc.text,
				}, w, pal, msg)
				if tc.singleLine && strings.Contains(out, "\n") {
					t.Fatalf("plain=%v w=%d %s expected single line:\n%s", plainMode, w, tc.name, ansi.Strip(out))
				}
				lines := strings.Split(out, "\n")
				if !strings.HasPrefix(ansi.Strip(lines[0]), tc.wantPrefix) {
					t.Fatalf("plain=%v w=%d %s header = %q, want prefix %q", plainMode, w, tc.name, ansi.Strip(lines[0]), tc.wantPrefix)
				}
				for idx, line := range lines {
					if cw := ansi.StringWidth(line); cw > w {
						t.Fatalf("plain=%v w=%d %s line %d width %d > %d: %q", plainMode, w, tc.name, idx, cw, w, ansi.Strip(line))
					}
				}
			}
		}
	}
}

// P2-3 回归：runner 为空/重复 CallID 分配唯一 UI CallID 后，主屏 Model.activeTools 行数严格按 0->1->2->1->0 迁移。
func TestTaskActiveToolCountTransitionsTwoOneZeroForDisambiguatedCallIDs(t *testing.T) {
	for _, pair := range [][2]string{{"task#1", "task#2"}, {"dup", "dup#1"}} {
		m := NewModel(Config{InitialWidth: 80, InitialHeight: 24, IsDark: true, Lang: i18n.LangEN}, nil)
		m.running = true
		var blocks []string

		m.applyStreamEvent(runner.Event{Kind: runner.EventToolStart, Tool: &runner.ToolEvent{CallID: pair[0], Name: "task", Text: "first"}}, &blocks)
		if len(m.activeTools) != 1 {
			t.Fatalf("pair=%v after start 1 activeTools=%d, want 1", pair, len(m.activeTools))
		}
		m.applyStreamEvent(runner.Event{Kind: runner.EventToolStart, Tool: &runner.ToolEvent{CallID: pair[1], Name: "task", Text: "second"}}, &blocks)
		if len(m.activeTools) != 2 {
			t.Fatalf("pair=%v after start 2 activeTools=%d, want 2", pair, len(m.activeTools))
		}
		m.applyStreamEvent(runner.Event{Kind: runner.EventToolProgress, Tool: &runner.ToolEvent{CallID: pair[0], Name: "task", Text: "turn 1 · first"}}, &blocks)
		m.applyStreamEvent(runner.Event{Kind: runner.EventToolProgress, Tool: &runner.ToolEvent{CallID: pair[1], Name: "task", Text: "turn 1 · second"}}, &blocks)
		if len(m.activeTools) != 2 {
			t.Fatalf("pair=%v after progress activeTools=%d, want 2", pair, len(m.activeTools))
		}
		m.applyStreamEvent(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{CallID: pair[0], Name: "task", Status: sessions.ToolOK, Text: "1 turn · 0.1s · first"}}, &blocks)
		if len(m.activeTools) != 1 {
			t.Fatalf("pair=%v after finish 1 activeTools=%d, want 1", pair, len(m.activeTools))
		}
		m.applyStreamEvent(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{CallID: pair[1], Name: "task", Status: sessions.ToolOK, Text: "1 turn · 0.1s · second"}}, &blocks)
		if len(m.activeTools) != 0 {
			t.Fatalf("pair=%v after finish 2 activeTools=%d, want 0", pair, len(m.activeTools))
		}
		if len(blocks) != 2 {
			t.Fatalf("pair=%v committed blocks=%d, want 2", pair, len(blocks))
		}
	}
}

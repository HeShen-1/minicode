package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

func TestFormatThinkingDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{-10 * time.Millisecond, "0.0s"},
		{400 * time.Millisecond, "0.4s"},
		{1500 * time.Millisecond, "1.5s"},
		{59900 * time.Millisecond, "59.9s"},
		{59960 * time.Millisecond, "1m00s"},
		{62 * time.Second, "1m02s"},
		{3661 * time.Second, "1h01m01s"},
	}
	for _, tc := range cases {
		if got := formatThinkingDuration(tc.d); got != tc.want {
			t.Errorf("formatThinkingDuration(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestLiveThinkingPreviewHeightCapAndSanitization(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	m := NewModel(Options{
		SessionID:     "sess-think",
		ModelName:     "test-model",
		Mode:          permission.ModeDefault,
		Lang:          i18n.LangEN,
		InitialWidth:  40,
		InitialHeight: 16,
		Now:           func() time.Time { return now },
	}, make(chan struct{}))

	m.running = true
	m.turnID = 1

	// 发送含恶意 ANSI/OSC/BiDi 转义的 15 行思考文本。
	var thinkBuf strings.Builder
	thinkBuf.WriteString("\x1b[31mred\x1b[0m\x1b]52;c;ZGF0YQ==\x07\x1b]8;;https://evil.test\x1b\\link\x1b]8;;\x1b\\\u202espoof\n")
	for i := 2; i <= 15; i++ {
		fmt.Fprintf(&thinkBuf, "thought line %02d reasoning detail\n", i)
	}
	m.handleStreamItem(streamItem{
		turnID: 1,
		event:  &runner.Event{Kind: runner.EventThinkingDelta, BlockID: "1/1/1", Text: thinkBuf.String()},
	})
	now = now.Add(1200 * time.Millisecond)

	for _, sz := range [][2]int{{40, 16}, {40, 8}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) > sz[1] {
			t.Fatalf("size %v: View height %d exceeds %d:\n%s", sz, len(lines), sz[1], ansi.Strip(v.Content))
		}
		for idx, l := range lines {
			if cw := ansi.StringWidth(l); cw > sz[0] {
				t.Errorf("size %v line %d width %d > %d: %q", sz, idx, cw, sz[0], ansi.Strip(l))
			}
		}

		// 1) 检查实时思考预览严控 <= 4 行且包含 ▸ Thinking… (1.2s) 与 │ 边线。
		plain := ansi.Strip(v.Content)
		if !strings.Contains(plain, "▸ Thinking… (1.2s)") {
			t.Fatalf("size %v missing live thinking header:\n%s", sz, plain)
		}
		gutterLines := 0
		for _, pl := range strings.Split(plain, "\n") {
			if strings.Contains(pl, "│ ") {
				gutterLines++
			}
		}
		if gutterLines == 0 || gutterLines > 3 {
			t.Fatalf("size %v expected 1..3 thinking gutter lines (max 4 total with header), got %d:\n%s", sz, gutterLines, plain)
		}
	}

	// 2) 校验中文模式标题格式。
	m.setLang(i18n.LangZH)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 16})
	if !strings.Contains(ansi.Strip(m.View().Content), "▸ 思考中… (1.2s)") {
		t.Fatalf("zh live thinking header missing:\n%s", ansi.Strip(m.View().Content))
	}

	// 3) 校验不可信转义序列在原始 View 输出中彻底剥离，不透传给终端。
	m.handleStreamItem(streamItem{
		turnID: 1,
		event: &runner.Event{
			Kind:    runner.EventThinkingDelta,
			BlockID: "1/1/1",
			Text:    "\n\x1b]52;c;YWJj\x07\x1b]8;;https://bad.example\x1b\\badlink\x1b]8;;\x1b\\\x1b[31mINJECT\x1b[0m\u202e",
		},
	})
	rawView := m.View().Content
	for _, forbidden := range []string{"\x1b]52", "\x1b]8;;", "\x1b[31mINJECT", "\x07", "\u202e"} {
		if strings.Contains(rawView, forbidden) {
			t.Fatalf("raw View leaked untrusted thinking sequence %q", forbidden)
		}
	}
	if !strings.Contains(ansi.Strip(rawView), "badlinkINJECT") {
		t.Fatalf("expected sanitized thinking text preserved in preview:\n%s", ansi.Strip(rawView))
	}
}

func TestThinkingFinalizedSingleLineCommitAndClearOnOutcomes(t *testing.T) {
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		m := newTestModel(nil)
		m.setLang(lang)
		m.running = true
		m.turnID = 2

		m.handleStreamItem(streamItem{
			turnID: 2,
			event:  &runner.Event{Kind: runner.EventThinkingDelta, BlockID: "1/1/1", Text: "RAW_SECRET_REASONING_TEXT"},
		})
		if !m.thinking.active {
			t.Fatalf("lang=%s expected active thinking state", lang)
		}

		cmd := m.handleStreamItem(streamItem{
			turnID: 2,
			event: &runner.Event{
				Kind:       runner.EventThinkingFinalized,
				BlockID:    "1/1/1",
				Text:       "RAW_SECRET_REASONING_TEXT",
				DurationMS: 1500,
			},
		})
		if m.thinking.active {
			t.Fatalf("lang=%s thinking preview must clear on EventThinkingFinalized", lang)
		}
		if strings.Contains(ansi.Strip(m.View().Content), "RAW_SECRET_REASONING_TEXT") {
			t.Fatalf("lang=%s View still shows cleared thinking text", lang)
		}
		printed := pumpTestCmd(t, m, cmd)
		wantLine := "▸ thought 1.5s"
		if lang == i18n.LangZH {
			wantLine = "▸ 思考 1.5s"
		}
		if !strings.Contains(printed, wantLine) || strings.Contains(printed, "\n") {
			t.Fatalf("lang=%s finalized thinking commit = %q, want single-line containing %q", lang, printed, wantLine)
		}
		if strings.Contains(printed, "RAW_SECRET_REASONING_TEXT") {
			t.Fatalf("lang=%s finalized scrollback commit leaked raw reasoning: %q", lang, printed)
		}
	}

	// TurnInterrupted / TurnFailed / TurnPermissionDenied 时清除实时思考预览，且绝不提交未定稿思考。
	for _, outcome := range []runner.TurnOutcome{runner.TurnInterrupted, runner.TurnFailed, runner.TurnPermissionDenied} {
		m := newTestModel(nil)
		m.running = true
		m.turnID = 3

		m.handleStreamItem(streamItem{
			turnID: 3,
			event:  &runner.Event{Kind: runner.EventThinkingDelta, BlockID: "1/1/1", Text: "UNFINALIZED_THOUGHT"},
		})
		cmd := m.finishTurn(&runner.TurnResult{SessionID: "sess-1", Outcome: outcome, Err: fmt.Errorf("err")})
		if m.thinking.active {
			t.Fatalf("outcome=%s did not clear thinking preview", outcome)
		}
		if strings.Contains(ansi.Strip(m.View().Content), "UNFINALIZED_THOUGHT") {
			t.Fatalf("outcome=%s View still shows unfinalized thinking", outcome)
		}
		printed := pumpTestCmd(t, m, cmd)
		if strings.Contains(printed, "UNFINALIZED_THOUGHT") || strings.Contains(printed, "thought") {
			t.Fatalf("outcome=%s committed unfinalized thinking to scrollback: %q", outcome, printed)
		}
	}
}

func TestPostCancelThinkingEventsIgnoredInUI(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 4

	m.handleStreamItem(streamItem{
		turnID: 4,
		event:  &runner.Event{Kind: runner.EventThinkingDelta, BlockID: "1/1/1", Text: "before cancel"},
	})
	if !m.thinking.active {
		t.Fatal("expected thinking preview active before cancel")
	}

	m.cancelActiveTurn()
	if m.thinking.active {
		t.Fatal("cancelActiveTurn must immediately clear live thinking preview")
	}

	// 取消后从通道滞留到达的 EventThinkingDelta 与 EventThinkingFinalized 必须被忽略：
	// 不得重新点亮实时思考预览，也不得向 scrollback 提交 ▸ thought。
	cmdDelta := m.handleStreamItem(streamItem{
		turnID: 4,
		event:  &runner.Event{Kind: runner.EventThinkingDelta, BlockID: "1/1/1", Text: "STALE_AFTER_CANCEL"},
	})
	if m.thinking.active || strings.Contains(ansi.Strip(m.View().Content), "STALE_AFTER_CANCEL") {
		t.Fatalf("post-cancel EventThinkingDelta re-populated preview:\n%s", ansi.Strip(m.View().Content))
	}
	_ = pumpTestCmd(t, m, cmdDelta)

	cmdFinal := m.handleStreamItem(streamItem{
		turnID: 4,
		event: &runner.Event{
			Kind:       runner.EventThinkingFinalized,
			BlockID:    "1/1/1",
			Text:       "STALE_AFTER_CANCEL",
			DurationMS: 2300,
		},
	})
	printed := pumpTestCmd(t, m, cmdFinal)
	if strings.Contains(printed, "thought") || strings.Contains(printed, "思考") || strings.Contains(printed, "2.3s") {
		t.Fatalf("post-cancel EventThinkingFinalized committed summary to scrollback: %q", printed)
	}
}

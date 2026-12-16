package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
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

func TestThinkingExpandCtrlOAndSlashCommand(t *testing.T) {
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		m := newTestModel(nil)
		m.setLang(lang)

		// 1) 无思考内容时 Ctrl+O 输出柔和提示，/thinking 打开 3 项交互选择器并预选当前 off 档。
		_, emptyCmd := m.Update(keyPress('o', tea.ModCtrl, ""))
		emptyOut := pumpTestCmd(t, m, emptyCmd)
		if !strings.Contains(emptyOut, m.msg.ThoughtExpandEmpty) {
			t.Fatalf("lang=%s Ctrl+O without thinking = %q, want %q", lang, emptyOut, m.msg.ThoughtExpandEmpty)
		}
		_ = m.handleSlash("/thinking")
		if !m.optionPickerVisible() || m.optionPicker.kind != pickerThinking || len(m.optionPicker.items) != 3 {
			t.Fatalf("lang=%s /thinking expected 3-item picker, got visible=%v kind=%v len=%d", lang, m.optionPickerVisible(), m.optionPicker.kind, len(m.optionPicker.items))
		}
		if sel, ok := m.optionPicker.selectedItem(); !ok || sel.Value != "off" {
			t.Fatalf("lang=%s /thinking default selected = (%+v, %v), want off", lang, sel, ok)
		}
		m.Update(keyPress(tea.KeyEsc, 0, ""))

		// 2) 默认折叠态提交带 Ctrl+O 展开提示，并保留思考正文供 Ctrl+O / /thinking 展开。
		m.running = true
		m.turnID = 10
		cmdFinal := m.handleStreamItem(streamItem{
			turnID: 10,
			event: &runner.Event{
				Kind:       runner.EventThinkingFinalized,
				BlockID:    "1/1/1",
				Text:       "step one: inspect files\nstep two: verify invariants",
				DurationMS: 1500,
			},
		})
		collapsed := pumpTestCmd(t, m, cmdFinal)
		wantHint := "▸ thought 1.5s · Ctrl+O expand"
		wantExpandedHead := "▾ thought 1.5s"
		if lang == i18n.LangZH {
			wantHint = "▸ 思考 1.5s · Ctrl+O 展开"
			wantExpandedHead = "▾ 思考 1.5s"
		}
		if !strings.Contains(collapsed, wantHint) {
			t.Fatalf("lang=%s collapsed commit = %q, want %q", lang, collapsed, wantHint)
		}

		// Ctrl+O 立即展开最近一次思考。
		_, expandCmd := m.Update(keyPress('o', tea.ModCtrl, ""))
		expanded := pumpTestCmd(t, m, expandCmd)
		if !strings.Contains(expanded, wantExpandedHead) || !strings.Contains(expanded, "│ step one: inspect files") || !strings.Contains(expanded, "│ step two: verify invariants") {
			t.Fatalf("lang=%s Ctrl+O expanded output missing expected lines:\n%s", lang, expanded)
		}

		// /thinking（无参）打开选择器，选中首项 expand 后展开最近一次思考。
		_ = m.handleSlash("/thinking")
		m.Update(keyPress(tea.KeyDown, 0, "")) // 从 off(idx 2) 环绕到 expand(idx 0)
		_, expandPickerCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
		slashExpand := pumpTestCmd(t, m, expandPickerCmd)
		if !strings.Contains(slashExpand, wantExpandedHead) || !strings.Contains(slashExpand, "step two: verify invariants") {
			t.Fatalf("lang=%s /thinking picker expand did not expand retained thinking:\n%s", lang, slashExpand)
		}

		// 3) /thinking on 开启自动展开后，下次定稿直接内联提交完整思考块。
		onOut := pumpTestCmd(t, m, m.handleSlash("/thinking on"))
		if !m.expandThinking || !strings.Contains(onOut, m.msg.SlashThinkingOn) {
			t.Fatalf("lang=%s /thinking on failed: expand=%v out=%q", lang, m.expandThinking, onOut)
		}
		autoCmd := m.handleStreamItem(streamItem{
			turnID: 10,
			event: &runner.Event{
				Kind:       runner.EventThinkingFinalized,
				BlockID:    "1/2/1",
				Text:       "auto expanded reasoning line",
				DurationMS: 800,
			},
		})
		autoOut := pumpTestCmd(t, m, autoCmd)
		if !strings.Contains(autoOut, "▾ ") || !strings.Contains(autoOut, "│ auto expanded reasoning line") {
			t.Fatalf("lang=%s /thinking on did not auto-expand finalized thinking:\n%s", lang, autoOut)
		}

		// 4) /thinking off 切回折叠态；非法参数返回用法报错。
		offOut := pumpTestCmd(t, m, m.handleSlash("/thinking off"))
		if m.expandThinking || !strings.Contains(offOut, m.msg.SlashThinkingOff) {
			t.Fatalf("lang=%s /thinking off failed: expand=%v out=%q", lang, m.expandThinking, offOut)
		}
		badOut := pumpTestCmd(t, m, m.handleSlash("/thinking maybe"))
		if !strings.Contains(badOut, m.msg.SlashThinkingUsage) {
			t.Fatalf("lang=%s /thinking invalid arg = %q, want usage", lang, badOut)
		}

		// 5) /new 清空保留的旧思考正文，避免跨会话串台。
		m.running = false
		_ = pumpTestCmd(t, m, m.handleSlash("/new"))
		if m.lastThinkingText != "" {
			t.Fatalf("lang=%s /new did not clear retained thinking: %q", lang, m.lastThinkingText)
		}
	}
}

func TestThinkingExpandedSanitizationAndCtrlOIgnoredDuringApproval(t *testing.T) {
	m := newTestModel(nil)
	m.Update(tea.WindowSizeMsg{Width: 44, Height: 20})
	m.running = true
	m.turnID = 12

	malicious := "\x1b]52;c;ZGF0YQ==\x07\x1b]8;;https://evil.test\x1b\\badlink\x1b]8;;\x1b\\\x1b[31mINJECT\x1b[0m\u202e safe thought text"
	m.expandThinking = true
	cmd := m.handleStreamItem(streamItem{
		turnID: 12,
		event: &runner.Event{
			Kind:       runner.EventThinkingFinalized,
			BlockID:    "1/1/1",
			Text:       malicious,
			DurationMS: 900,
		},
	})
	// 直接检查 RenderThinkingExpanded 原始输出（剥离 ANSI 之前）不含恶意转义，且行宽严控 <= 44。
	raw := RenderThinkingExpanded(malicious, 900, 44, m.pal, m.msg)
	for _, forbidden := range []string{"\x1b]52", "\x1b]8;;", "\x1b[31mINJECT", "\x07", "\u202e"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("RenderThinkingExpanded leaked untrusted sequence %q", forbidden)
		}
	}
	for idx, line := range strings.Split(raw, "\n") {
		if cw := ansi.StringWidth(line); cw > 44 {
			t.Errorf("expanded thinking line %d width %d > 44: %q", idx, cw, ansi.Strip(line))
		}
	}
	if !strings.Contains(ansi.Strip(raw), "badlinkINJECT safe thought text") {
		t.Fatalf("expanded thinking lost sanitized visible text:\n%s", ansi.Strip(raw))
	}
	_ = pumpTestCmd(t, m, cmd)

	// 审批激活期间按 Ctrl+O 必须被安全忽略：绝不展开思考，也不破坏审批焦点或误批。
	replyCh := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{
		turnID: 12,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "sess-1",
				CallID:    "call-o",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"},
			},
			reply: replyCh,
		},
	})
	if m.focus != focusApproval || m.approval == nil {
		t.Fatal("expected focusApproval active")
	}
	_, ctrlOCmd := m.Update(keyPress('o', tea.ModCtrl, ""))
	if ctrlOCmd != nil {
		t.Fatalf("Ctrl+O during approval must be ignored, got cmd output %q", pumpTestCmd(t, m, ctrlOCmd))
	}
	if m.focus != focusApproval || m.approval == nil || m.approval.Resolved {
		t.Fatalf("Ctrl+O altered active approval state: focus=%v approval=%+v", m.focus, m.approval)
	}
	select {
	case resp := <-replyCh:
		t.Fatalf("Ctrl+O resolved approval unexpectedly: %+v", resp)
	default:
	}
}

// 回归 P1-2：/new 或带目标的 /resume 钩子在引擎已完成会话变更后才收到晚到的 Esc 取消，
// 仍须清空旧会话保留的思考正文与用量，防止 Ctrl+O 串会话回放旧思考；失败钩子则保留当前思考。
func TestLateCanceledNewAndResumeHooksClearRetainedThinking(t *testing.T) {
	for _, tc := range []struct {
		name  string
		slash string
		hooks HostHooks
	}{
		{
			name:  "late canceled /new",
			slash: "/new",
			hooks: HostHooks{OnNew: func(context.Context) (string, error) { return "cleared", nil }},
		},
		{
			name:  "late canceled /resume target",
			slash: "/resume sess-old",
			hooks: HostHooks{OnResume: func(context.Context, string) (string, error) { return "resumed", nil }},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newInteractTestModel(nil, tc.hooks, nil)
			m.lastThinkingText = "SECRET_PREVIOUS_SESSION_THOUGHT"
			m.lastThinkingDurMS = 1400
			m.turnUsage = llm.Usage{Input: 100, Output: 50}

			cmd := m.handleSlash(tc.slash)
			if !m.hookBusy {
				t.Fatalf("%s expected hookBusy=true", tc.slash)
			}
			// 钩子在引擎侧成功返回，但结果投递到 Update 前用户触发了 Esc。
			resMsg := cmd()
			m.Update(keyPress(tea.KeyEsc, 0, ""))
			if !m.hookCanceled {
				t.Fatalf("%s expected hookCanceled=true after Esc", tc.slash)
			}

			_, _ = m.Update(resMsg)
			if m.lastThinkingText != "" || m.turnUsage != (llm.Usage{}) {
				t.Fatalf("%s leaked previous session state after late cancel: thinking=%q usage=%+v", tc.slash, m.lastThinkingText, m.turnUsage)
			}
			_, ctrlOCmd := m.Update(keyPress('o', tea.ModCtrl, ""))
			out := pumpTestCmd(t, m, ctrlOCmd)
			if strings.Contains(out, "SECRET_PREVIOUS_SESSION_THOUGHT") || !strings.Contains(out, m.msg.ThoughtExpandEmpty) {
				t.Fatalf("%s Ctrl+O leaked old thinking: %q", tc.slash, out)
			}
		})
	}

	// 失败的 /resume（未切换会话）不得清空当前会话的思考。
	m := newInteractTestModel(nil, HostHooks{
		OnResume: func(context.Context, string) (string, error) { return "", fmt.Errorf("not found") },
	}, nil)
	m.lastThinkingText = "KEEP_CURRENT_THOUGHT"
	m.lastThinkingDurMS = 600
	cmd := m.handleSlash("/resume missing")
	resMsg := cmd()
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	_, _ = m.Update(resMsg)
	if m.lastThinkingText != "KEEP_CURRENT_THOUGHT" {
		t.Fatalf("failed /resume should preserve current retained thinking, got %q", m.lastThinkingText)
	}
}

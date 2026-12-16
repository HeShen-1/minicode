package ui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

type stubRunner struct {
	fn func(ctx context.Context, req runner.TurnRequest, prompt runner.PromptFunc, emit runner.EventFunc) runner.TurnResult
}

func (s stubRunner) RunTurn(ctx context.Context, req runner.TurnRequest, prompt runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
	return s.fn(ctx, req, prompt, emit)
}

func newTestModel(r runner.Runner) *Model {
	if r == nil {
		r = stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
			res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
			emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
			return res
		}}
	}
	return NewModel(Config{
		Runner:        r,
		SessionID:     "sess-1",
		ModelName:     "test-model",
		Mode:          permission.ModeDefault,
		GateID:        "gate-1",
		WorkDir:       "/repo/minicode",
		Lang:          i18n.LangEN,
		InitialWidth:  80,
		InitialHeight: 24,
	}, make(chan struct{}))
}

func keyPress(code rune, mod tea.KeyMod, text string) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{Code: code, Mod: mod, Text: text})
}

func TestPrimaryScreenViewAndResizeBounds(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 1
	// 注入 60 行流式正文，验证底部受控区高度严格受限且不启用 AltScreen。
	var big strings.Builder
	for i := 1; i <= 60; i++ {
		big.WriteString("streaming line with 中文宽字符 and emoji 🚀\n")
	}
	m.streamBuf.WriteString(big.String())

	sizes := [][2]int{{80, 24}, {40, 16}, {120, 30}, {32, 12}, {80, 24}}
	for _, sz := range sizes {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		v := m.View()
		if v.AltScreen {
			t.Fatalf("size %v: AltScreen must be false", sz)
		}
		if v.MouseMode != tea.MouseModeNone {
			t.Fatalf("size %v: MouseMode must be MouseModeNone for native selection", sz)
		}
		lines := strings.Split(v.Content, "\n")
		if len(lines) > sz[1] {
			t.Fatalf("size %v: managed view height %d exceeds terminal height %d", sz, len(lines), sz[1])
		}
		for idx, l := range lines {
			if cw := ansi.StringWidth(l); cw > sz[0] {
				t.Errorf("size %v line %d width %d exceeds %d: %q", sz, idx, cw, sz[0], ansi.Strip(l))
			}
		}
		// 输入提示符在所有尺寸下均保持可见。
		if !strings.Contains(ansi.Strip(v.Content), "›") {
			t.Fatalf("size %v: input prompt disappeared from view:\n%s", sz, ansi.Strip(v.Content))
		}
	}
}

func TestMultilineInputMethods(t *testing.T) {
	m := newTestModel(nil)
	m.input.SetValue("line1")
	m.input.MoveToEnd()

	// 1) Shift+Enter 插入换行
	m.Update(keyPress(tea.KeyEnter, tea.ModShift, ""))
	m.input.InsertString("line2")
	if got := m.input.Value(); got != "line1\nline2" {
		t.Fatalf("Shift+Enter multiline = %q, want %q", got, "line1\nline2")
	}

	// 2) Ctrl+J 插入换行
	m.Update(keyPress('j', tea.ModCtrl, ""))
	m.input.InsertString("line3")
	if got := m.input.Value(); got != "line1\nline2\nline3" {
		t.Fatalf("Ctrl+J multiline = %q, want %q", got, "line1\nline2\nline3")
	}

	// 3) 末尾反斜杠续行兜底
	m.input.InsertString(`\`)
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	m.input.InsertString("line4")
	if got := m.input.Value(); got != "line1\nline2\nline3\nline4" {
		t.Fatalf("backslash continuation = %q, want %q", got, "line1\nline2\nline3\nline4")
	}
}

func TestApprovalPreservesDraftAndIgnoresPaste(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 7
	m.input.SetValue("next message draft 请保留草稿")
	m.input.MoveToEnd()

	replyCh := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{
		turnID: 7,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "sess-1",
				CallID:    "call_bash_42",
				Request: permission.Request{
					Tool:    "run_command",
					Action:  permission.ActionExecute,
					Command: "go test ./internal/ui/...",
				},
				Reason: "Confirm test execution",
			},
			reply: replyCh,
		},
	})

	if m.focus != focusApproval || m.approval == nil {
		t.Fatal("expected focusApproval with active approval state")
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "draft preserved") {
		t.Fatalf("approval view should indicate preserved draft:\n%s", ansi.Strip(m.View().Content))
	}

	// 大段粘贴含 y/s/a/enter 绝不可误触发审批，也不可破坏冻结草稿。
	m.Update(tea.PasteMsg{Content: "y\ns\na\n\nrm -rf /\n"})
	if m.focus != focusApproval || m.approval == nil || m.approval.Resolved {
		t.Fatal("PasteMsg must never approve or dismiss an active permission prompt")
	}
	select {
	case resp := <-replyCh:
		t.Fatalf("unexpected approval response from paste: %+v", resp)
	default:
	}

	// 错配目标（旧调用或旧会话）的 resolve 必须被安全忽略。
	stale := m.approval.Target
	stale.CallID = "call_old_99"
	if m.resolveApproval(stale, permission.OutcomeAllowAlways) {
		t.Fatal("stale approval target must be ignored")
	}

	// 正常按键 's' 选择 Session，审批落槌并原样恢复草稿。
	m.Update(keyPress('s', 0, "s"))
	select {
	case resp := <-replyCh:
		if resp.Decision != permission.OutcomeAllowSession {
			t.Fatalf("decision = %q, want %q", resp.Decision, permission.OutcomeAllowSession)
		}
	default:
		t.Fatal("expected decision on replyCh")
	}
	if m.focus != focusInput || m.approval != nil {
		t.Fatal("expected focusInput after approval resolves")
	}
	if got := m.input.Value(); got != "next message draft 请保留草稿" {
		t.Fatalf("restored draft = %q, want exact verbatim draft", got)
	}
}

func TestApprovalDisablesSessionAlwaysForCompoundCommand(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 3
	replyCh := make(chan permission.AskResponse, 1)

	m.handleStreamItem(streamItem{
		turnID: 3,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "sess-1",
				CallID:    "call_pipe",
				Request: permission.Request{
					Tool:    "run_command",
					Action:  permission.ActionExecute,
					Command: "go test ./... | tee out.log",
				},
			},
			reply: replyCh,
		},
	})

	viewText := ansi.Strip(m.View().Content)
	if strings.Contains(viewText, "[s]") || strings.Contains(viewText, "[a]") {
		t.Fatalf("non-rememberable command should omit [s]/[a] choices:\n%s", viewText)
	}
	if !strings.Contains(viewText, "unavailable") {
		t.Fatalf("expected non-rememberable notice:\n%s", viewText)
	}

	// s 与 a 按键必须无效，不能误发授权。
	m.Update(keyPress('s', 0, "s"))
	m.Update(keyPress('a', 0, "a"))
	if m.approval == nil {
		t.Fatal("s/a should be ignored for non-rememberable command")
	}

	// y 仅本次放行生效。
	m.Update(keyPress('y', 0, "y"))
	if resp := <-replyCh; resp.Decision != permission.OutcomeAllowOnce {
		t.Fatalf("decision = %q, want once", resp.Decision)
	}
}

func TestEscSingleFocusPriority(t *testing.T) {
	m := newTestModel(nil)

	// 优先级 1：先关闭斜杠命令建议，不退出也不报错。
	m.input.SetValue("/la")
	if !m.slashSuggestionsVisible() {
		t.Fatal("expected slash suggestions to be visible for '/la'")
	}
	m.Update(keyPress(tea.KeyEscape, 0, ""))
	if m.slashSuggestionsVisible() {
		t.Fatal("first Esc must dismiss slash suggestions")
	}

	// 优先级 2：审批激活时按 Esc 仅拒绝审批并恢复草稿，不提前取消整轮 ctx。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.running = true
	m.turnID = 5
	m.turnCancel = cancel
	m.input.SetValue("keep draft")
	replyCh := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{
		turnID: 5,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "sess-1",
				CallID:    "call_esc",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "ls"},
			},
			reply: replyCh,
		},
	})

	m.Update(keyPress(tea.KeyEscape, 0, ""))
	if resp := <-replyCh; resp.Decision != permission.OutcomeDeny {
		t.Fatalf("Esc on approval = %q, want deny", resp.Decision)
	}
	if ctx.Err() != nil {
		t.Fatal("Esc dismissing approval must not cancel turn context yet")
	}
	if got := m.input.Value(); got != "keep draft" {
		t.Fatalf("draft after Esc deny = %q, want %q", got, "keep draft")
	}

	// 优先级 3：回到输入焦点且回合运行中时，再次 Esc 立即取消回合 ctx。
	m.Update(keyPress(tea.KeyEscape, 0, ""))
	if ctx.Err() == nil {
		t.Fatal("Esc during active turn must cancel turn context immediately")
	}
}

func TestParallelSameNameToolsCallIDCorrelation(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 9

	m.handleStreamItem(streamItem{turnID: 9, event: &runner.Event{
		Kind: runner.EventToolStart,
		Tool: &runner.ToolEvent{CallID: "read_1", Name: "read_file", Text: "a.go"},
	}})
	m.handleStreamItem(streamItem{turnID: 9, event: &runner.Event{
		Kind: runner.EventToolStart,
		Tool: &runner.ToolEvent{CallID: "read_2", Name: "read_file", Text: "b.go"},
	}})
	m.handleStreamItem(streamItem{turnID: 9, event: &runner.Event{
		Kind: runner.EventToolProgress,
		Tool: &runner.ToolEvent{CallID: "read_2", Name: "read_file", Text: "b.go (50 lines)"},
	}})

	if len(m.activeTools) != 2 || m.activeTools["read_1"].Progress != "a.go" || m.activeTools["read_2"].Progress != "b.go (50 lines)" {
		t.Fatalf("unexpected activeTools state: %+v", m.activeTools)
	}

	// 先完成 read_2，read_1 必须完好留在活跃列表。
	cmd := m.handleStreamItem(streamItem{turnID: 9, event: &runner.Event{
		Kind: runner.EventToolFinish,
		Tool: &runner.ToolEvent{CallID: "read_2", Name: "read_file", Text: "b.go", Status: sessions.ToolOK},
	}})
	if cmd == nil {
		t.Fatal("expected commit command when tool finishes")
	}
	if len(m.activeTools) != 1 || m.activeTools["read_1"] == nil {
		t.Fatalf("read_1 should remain active after read_2 finishes: %+v", m.activeTools)
	}
}

func TestSlashCommandsLangClearAndExit(t *testing.T) {
	cleared := false
	m := newTestModel(nil)
	m.cfg.OnClear = func() { cleared = true }

	// /lang zh 切换中文
	m.handleSlash("/lang zh")
	if m.lang != i18n.LangZH || !strings.Contains(m.input.Placeholder, "输入") {
		t.Fatalf("expected zh language switch, got lang=%q placeholder=%q", m.lang, m.input.Placeholder)
	}

	// /lang bogus 报错不改变当前语言
	m.handleSlash("/lang bogus")
	if m.lang != i18n.LangZH {
		t.Fatalf("invalid /lang should keep current lang zh, got %q", m.lang)
	}

	// /clear 触发 OnClear
	m.handleSlash("/clear")
	if !cleared {
		t.Fatal("/clear should invoke OnClear callback")
	}

	// /exit 返回包含 tea.Quit 的命令序列
	cmd := m.handleSlash("/exit")
	if cmd == nil {
		t.Fatal("/exit should return quit sequence command")
	}
}

func TestOrderedStreamDeliveryNoOutOfOrderCommits(t *testing.T) {
	var mu sync.Mutex
	var events []string
	r := stubRunner{fn: func(ctx context.Context, req runner.TurnRequest, prompt runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: "b1", Text: "STEP-1"})
		_, _ = prompt(ctx, permission.PromptRequest{
			SessionID: req.SessionID,
			CallID:    "c1",
			Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo ok"},
		})
		emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: "b2", Text: "STEP-2"})
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}

	progDone := make(chan struct{})
	defer close(progDone)
	ch, cancel := startTurnStream(context.Background(), progDone, r, 1, runner.TurnRequest{SessionID: "s1", Prompt: "go"})
	defer cancel()

	timeout := time.After(2 * time.Second)
	for {
		select {
		case item, ok := <-ch:
			if !ok {
				goto done
			}
			mu.Lock()
			switch {
			case item.event != nil && item.event.Kind == runner.EventTextFinalized:
				events = append(events, item.event.Text)
			case item.prompt != nil:
				events = append(events, "PROMPT")
				item.prompt.reply <- permission.AskResponse{Decision: permission.OutcomeAllowOnce}
			case item.event != nil && item.event.Kind == runner.EventTurnFinished:
				events = append(events, "DONE")
			}
			mu.Unlock()
		case <-timeout:
			t.Fatal("timed out waiting for ordered stream")
		}
	}
done:
	want := "STEP-1,PROMPT,STEP-2,DONE"
	if got := strings.Join(events, ","); got != want {
		t.Fatalf("stream order = %q, want %q", got, want)
	}
}

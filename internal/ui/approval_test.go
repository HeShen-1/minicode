package ui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

func TestApprovalRejectsMultiRuneExtendedAndRepeatKeys(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 2

	reply1 := make(chan permission.AskResponse, 1)
	reply2 := make(chan permission.AskResponse, 1)
	enqueue := func(callID string, ch chan permission.AskResponse) {
		m.handleStreamItem(streamItem{
			turnID: 2,
			prompt: &promptEnvelope{
				req: permission.PromptRequest{
					SessionID: "sess-1",
					CallID:    callID,
					Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "go test ./..."},
				},
				reply: ch,
			},
		})
	}
	enqueue("call_1", reply1)
	enqueue("call_2", reply2)

	// 1) 多字符 KeyExtended{Text: "enter"} 绝不能触发确认。
	m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyExtended, Text: "enter"}))
	// 2) 长按连发 IsRepeat=true 的 'y' 绝不能触发放行。
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'y', Text: "y", IsRepeat: true}))
	// 3) 多字符 Text="yes" 绝不能触发放行。
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'y', Text: "yes"}))
	// 4) 带 Ctrl 修饰的 Ctrl+Y 绝不能触发放行。
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'y', Mod: tea.ModCtrl}))

	select {
	case resp := <-reply1:
		t.Fatalf("spurious approval on call_1: %+v", resp)
	default:
	}

	// 5) 默认高亮是 Deny（fail-safe）：直接按真实 Enter 拒绝 call_1，不放行。
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if resp := <-reply1; resp.Decision != permission.OutcomeDeny {
		t.Fatalf("default Enter decision = %q, want deny (fail-safe)", resp.Decision)
	}

	// 6) 连续弹窗进入 call_2：连发 IsRepeat=true 的 'y' 依然不能批准 call_2。
	if m.approval == nil || m.approval.Target.CallID != "call_2" {
		t.Fatalf("expected queued call_2 to become active, got %+v", m.approval)
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'y', Text: "y", IsRepeat: true}))
	select {
	case resp := <-reply2:
		t.Fatalf("repeat 'y' approved consecutive prompt call_2: %+v", resp)
	default:
	}

	// 真实单次 'y' 批准 call_2。
	m.Update(keyPress('y', 0, "y"))
	if resp := <-reply2; resp.Decision != permission.OutcomeAllowOnce {
		t.Fatalf("call_2 decision = %q, want once", resp.Decision)
	}
}

func TestConcurrentPromptFuncQueuedAndCancelWakesAll(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 4
	m.input.SetValue("keep-me")

	r1 := make(chan permission.AskResponse, 1)
	r2 := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{turnID: 4, prompt: &promptEnvelope{
		req:   permission.PromptRequest{SessionID: "sess-1", CallID: "c1", Request: permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "cmd1"}},
		reply: r1,
	}})
	m.handleStreamItem(streamItem{turnID: 4, prompt: &promptEnvelope{
		req:   permission.PromptRequest{SessionID: "sess-1", CallID: "c2", Request: permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "cmd2"}},
		reply: r2,
	}})

	if m.approval.Target.CallID != "c1" || len(m.pendingPrompts) != 1 {
		t.Fatalf("expected c1 active and c2 queued; active=%v queued=%d", m.approval.Target.CallID, len(m.pendingPrompts))
	}
	// 第一下 y 只批 c1，绝不串台到 c2。
	m.Update(keyPress('y', 0, "y"))
	if resp := <-r1; resp.Decision != permission.OutcomeAllowOnce {
		t.Fatalf("c1 got %q, want once", resp.Decision)
	}
	select {
	case resp := <-r2:
		t.Fatalf("c2 was cross-approved: %+v", resp)
	default:
	}
	if m.approval == nil || m.approval.Target.CallID != "c2" {
		t.Fatalf("expected c2 promoted to head, got %+v", m.approval)
	}

	// 再入队 c3，然后触发 finishTurn（或取消）：c2 与 c3 都必须收到 Deny 且恢复草稿。
	r3 := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{turnID: 4, prompt: &promptEnvelope{
		req:   permission.PromptRequest{SessionID: "sess-1", CallID: "c3", Request: permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "cmd3"}},
		reply: r3,
	}})
	m.finishTurn(&runner.TurnResult{Outcome: runner.TurnInterrupted})

	for name, ch := range map[string]chan permission.AskResponse{"c2": r2, "c3": r3} {
		select {
		case resp := <-ch:
			if resp.Decision != permission.OutcomeDeny {
				t.Fatalf("%s decision on cancel = %q, want deny", name, resp.Decision)
			}
		default:
			t.Fatalf("%s was stranded on turn cancel", name)
		}
	}
	if m.input.Value() != "keep-me" || m.focus != focusInput {
		t.Fatalf("draft/focus not restored: val=%q focus=%v", m.input.Value(), m.focus)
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
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "go test ./internal/ui/..."},
				Reason:    "Confirm test execution",
			},
			reply: replyCh,
		},
	})

	m.Update(tea.PasteMsg{Content: "y\ns\na\n\nrm -rf /\n"})
	if m.focus != focusApproval || m.approval == nil || m.approval.Resolved {
		t.Fatal("PasteMsg must never approve or dismiss an active permission prompt")
	}

	stale := m.approval.Target
	stale.CallID = "call_old_99"
	if m.resolveApproval(stale, permission.OutcomeAllowAlways) {
		t.Fatal("stale approval target must be ignored")
	}

	m.Update(keyPress('s', 0, "s"))
	if resp := <-replyCh; resp.Decision != permission.OutcomeAllowSession {
		t.Fatalf("decision = %q, want %q", resp.Decision, permission.OutcomeAllowSession)
	}
	if got := m.input.Value(); got != "next message draft 请保留草稿" {
		t.Fatalf("restored draft = %q, want exact verbatim draft", got)
	}
}

func TestApprovalNonRememberableOmitsKeyHintAndDisablesSA(t *testing.T) {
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
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "go test ./... | tee out.log"},
			},
			reply: replyCh,
		},
	})

	viewText := ansi.Strip(m.View().Content)
	if strings.Contains(viewText, "[s]") || strings.Contains(viewText, "[a]") || strings.Contains(viewText, "s session") || strings.Contains(viewText, "a always") {
		t.Fatalf("non-rememberable prompt must omit s/a buttons and key hints:\n%s", viewText)
	}

	m.Update(keyPress('s', 0, "s"))
	m.Update(keyPress('a', 0, "a"))
	if m.approval == nil {
		t.Fatal("s/a should be ignored for non-rememberable command")
	}
	m.Update(keyPress('y', 0, "y"))
	if resp := <-replyCh; resp.Decision != permission.OutcomeAllowOnce {
		t.Fatalf("decision = %q, want once", resp.Decision)
	}
}

func TestEscSingleFocusPriority(t *testing.T) {
	m := newTestModel(nil)
	m.input.SetValue("/la")
	if !m.slashSuggestionsVisible() {
		t.Fatal("expected slash suggestions visible")
	}
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.slashSuggestionsVisible() {
		t.Fatal("first Esc must dismiss slash suggestions")
	}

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

	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if resp := <-replyCh; resp.Decision != permission.OutcomeDeny {
		t.Fatalf("Esc on approval = %q, want deny", resp.Decision)
	}
	if ctx.Err() != nil {
		t.Fatal("Esc dismissing approval must not cancel turn context yet")
	}
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if ctx.Err() == nil {
		t.Fatal("Esc during active turn must cancel turn context immediately")
	}
}

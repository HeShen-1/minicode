package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

func newClockModel(r runner.Runner) (*Model, func(time.Duration)) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	m := newTestModel(r)
	m.now = func() time.Time { return now }
	advance := func(d time.Duration) { now = now.Add(d) }
	return m, advance
}

func TestApprovalRejectsMultiRuneExtendedAndRepeatKeys(t *testing.T) {
	m, advance := newClockModel(nil)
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
	advance(approvalGuardWindow)

	// 1) 多字符 KeyExtended{Text: "enter"} / IsRepeat=true / 多字符 Text / Ctrl+Y 绝不能放行。
	m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyExtended, Text: "enter"}))
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'y', Text: "y", IsRepeat: true}))
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'y', Text: "yes"}))
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'y', Mod: tea.ModCtrl}))

	select {
	case resp := <-reply1:
		t.Fatalf("spurious approval on call_1: %+v", resp)
	default:
	}

	// 2) 默认高亮是 Deny（fail-safe）：直接按真实 Enter 拒绝 call_1，不放行。
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if resp := <-reply1; resp.Decision != permission.OutcomeDeny {
		t.Fatalf("default Enter decision = %q, want deny (fail-safe)", resp.Decision)
	}

	// 3) 连续弹窗进入 call_2：连发 IsRepeat=true 的 'y' 即使过了保护窗口也不能批准 call_2。
	if m.approval == nil || m.approval.Target.CallID != "call_2" {
		t.Fatalf("expected queued call_2 to become active, got %+v", m.approval)
	}
	advance(approvalGuardWindow)
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'y', Text: "y", IsRepeat: true}))
	select {
	case resp := <-reply2:
		t.Fatalf("repeat 'y' approved consecutive prompt call_2: %+v", resp)
	default:
	}

	m.Update(keyPress('y', 0, "y"))
	if resp := <-reply2; resp.Decision != permission.OutcomeAllowOnce {
		t.Fatalf("call_2 decision = %q, want once", resp.Decision)
	}
}

func TestApprovalRepeatGuardAcrossPromotedPrompts(t *testing.T) {
	m, advance := newClockModel(nil)
	m.running = true
	m.turnID = 11

	r1 := make(chan permission.AskResponse, 1)
	r2 := make(chan permission.AskResponse, 1)
	r3 := make(chan permission.AskResponse, 1)
	enqueue := func(id string, ch chan permission.AskResponse) {
		m.handleStreamItem(streamItem{turnID: 11, prompt: &promptEnvelope{
			req:   permission.PromptRequest{SessionID: "sess-1", CallID: id, Request: permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "cmd " + id}},
			reply: ch,
		}})
	}
	enqueue("p1", r1)
	enqueue("p2", r2)
	enqueue("p3", r3)

	// 1) 刚弹出 p1 后 +10ms 按 Enter（即使默认高亮 Deny）也必须忽略，不得误落槌或提前晋升队列。
	advance(10 * time.Millisecond)
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	select {
	case resp := <-r1:
		t.Fatalf("Enter at +10ms must be ignored, got %+v", resp)
	default:
	}
	if m.approval == nil || m.approval.Target.CallID != "p1" {
		t.Fatalf("p1 must remain active after guarded Enter, got %+v", m.approval)
	}

	// 2) 越过初始保护窗（>=150ms）后，用户按住 y：第 1 次（0ms）批准 p1 并立即晋升 p2。
	advance(approvalGuardWindow)
	m.Update(keyPress('y', 0, "y"))
	if resp := <-r1; resp.Decision != permission.OutcomeAllowOnce {
		t.Fatalf("p1 got %q, want once", resp.Decision)
	}
	if m.approval == nil || m.approval.Target.CallID != "p2" {
		t.Fatalf("expected p2 promoted, got %+v", m.approval)
	}

	// 3) 持续按住 y（普通终端 IsRepeat=false，每 50ms 连发一次直至 250ms，跨过 150ms 仍持续滑动抑制）：
	//    p2 绝不可被误批准。
	for _, step := range []time.Duration{50, 50, 50, 50, 50} {
		advance(step * time.Millisecond)
		m.Update(keyPress('y', 0, "y"))
		select {
		case resp := <-r2:
			t.Fatalf("continuously held y slipped through sliding guard on p2: %+v", resp)
		default:
		}
	}
	if m.approval == nil || m.approval.Target.CallID != "p2" {
		t.Fatal("p2 should remain pending while y is continuously held")
	}

	// 4) 真正松键 >=150ms（+160ms -> 410ms）后再有意按 y，p2 正常批准并晋升 p3。
	advance(160 * time.Millisecond)
	m.Update(keyPress('y', 0, "y"))
	if resp := <-r2; resp.Decision != permission.OutcomeAllowOnce {
		t.Fatalf("p2 after real pause got %q, want once", resp.Decision)
	}

	// 5) p3 刚晋升 +0ms，显式拒绝键 d 与 Esc 必须零延迟立即生效。
	if m.approval == nil || m.approval.Target.CallID != "p3" {
		t.Fatalf("expected p3 promoted, got %+v", m.approval)
	}
	m.Update(keyPress('d', 0, "d"))
	if resp := <-r3; resp.Decision != permission.OutcomeDeny {
		t.Fatalf("immediate 'd' at +0ms got %q, want deny", resp.Decision)
	}
}

func TestBufferedPromptDeniedAfterCancelAndSelectRace(t *testing.T) {
	// 1) 回合取消后，通道里已缓冲的同 turnID 问询必须直接拒绝且绝不弹出审批条。
	m, _ := newClockModel(nil)
	m.running = true
	m.turnID = 12
	m.turnCh = make(chan streamItem)
	m.cancelActiveTurn()

	bufferedReply := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{
		turnID: 12,
		prompt: &promptEnvelope{
			req:   permission.PromptRequest{SessionID: "sess-1", CallID: "late_buffered", Request: permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "ls"}},
			reply: bufferedReply,
		},
	})
	if m.approval != nil || m.focus != focusInput {
		t.Fatalf("buffered prompt after cancel must not reopen approval UI (approval=%v focus=%v)", m.approval, m.focus)
	}
	select {
	case resp := <-bufferedReply:
		if resp.Decision != permission.OutcomeDeny {
			t.Fatalf("buffered prompt decision = %q, want deny", resp.Decision)
		}
	default:
		t.Fatal("buffered prompt reply was not immediately denied")
	}

	// 2) startTurnStream 的 promptFn：当 replyCh 与 turnCtx.Done() 同时就绪时，必须恒返回 Deny + err。
	for iter := 0; iter < 30; iter++ {
		turnDone := make(chan struct{})
		gotCh := make(chan struct {
			resp permission.AskResponse
			err  error
		}, 1)

		parentCtx, parentCancel := context.WithCancel(context.Background())
		progDone := make(chan struct{})
		r := stubRunner{fn: func(ctx context.Context, req runner.TurnRequest, prompt runner.PromptFunc, _ runner.EventFunc) runner.TurnResult {
			resp, err := prompt(ctx, permission.PromptRequest{
				SessionID: req.SessionID,
				CallID:    "race",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"},
			})
			gotCh <- struct {
				resp permission.AskResponse
				err  error
			}{resp: resp, err: err}
			close(turnDone)
			return runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted}
		}}
		ch, turnCancel := startTurnStream(parentCtx, progDone, r, 1, runner.TurnRequest{SessionID: "s1", Prompt: "go"})
		item := <-ch
		if item.prompt == nil {
			t.Fatal("expected prompt item")
		}
		// 先取消上下文，再向 replyCh 预塞 AllowOnce：哪怕 select 选到 replyCh 也必须返回 Deny。
		parentCancel()
		item.prompt.reply <- permission.AskResponse{Decision: permission.OutcomeAllowOnce}

		res := <-gotCh
		turnCancel()
		<-turnDone
		close(progDone)
		if res.resp.Decision != permission.OutcomeDeny || !errors.Is(res.err, context.Canceled) {
			t.Fatalf("iter %d: canceled promptFn returned (%q, %v), want (deny, context.Canceled)", iter, res.resp.Decision, res.err)
		}
	}
}

func TestConcurrentPromptFuncQueuedAndCancelWakesAll(t *testing.T) {
	m, advance := newClockModel(nil)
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
	advance(approvalGuardWindow)

	m.Update(keyPress('y', 0, "y"))
	if resp := <-r1; resp.Decision != permission.OutcomeAllowOnce {
		t.Fatalf("c1 got %q, want once", resp.Decision)
	}
	select {
	case resp := <-r2:
		t.Fatalf("c2 was cross-approved: %+v", resp)
	default:
	}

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
	m, advance := newClockModel(nil)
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
	advance(approvalGuardWindow)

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
	m, advance := newClockModel(nil)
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
	advance(approvalGuardWindow)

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
	m, _ := newClockModel(nil)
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

	// 即使在 +0ms 保护窗口内，Esc 拒绝也必须立即生效，且不取消回合 ctx。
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

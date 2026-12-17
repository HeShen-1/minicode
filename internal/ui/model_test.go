package ui

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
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

func TestPrimaryScreenViewAndNarrowShortBudgets(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 1
	// 塞入 60 行流式文本 + 5 个并发工具 + 3 行草稿，测极端窄矮屏不越界。
	for i := 1; i <= 60; i++ {
		m.appendStreamDelta("blk", "streaming line with 中文宽字符 and emoji 🚀\n")
	}
	for i := 1; i <= 5; i++ {
		m.upsertActiveTool(fmt.Sprintf("t%d", i), "run_command", fmt.Sprintf("step %d", i))
	}
	m.input.SetValue("line1\nline2\nline3")

	for _, sz := range [][2]int{{80, 24}, {40, 16}, {40, 10}, {40, 8}, {120, 30}, {80, 24}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		v := m.View()
		if v.AltScreen {
			t.Fatalf("size %v: AltScreen must be false", sz)
		}
		if v.MouseMode != tea.MouseModeNone {
			t.Fatalf("size %v: MouseMode must be MouseModeNone", sz)
		}
		lines := strings.Split(v.Content, "\n")
		if len(lines) > sz[1] {
			t.Fatalf("size %v: View height %d exceeds viewport %d:\n%s", sz, len(lines), sz[1], ansi.Strip(v.Content))
		}
		for idx, l := range lines {
			if cw := ansi.StringWidth(l); cw > sz[0] {
				t.Errorf("size %v line %d width %d exceeds %d: %q", sz, idx, cw, sz[0], ansi.Strip(l))
			}
		}
	}

	// 审批带长 Diff 时在 40x16 / 40x10 / 40x8 下同样严格 <= height，且目标与全部按钮完整可见。
	replyCh := make(chan permission.AskResponse, 1)
	var diffBuf strings.Builder
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&diffBuf, "+added line %02d\n-removed line %02d\n", i, i)
	}
	m.handleStreamItem(streamItem{
		turnID: 1,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "sess-1",
				CallID:    "call_budget",
				Request: permission.Request{
					Tool:    "run_command",
					Action:  permission.ActionExecute,
					Command: "go test ./internal/ui",
					Diff:    diffBuf.String(),
				},
				Reason: "Run tests",
			},
			reply: replyCh,
		},
	})

	for _, sz := range [][2]int{{40, 16}, {40, 10}, {40, 8}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) > sz[1] {
			t.Fatalf("approval size %v: View height %d > %d:\n%s", sz, len(lines), sz[1], ansi.Strip(v.Content))
		}
		plain := ansi.Strip(v.Content)
		for _, mustSee := range []string{"go test ./internal/ui", "[n]", "[y]", "[s]", "[a]"} {
			if !strings.Contains(plain, mustSee) {
				t.Fatalf("approval size %v hid critical element %q:\n%s", sz, mustSee, plain)
			}
		}
	}
}

func TestInterleavedStreamingBlockIDsNoPrematureOrDuplicateCommit(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 6
	m.turnCh = make(chan streamItem)

	// ΔA, ΔB 交错到达：切换 BlockID 时绝不提前提交 A。
	cmdA := m.handleStreamItem(streamItem{turnID: 6, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "A", Text: "alpha-part"}})
	cmdB := m.handleStreamItem(streamItem{turnID: 6, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "B", Text: "beta-part"}})
	if cmdA == nil || cmdB == nil {
		t.Fatal("expected listener cmd")
	}
	if len(m.streamBlocks) != 2 || m.streamBlocks["A"].String() != "alpha-part" || m.streamBlocks["B"].String() != "beta-part" {
		t.Fatalf("expected both A and B active, got %+v", m.streamBlocks)
	}

	// FinalA 仅删除 A，绝不抹掉 B 的流式预览。
	m.handleStreamItem(streamItem{turnID: 6, event: &runner.Event{Kind: runner.EventTextFinalized, BlockID: "A", Text: "alpha-final"}})
	if _, ok := m.streamBlocks["A"]; ok {
		t.Fatal("block A should be removed after FinalA")
	}
	if sb := m.streamBlocks["B"]; sb == nil || sb.String() != "beta-part" {
		t.Fatalf("block B was wiped by FinalA: %+v", m.streamBlocks)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "beta-part") {
		t.Fatalf("View should still show active block B preview:\n%s", ansi.Strip(m.View().Content))
	}

	// FinalB 删除 B。
	m.handleStreamItem(streamItem{turnID: 6, event: &runner.Event{Kind: runner.EventTextFinalized, BlockID: "B", Text: "beta-final"}})
	if len(m.streamBlocks) != 0 || len(m.streamOrder) != 0 {
		t.Fatalf("expected empty streamBlocks after FinalB, got %+v", m.streamBlocks)
	}
}

func TestFinishTurnSkipsUnfinalizedBlocksOnInterrupt(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 10
	m.turnCh = make(chan streamItem)

	// ΔA -> FinalA -> ΔB -> TurnInterrupted + done：只提交已定稿的 A，绝不把未定稿草稿 B 写入 scrollback。
	m.handleStreamItem(streamItem{turnID: 10, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "A", Text: "part-A"}})
	finalCmd := m.handleStreamItem(streamItem{turnID: 10, event: &runner.Event{Kind: runner.EventTextFinalized, BlockID: "A", Text: "FINAL-A"}})
	if finalCmd == nil {
		t.Fatal("expected print sequence for FinalA")
	}
	m.handleStreamItem(streamItem{turnID: 10, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "B", Text: "UNFINALIZED-DRAFT-B"}})

	evCmd := m.handleStreamItem(streamItem{turnID: 10, event: &runner.Event{
		Kind:   runner.EventTurnInterrupted,
		Result: &runner.TurnResult{Outcome: runner.TurnInterrupted},
	}})
	if evCmd == nil {
		t.Fatal("expected wait cmd after EventTurnInterrupted before RunTurn returns")
	}
	if !m.running {
		t.Fatal("m.running must remain true until RunTurn returns done")
	}
	interruptCmd := m.handleStreamItem(streamItem{turnID: 10, done: &runner.TurnResult{Outcome: runner.TurnInterrupted}})
	if interruptCmd == nil {
		t.Fatal("expected interrupted footer print cmd")
	}
	printed := ansi.Strip(fmt.Sprint(interruptCmd()))
	if strings.Contains(printed, "UNFINALIZED-DRAFT-B") {
		t.Fatalf("TurnInterrupted must NOT commit unfinalized block B to scrollback: %q", printed)
	}
	if !strings.Contains(printed, "Turn interrupted.") {
		t.Fatalf("expected interrupted footer, got: %q", printed)
	}
	if len(m.streamBlocks) != 0 || len(m.streamOrder) != 0 {
		t.Fatalf("expected streamBlocks cleared after interrupt, got %+v", m.streamBlocks)
	}
}

func TestEnterWhileBusyQueuesOnceAndPreservesBlockedDraft(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 8

	// 1) 运行中首次非斜杠 Enter 排队 1 条后续消息，并在底部视图展示排队提示。
	m.input.SetValue("first follow-up")
	m.input.MoveToEnd()
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if m.queuedPrompt != "first follow-up" {
		t.Fatalf("expected queuedPrompt=%q, got %q", "first follow-up", m.queuedPrompt)
	}
	if got := m.input.Value(); got != "" {
		t.Fatalf("expected input cleared after queuing, got %q", got)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "queued: first follow-up") {
		t.Fatalf("View should show queued indicator:\n%s", ansi.Strip(m.View().Content))
	}

	// 2) 已有排队消息时，再次非斜杠 Enter 必须原样保留草稿，不得覆盖已排队文本或抹掉新草稿。
	m.input.SetValue("second draft kept")
	m.input.MoveToEnd()
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if m.queuedPrompt != "first follow-up" || m.input.Value() != "second draft kept" {
		t.Fatalf("second Enter while queue full altered state: queued=%q input=%q", m.queuedPrompt, m.input.Value())
	}

	// 3) 运行中 /clear 被拒时同样不可清空草稿。
	m.input.SetValue("/clear")
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if got := m.input.Value(); got != "/clear" {
		t.Fatalf("blocked /clear while busy wiped input: got %q", got)
	}
}

func TestMultilineInputMethods(t *testing.T) {
	m := newTestModel(nil)
	m.input.SetValue("line1")
	m.input.MoveToEnd()

	m.Update(keyPress(tea.KeyEnter, tea.ModShift, ""))
	m.input.InsertString("line2")
	if got := m.input.Value(); got != "line1\nline2" {
		t.Fatalf("Shift+Enter multiline = %q, want %q", got, "line1\nline2")
	}

	m.Update(keyPress('j', tea.ModCtrl, ""))
	m.input.InsertString("line3")
	if got := m.input.Value(); got != "line1\nline2\nline3" {
		t.Fatalf("Ctrl+J multiline = %q, want %q", got, "line1\nline2\nline3")
	}

	m.input.InsertString(`\`)
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	m.input.InsertString("line4")
	if got := m.input.Value(); got != "line1\nline2\nline3\nline4" {
		t.Fatalf("backslash continuation = %q, want %q", got, "line1\nline2\nline3\nline4")
	}
}

func TestSlashCommandsClearWordingAndLangRemoved(t *testing.T) {
	cleared := false
	m := newTestModel(nil)
	m.setLang(i18n.LangZH)
	m.cfg.OnClear = func() { cleared = true }

	if cmd := m.handleSlash("/lang en"); cmd == nil || !strings.Contains(fmt.Sprint(cmd()), "未知命令") {
		t.Fatalf("/lang must report unknown command")
	}
	if m.lang != i18n.LangZH {
		t.Fatalf("removed /lang mutated lang to %q", m.lang)
	}

	// 仅挂 OnClear（未挂 OnResetSession）不得虚报“已清除授权”。
	cmd := m.handleSlash("/clear")
	if !cleared || cmd == nil {
		t.Fatal("/clear should invoke OnClear")
	}
	msg := fmt.Sprint(cmd())
	if strings.Contains(msg, "授权") || strings.Contains(msg, "grants") {
		t.Fatalf("OnClear-only should not claim grants reset: %q", msg)
	}

	// 挂 OnResetSession 才报告已重置会话授权。
	resetCalled := false
	m.cfg.OnResetSession = func() { resetCalled = true }
	cmd2 := m.handleSlash("/new")
	if !resetCalled || cmd2 == nil {
		t.Fatal("/new should invoke OnResetSession")
	}
	if !strings.Contains(fmt.Sprint(cmd2()), "授权") {
		t.Fatalf("OnResetSession should report grants reset: %q", fmt.Sprint(cmd2()))
	}
}

func TestParallelSameNameToolsAndOrderedStream(t *testing.T) {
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
		Kind: runner.EventToolFinish,
		Tool: &runner.ToolEvent{CallID: "read_2", Name: "read_file", Text: "b.go", Status: sessions.ToolOK},
	}})
	if len(m.activeTools) != 1 || m.activeTools["read_1"] == nil {
		t.Fatalf("read_1 should stay active after read_2 finishes: %+v", m.activeTools)
	}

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
	if got := strings.Join(events, ","); got != "STEP-1,PROMPT,STEP-2,DONE" {
		t.Fatalf("stream order = %q", got)
	}
}

func TestViewHairlineDividerBottomBarAndToolBreathingLine(t *testing.T) {
	m := newTestModel(nil)
	m.turnUsage = llm.Usage{Input: 1240, Output: 380}

	for _, w := range []int{80, 40} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 16})
		plain := ansi.Strip(m.View().Content)
		lines := strings.Split(plain, "\n")
		if !strings.Contains(plain, strings.Repeat("─", w)) {
			t.Fatalf("width %d missing full-width hairline divider:\n%s", w, plain)
		}
		last := lines[len(lines)-1]
		if !strings.Contains(last, "default") || !strings.Contains(last, "en") {
			t.Fatalf("width %d bottom status+hints bar missing expected metadata: %q", w, last)
		}
		if w == 80 && (!strings.Contains(last, "1240/380 tok") || !strings.Contains(last, "Enter send")) {
			t.Fatalf("width 80 bottom bar should merge tokens and key hints on 1 line, got %q", last)
		}
		if cw := ansi.StringWidth(last); cw > w {
			t.Fatalf("width %d bottom bar exceeded width (%d): %q", w, cw, last)
		}
	}

	// 验证定稿正文与随后工具块之间自动插入 1 个呼吸空行。
	m.running = true
	m.turnID = 20
	m.turnCh = make(chan streamItem)
	m.handleStreamItem(streamItem{turnID: 20, event: &runner.Event{Kind: runner.EventTextFinalized, BlockID: "p1", Text: "prose block"}})
	toolCmd := m.handleStreamItem(streamItem{turnID: 20, event: &runner.Event{
		Kind: runner.EventToolFinish,
		Tool: &runner.ToolEvent{CallID: "t1", Name: "read_file", Text: "a.go", Status: sessions.ToolOK},
	}})
	if toolCmd == nil {
		t.Fatal("expected print command for tool block")
	}
	rv := reflect.ValueOf(toolCmd())
	if rv.Kind() != reflect.Slice || rv.Len() == 0 {
		t.Fatalf("expected non-empty sequence slice from EventToolFinish, got %v", rv.Kind())
	}
	firstCmd := rv.Index(0).Interface().(tea.Cmd)
	printed := ansi.Strip(fmt.Sprint(firstCmd()))
	if !strings.Contains(printed, "\n● Read a.go") {
		t.Fatalf("expected leading blank line separating prose and subsequent tool block, got %q", printed)
	}
}

func TestBusyQueueAutoDispatchesOnTurnOKAndRestoresOnCancelOrFail(t *testing.T) {
	dispatched := make(chan string, 4)
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		dispatched <- req.Prompt
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}
	m := newTestModel(r)
	m.running = true
	m.turnID = 1
	m.queuedPrompt = "follow-up turn"

	// TurnOK 完成时自动派发排队的 follow-up 回合。
	cmd := m.finishTurn(&runner.TurnResult{SessionID: "sess-1", Outcome: runner.TurnOK})
	if cmd == nil {
		t.Fatal("expected auto-dispatch cmd when queued prompt exists on TurnOK")
	}
	if m.queuedPrompt != "" || !m.running || m.turnID != 2 {
		t.Fatalf("expected queued prompt dispatched as turn 2, running=%v turnID=%d queued=%q", m.running, m.turnID, m.queuedPrompt)
	}
	select {
	case got := <-dispatched:
		if got != "follow-up turn" {
			t.Fatalf("dispatched = %q, want %q", got, "follow-up turn")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auto-dispatched queued turn")
	}

	// Esc 中断运行期回合时，把排队文本无损恢复到输入框，绝不丢失字符。
	_, cancel := context.WithCancel(context.Background())
	m.turnCancel = cancel
	m.input.SetValue("steer @internal/ui/model.go carefully")
	m.input.MoveToEnd()
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if m.queuedPrompt != "steer @internal/ui/model.go carefully" || m.input.Value() != "" {
		t.Fatalf("expected queued steering prompt, got queued=%q input=%q", m.queuedPrompt, m.input.Value())
	}
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.queuedPrompt != "" || m.input.Value() != "steer @internal/ui/model.go carefully" {
		t.Fatalf("Esc did not restore queued prompt verbatim: queued=%q input=%q", m.queuedPrompt, m.input.Value())
	}
	m.finishTurn(&runner.TurnResult{Outcome: runner.TurnInterrupted})
	if m.input.Value() != "steer @internal/ui/model.go carefully" {
		t.Fatalf("finishTurn(TurnInterrupted) altered restored input: %q", m.input.Value())
	}

	// 回合失败或权限被拒时同样恢复排队文本。
	m.running = true
	m.turnID = 3
	m.turnEnded = false
	m.turnCanceled = false
	m.queuedPrompt = "retry after fail"
	m.input.Reset()
	m.finishTurn(&runner.TurnResult{Outcome: runner.TurnFailed, Err: fmt.Errorf("boom")})
	if m.queuedPrompt != "" || m.input.Value() != "retry after fail" {
		t.Fatalf("TurnFailed did not restore queued prompt: queued=%q input=%q", m.queuedPrompt, m.input.Value())
	}
}

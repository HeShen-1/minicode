package ui

import (
	"context"
	"errors"
	"fmt"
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
)

// TestP1WaitForRunTurnReturnBeforeQueuedTurnAndNew 验证即使 EventTurnFinished 已发出，
// 在 RunTurn 真正返回前 m.running 保持为 true，绝不提前启动排队回合或放行 /new。
func TestP1WaitForRunTurnReturnBeforeQueuedTurnAndNew(t *testing.T) {
	allowReturn := make(chan struct{})
	var mu sync.Mutex
	var prompts []string
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		mu.Lock()
		prompts = append(prompts, req.Prompt)
		turnIdx := len(prompts)
		mu.Unlock()
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		if turnIdx == 1 {
			<-allowReturn
		}
		return res
	}}

	newCalled := false
	m := newInteractTestModel(nil, HostHooks{
		OnNew: func(context.Context) (string, error) {
			newCalled = true
			return "new ok", nil
		},
	}, r)

	// 手动用 startTurnStream 跑第 1 轮，排队第 2 轮提示词。
	m.running = true
	m.turnID = 1
	ch, cancel := startTurnStream(context.Background(), m.progDone, r, 1, runner.TurnRequest{SessionID: "sess-1", Prompt: "turn-1"})
	defer cancel()
	m.turnCh = ch
	m.turnCancel = cancel
	m.queuedPrompt = "turn-2"

	// 消费 EventTurnFinished（RunTurn 此时仍阻塞在 allowReturn 上）。
	evItem := <-ch
	if evItem.event == nil || evItem.event.Kind != runner.EventTurnFinished {
		t.Fatalf("expected EventTurnFinished first, got %+v", evItem)
	}
	m.handleStreamItem(evItem)

	if !m.running {
		t.Fatal("m.running cleared before RunTurn returned")
	}
	if m.queuedPrompt != "turn-2" {
		t.Fatalf("queuedPrompt dispatched prematurely before RunTurn returned: %q", m.queuedPrompt)
	}
	// /new 在 RunTurn 尚未返回前必须被拦住。
	blockedOut := pumpTestCmd(t, m, m.handleSlash("/new"))
	if newCalled || !strings.Contains(blockedOut, m.msg.SlashBusyBlocked) {
		t.Fatalf("/new should be blocked until RunTurn returns: called=%v out=%q", newCalled, blockedOut)
	}

	// 放行 RunTurn 返回 -> 收到 item.done -> m.running 清零并自动派发 turn-2。
	close(allowReturn)
	doneItem := <-ch
	if doneItem.done == nil {
		t.Fatalf("expected done item after RunTurn returned, got %+v", doneItem)
	}
	m.handleStreamItem(doneItem)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(prompts)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotPrompts := append([]string(nil), prompts...)
	mu.Unlock()
	if len(gotPrompts) != 2 || gotPrompts[1] != "turn-2" {
		t.Fatalf("expected turn-2 dispatched only after RunTurn return, got %v", gotPrompts)
	}
}

// TestP1AtPickerLogicalCursorAfterWrappedCJK 验证前置 CJK 文本在窄屏折行后，
// 接受 @file 补全仍能把光标精确落在 @selected/path 末尾（而非错位到上一视觉行）。
func TestP1AtPickerLogicalCursorAfterWrappedCJK(t *testing.T) {
	files := []string{"internal/ui/model.go", "internal/agent/agent.go"}

	cases := []struct {
		name string
		init string
		want string
	}{
		{
			name: "wrapped CJK on prior line",
			init: "这是一段很长的中文描述会在三十列终端自动折行成好几行\n请查看 @mod",
			want: "这是一段很长的中文描述会在三十列终端自动折行成好几行\n请查看 @internal/ui/model.go:10-20",
		},
		{
			name: "wrapped CJK on same line before @",
			init: "这是一段很长的中文描述会在三十列终端自动折行并紧跟 @mod",
			want: "这是一段很长的中文描述会在三十列终端自动折行并紧跟 @internal/ui/model.go:10-20",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newInteractTestModel(files, HostHooks{}, nil)
			m.Update(tea.WindowSizeMsg{Width: 30, Height: 24})
			m.input.SetValue(tc.init)
			m.input.MoveToEnd()
			syncAtPickerForTest(t, m)
			if !m.atPickerVisible() {
				t.Fatalf("expected picker visible for %q", tc.init)
			}
			m.Update(keyPress(tea.KeyTab, 0, ""))
			m.input.InsertString(":10-20")
			if got := m.input.Value(); got != tc.want {
				t.Fatalf("got %q\nwant %q", got, tc.want)
			}
		})
	}
}

// TestP1AtPickerScrollWindowOnShort40x8Terminal 验证在 40x8 矮屏下向下移动选中项时，
// 滚动窗口随之推进，当前选中项始终可见于 View() 且总高度绝不超过 m.height。
func TestP1AtPickerScrollWindowOnShort40x8Terminal(t *testing.T) {
	files := make([]string, 10)
	for i := 0; i < 10; i++ {
		files[i] = fmt.Sprintf("pkg/file_%02d.go", i+1)
	}
	m := newInteractTestModel(files, HostHooks{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 8})
	m.input.SetValue("@file")
	m.input.MoveToEnd()
	syncAtPickerForTest(t, m)

	for step := 0; step < 7; step++ {
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) > 8 {
			t.Fatalf("step %d: View height %d > 8:\n%s", step, len(lines), ansi.Strip(v.Content))
		}
		wantSelected := fmt.Sprintf("▸ pkg/file_%02d.go", step+1)
		plain := ansi.Strip(v.Content)
		if !strings.Contains(plain, wantSelected) {
			t.Fatalf("step %d: selected item %q clipped off-screen:\n%s", step, wantSelected, plain)
		}
		m.Update(keyPress(tea.KeyDown, 0, ""))
	}

	// 第 8 项（index 7 -> file_08.go）此时处于可见窗口内，按 Tab 必须准确接受。
	m.Update(keyPress(tea.KeyTab, 0, ""))
	if got := m.input.Value(); got != "@pkg/file_08.go" {
		t.Fatalf("after Tab at 40x8 got %q, want %q", got, "@pkg/file_08.go")
	}
}

// TestP1RestoreQueuedPromptNeverDropsLargeDraft 验证排队消息与 10,000 行大草稿合并超出
// textarea 行上限时，绝不静默丢弃任意一侧的文本。
func TestP1RestoreQueuedPromptNeverDropsLargeDraft(t *testing.T) {
	m := newInteractTestModel(nil, HostHooks{}, nil)
	huge := strings.Repeat("line\n", 9999) + "tail"
	m.input.SetValue(huge)
	if m.input.Value() != huge {
		t.Fatalf("setup failed: 10000-line draft truncated")
	}
	queued := "queued-1\nqueued-2\nqueued-3"
	m.queuedPrompt = queued

	m.restoreQueuedPrompt()
	if m.input.Value() != huge {
		t.Fatalf("large draft mutated/truncated on overflow restore: len=%d want=%d", len(m.input.Value()), len(huge))
	}
	if m.queuedPrompt != queued {
		t.Fatalf("queuedPrompt lost on overflow restore: got %q, want %q", m.queuedPrompt, queued)
	}
	if !m.queueOverflowWarn {
		t.Fatal("expected queueOverflowWarn set when combined draft exceeds textarea line cap")
	}

	// 正常尺寸合并必须无损拼回输入框并清空 queuedPrompt。
	m2 := newInteractTestModel(nil, HostHooks{}, nil)
	m2.input.SetValue("current-draft")
	m2.queuedPrompt = "restored-queued"
	m2.restoreQueuedPrompt()
	if m2.queuedPrompt != "" || m2.input.Value() != "restored-queued\ncurrent-draft" {
		t.Fatalf("normal restore failed: queued=%q input=%q", m2.queuedPrompt, m2.input.Value())
	}
}

// TestP1AsyncHostHooksAndListFilesNonBlockingWithEscCancel 验证 HostHooks 与 ListFiles
// 均异步执行（不阻塞 Update），且按 Esc 会立刻取消各自派生出的 ctx。
func TestP1AsyncHostHooksAndListFilesNonBlockingWithEscCancel(t *testing.T) {
	hookStarted := make(chan struct{}, 1)
	hookCanceled := make(chan error, 1)
	listStarted := make(chan struct{}, 1)
	listCanceled := make(chan error, 1)

	m := NewModel(Options{
		Runner: stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, _ runner.EventFunc) runner.TurnResult {
			return runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		}},
		ModelName:     "test-model",
		InitialWidth:  80,
		InitialHeight: 24,
		ListFiles: func(ctx context.Context) ([]string, error) {
			select {
			case listStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			listCanceled <- ctx.Err()
			return nil, ctx.Err()
		},
		Hooks: HostHooks{
			OnCompact: func(ctx context.Context) (string, error) {
				select {
				case hookStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				hookCanceled <- ctx.Err()
				return "", ctx.Err()
			},
		},
	}, make(chan struct{}))

	// 1) /compact 必须立刻返回 tea.Cmd 而不阻塞 Update，按 Esc 立刻取消 hook ctx。
	m.input.SetValue("/compact")
	m.input.MoveToEnd()
	_, cmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	if !m.hookBusy || cmd == nil {
		t.Fatalf("expected hookBusy=true and non-nil async cmd, hookBusy=%v cmd=%v", m.hookBusy, cmd)
	}
	hookDone := make(chan tea.Msg, 1)
	go func() { hookDone <- cmd() }()
	<-hookStarted
	_, escCmd := m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.hookBusy || escCmd == nil {
		t.Fatalf("Esc must cancel active hook immediately: hookBusy=%v", m.hookBusy)
	}
	select {
	case err := <-hookCanceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("hook ctx.Err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Esc did not cancel async HostHook ctx")
	}
	// 迟到的 hookResultMsg 不得覆盖状态。
	if msg := <-hookDone; msg != nil {
		m.Update(msg)
	}

	// 2) 输入 @ 触发异步 ListFiles，Update 立即返回，按 Esc 立刻取消 ListFiles ctx。
	_, atCmd := m.Update(keyPress('@', 0, "@"))
	if atCmd == nil {
		t.Fatal("expected async ListFiles cmd on @")
	}
	listDone := make(chan tea.Msg, 1)
	go func() { listDone <- atCmd() }()
	<-listStarted
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	select {
	case err := <-listCanceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("listFiles ctx.Err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Esc did not cancel async ListFiles ctx")
	}
	if msg := <-listDone; msg != nil {
		m.Update(msg)
	}
}

// TestP2NewErrorPreservesUsageAndNarrow40ColBottomBar 验证 /new 失败不清空用量，
// 且 40 列窄屏底部状态栏保留完整的模式与语言标识。
func TestP2NewErrorPreservesUsageAndNarrow40ColBottomBar(t *testing.T) {
	failNew := true
	m := newInteractTestModel(nil, HostHooks{
		OnNew: func(context.Context) (string, error) {
			if failNew {
				return "", errors.New("reset failed")
			}
			return "reset ok", nil
		},
	}, nil)
	m.turnUsage = llm.Usage{Input: 1240, Output: 380}

	pumpTestCmd(t, m, m.handleSlash("/new"))
	if m.turnUsage.Input != 1240 || m.turnUsage.Output != 380 {
		t.Fatalf("failed /new wiped turnUsage: %+v", m.turnUsage)
	}
	failNew = false
	pumpTestCmd(t, m, m.handleSlash("/new"))
	if m.turnUsage.Input != 0 || m.turnUsage.Output != 0 {
		t.Fatalf("successful /new did not clear turnUsage: %+v", m.turnUsage)
	}

	// 40 列窄屏 + 长模型名：底部状态栏不得把 mode/lang 挤掉。
	m.cfg.ModelName = "claude-sonnet-4-20250514"
	m.cfg.Mode = permission.ModePlan
	m.setLang(i18n.LangZH)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, "plan") || !strings.Contains(last, "zh") {
		t.Fatalf("40-col bottom bar dropped mode/lang: %q", last)
	}
	if cw := ansi.StringWidth(last); cw > 40 {
		t.Fatalf("40-col bottom bar exceeded width (%d): %q", cw, last)
	}
}

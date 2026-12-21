//go:build linux

package ui

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

// TestPTYInitPickerBatchedDownEnterBlockedAt40x8And40x6 回归 P1：
// 在真实 40x8 与 40x6 PTY 中，打开 pickerInit 250ms 后单次写入批量 Down+Enter，
// 即使 View() 在 <1ms 内完成重绘，重新布防的 150ms 保护窗也必须阻止误确认 overwrite；
// 等待 >=150ms 后再发一次新鲜 Enter 才真正启动 overwrite 回合。
func TestPTYInitPickerBatchedDownEnterBlockedAt40x8And40x6(t *testing.T) {
	writePTY := func(t *testing.T, f interface{ Write([]byte) (int, error) }, s string) {
		t.Helper()
		if _, err := f.Write([]byte(s)); err != nil {
			t.Fatalf("write PTY %q: %v", s, err)
		}
	}

	t.Run("40x8_batched_down_enter_blocked_then_fresh_enter_succeeds", func(t *testing.T) {
		pty := openLinuxPTY(t, 40, 8)
		out := &syncedBuf{}
		drainDone := drainPTYMaster(pty.master, out)

		var (
			mu        sync.Mutex
			initModes []string
			prompts   []string
		)
		turnStarted := make(chan string, 2)
		r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
			mu.Lock()
			prompts = append(prompts, req.Prompt)
			mu.Unlock()
			turnStarted <- req.Prompt
			emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: "b1", Text: "OVERWRITE_DONE"})
			res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
			emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
			return res
		}}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = Run(ctx, Options{
				Runner:        r,
				SessionID:     "pty-init-40x8",
				ModelName:     "proto",
				Mode:          permission.ModeDefault,
				WorkDir:       "/tmp/work",
				Lang:          i18n.LangEN,
				InitialWidth:  40,
				InitialHeight: 8,
				Input:         pty.slave,
				Output:        pty.slave,
				IsDark:        true,
				Hooks: HostHooks{
					OnInit: func(_ context.Context, mode string) (InitPlan, error) {
						mu.Lock()
						initModes = append(initModes, mode)
						mu.Unlock()
						if mode == "" {
							return InitPlan{NeedsConfirm: true}, nil
						}
						return InitPlan{Display: "/init " + mode, Prompt: "RUN_" + mode}, nil
					},
				},
			})
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
			_ = pty.slave.Close()
			<-drainDone
		})

		waitForPlain(t, out, "ready", 5*time.Second)
		writePTY(t, pty.master, "/init\r")
		waitForPlain(t, out, "AGENTS.md already exists", 5*time.Second)

		// 等待 250ms 越过初始打开保护窗后，单次批量写入 Down + Enter（模拟快速连按/缓冲输入）。
		time.Sleep(250 * time.Millisecond)
		writePTY(t, pty.master, "\x1b[B\r")

		// 至少 220ms 内绝不能误启动 overwrite 回合。
		select {
		case p := <-turnStarted:
			t.Fatalf("batched Down+Enter unexpectedly confirmed and started turn %q", p)
		case <-time.After(220 * time.Millisecond):
		}
		mu.Lock()
		if len(prompts) != 0 || len(initModes) != 1 {
			t.Fatalf("batched Down+Enter triggered unexpected init: modes=%v prompts=%v", initModes, prompts)
		}
		mu.Unlock()

		// 此时距 Down 已超过 150ms 且 overwrite 已可见渲染，发一次新鲜 Enter 应正常确认 overwrite。
		writePTY(t, pty.master, "\r")
		select {
		case got := <-turnStarted:
			if got != "RUN_overwrite" {
				t.Fatalf("fresh Enter started %q, want RUN_overwrite", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("fresh Enter after >=150ms did not confirm overwrite; out=\n%s", out.String())
		}
		waitForPlain(t, out, "OVERWRITE_DONE", 5*time.Second)
	})

	t.Run("40x6_batched_down_enter_blocked_and_esc_cancels", func(t *testing.T) {
		pty := openLinuxPTY(t, 40, 6)
		out := &syncedBuf{}
		drainDone := drainPTYMaster(pty.master, out)

		turnStarted := make(chan string, 2)
		r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
			turnStarted <- req.Prompt
			res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
			emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
			return res
		}}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = Run(ctx, Options{
				Runner:        r,
				SessionID:     "pty-init-40x6",
				ModelName:     "proto",
				Mode:          permission.ModeDefault,
				WorkDir:       "/tmp/work",
				Lang:          i18n.LangEN,
				InitialWidth:  40,
				InitialHeight: 6,
				Input:         pty.slave,
				Output:        pty.slave,
				IsDark:        true,
				Hooks: HostHooks{
					OnInit: func(_ context.Context, mode string) (InitPlan, error) {
						if mode == "" {
							return InitPlan{NeedsConfirm: true}, nil
						}
						return InitPlan{Display: "/init " + mode, Prompt: "RUN_" + mode}, nil
					},
				},
			})
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
			_ = pty.slave.Close()
			<-drainDone
		})

		waitForPlain(t, out, "ready", 5*time.Second)
		writePTY(t, pty.master, "/init\r")
		waitForPlain(t, out, "AGENTS.md", 5*time.Second)

		time.Sleep(250 * time.Millisecond)
		writePTY(t, pty.master, "\x1b[B\r")

		select {
		case p := <-turnStarted:
			t.Fatalf("40x6 batched Down+Enter unexpectedly started turn %q", p)
		case <-time.After(220 * time.Millisecond):
		}

		// Esc 零延迟干净取消。
		writePTY(t, pty.master, "\x1b")
		select {
		case p := <-turnStarted:
			t.Fatalf("40x6 Esc unexpectedly started turn %q", p)
		case <-time.After(150 * time.Millisecond):
		}
	})
}

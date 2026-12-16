//go:build linux

package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

func TestPTYAtPickerSlashHooksAndBusyQueueEscRestore(t *testing.T) {
	pty := openLinuxPTY(t, 80, 24)
	origTermios, err := unix.IoctlGetTermios(int(pty.slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("get initial termios: %v", err)
	}

	out := &syncedBuf{}
	drainDone := drainPTYMaster(pty.master, out)

	var (
		mu      sync.Mutex
		prompts []string
	)
	slowStarted := make(chan struct{}, 2)
	releaseSlow := make(chan struct{})
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	activeModel := "proto"

	r := stubRunner{fn: func(ctx context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		mu.Lock()
		prompts = append(prompts, req.Prompt)
		mu.Unlock()

		switch strings.TrimSpace(req.Prompt) {
		case "slow-ok":
			select {
			case slowStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseSlow:
			case <-ctx.Done():
				res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted, Err: context.Canceled}
				emit(runner.Event{Kind: runner.EventTurnInterrupted, Result: &res})
				return res
			}
			emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: "b1", Text: "SLOW_OK_DONE"})
		case "slow-esc":
			select {
			case slowStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted, Err: context.Canceled}
			emit(runner.Event{Kind: runner.EventTurnInterrupted, Result: &res})
			return res
		default:
			emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: "b_ok", Text: "RAN:" + req.Prompt})
		}
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		errCh <- Run(ctx, Options{
			Runner:    r,
			SessionID: "pty-m2-1",
			ModelName: activeModel,
			Mode:      permission.ModeDefault,
			Gate:      gate,
			WorkDir:   "/tmp/work",
			Lang:      i18n.LangEN,
			Input:     pty.slave,
			Output:    pty.slave,
			IsDark:    true,
			ListFiles: func(context.Context) ([]string, error) {
				return []string{"internal/ui/model.go", "internal/agent/agent.go"}, nil
			},
			Hooks: HostHooks{
				OnMode: func(_ context.Context, mode string) (string, string, error) {
					parsed, pErr := permission.ParseMode(mode)
					if pErr != nil {
						return "", "", pErr
					}
					gate.SetMode(parsed)
					return string(parsed), fmt.Sprintf("mode=%s", parsed), nil
				},
				OnModel: func(_ context.Context, name string) (string, string, error) {
					activeModel = name
					return name, "model=" + name, nil
				},
				OnInspect: func(context.Context, string) (string, error) {
					return "INSPECT_OK:" + activeModel, nil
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
	})

	waitForPlain(t, out, "ready", 5*time.Second)

	// 1) @file 补全 + :12-20 行范围提交。
	_, _ = pty.master.Write([]byte("@mod"))
	waitForPlain(t, out, "internal/ui/model.go", 5*time.Second)
	_, _ = pty.master.Write([]byte("\t:12-20\r"))
	waitForPlain(t, out, "RAN:@internal/ui/model.go:12-20", 5*time.Second)

	// 2) 运行期排队 + TurnOK 自动派发。
	_, _ = pty.master.Write([]byte("slow-ok\r"))
	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("slow-ok did not start")
	}
	_, _ = pty.master.Write([]byte("queued-followup\r"))
	waitForPlain(t, out, "queued: queued-followup", 5*time.Second)
	close(releaseSlow)
	waitForPlain(t, out, "RAN:queued-followup", 5*time.Second)

	// 3) 运行期排队 + Esc 中断，排队文本无损回到输入框并可回车直接提交。
	_, _ = pty.master.Write([]byte("slow-esc\r"))
	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("slow-esc did not start")
	}
	_, _ = pty.master.Write([]byte("restore-on-esc\r"))
	waitForPlain(t, out, "queued: restore-on-esc", 5*time.Second)
	_, _ = pty.master.Write([]byte("\x1b"))
	waitForPlain(t, out, "Turn interrupted.", 5*time.Second)
	_, _ = pty.master.Write([]byte("\r"))
	waitForPlain(t, out, "RAN:restore-on-esc", 5*time.Second)

	// 4) 极简斜杠命令更新底部栏状态 + 未知命令不发给 Runner。
	_, _ = pty.master.Write([]byte("/mode plan\r"))
	waitForPlain(t, out, "mode=plan", 5*time.Second)
	_, _ = pty.master.Write([]byte("/model claude-sonnet\r"))
	waitForPlain(t, out, "claude-sonnet", 5*time.Second)
	_, _ = pty.master.Write([]byte("/inspect\r"))
	waitForPlain(t, out, "INSPECT_OK:claude-sonnet", 5*time.Second)
	_, _ = pty.master.Write([]byte("/bogus\r"))
	waitForPlain(t, out, "Unknown command: /bogus", 5*time.Second)

	_, _ = pty.master.Write([]byte("/exit\r"))
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("ui.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for exit")
	}

	afterTermios, err := unix.IoctlGetTermios(int(pty.slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("get post-exit termios: %v", err)
	}
	if (afterTermios.Lflag & unix.ICANON) != (origTermios.Lflag & unix.ICANON) {
		t.Fatalf("ICANON not restored: before=%#x after=%#x", origTermios.Lflag, afterTermios.Lflag)
	}

	mu.Lock()
	gotPrompts := append([]string(nil), prompts...)
	mu.Unlock()
	for _, p := range gotPrompts {
		if strings.HasPrefix(p, "/") {
			t.Fatalf("slash command leaked to Runner: %q (all=%v)", p, gotPrompts)
		}
	}

	_ = pty.slave.Close()
	<-drainDone

	plain := ansi.Strip(out.String())
	if !strings.Contains(plain, "INSPECT_OK:claude-sonnet") {
		t.Fatalf("missing inspect output:\n%s", plain)
	}
}

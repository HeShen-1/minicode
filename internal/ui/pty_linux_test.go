//go:build linux

package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

type linuxPTY struct {
	master *os.File
	slave  *os.File
}

func openLinuxPTY(t *testing.T, cols, rows uint16) *linuxPTY {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("open /dev/ptmx unavailable in sandbox: %v", err)
	}
	var ptyNum uint32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCGPTN, uintptr(unsafe.Pointer(&ptyNum))); errno != 0 {
		master.Close()
		t.Fatalf("TIOCGPTN failed: %v", errno)
	}
	var unlock int32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		master.Close()
		t.Fatalf("TIOCSPTLCK failed: %v", errno)
	}
	slavePath := fmt.Sprintf("/dev/pts/%d", ptyNum)
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		t.Fatalf("open %s failed: %v", slavePath, err)
	}
	p := &linuxPTY{master: master, slave: slave}
	p.resize(t, cols, rows)
	t.Cleanup(func() {
		_ = slave.Close()
		_ = master.Close()
	})
	return p
}

func (p *linuxPTY) resize(t *testing.T, cols, rows uint16) {
	t.Helper()
	ws := &unix.Winsize{Col: cols, Row: rows}
	if err := unix.IoctlSetWinsize(int(p.master.Fd()), unix.TIOCSWINSZ, ws); err != nil {
		t.Fatalf("TIOCSWINSZ %dx%d failed: %v", cols, rows, err)
	}
}

type syncedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncedBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForPlain(t *testing.T, out *syncedBuf, needle string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(ansi.Strip(out.String()), needle) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in PTY output:\n%s", needle, ansi.Strip(out.String()))
}

func drainPTYMaster(master *os.File, dst *syncedBuf) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				_, _ = dst.Write(buf[:n])
			}
			if err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) || errors.Is(err, syscall.EIO) {
					return
				}
				return
			}
		}
	}()
	return done
}

func TestPTYScrollbackNumberedLinesAndTerminalRestore(t *testing.T) {
	pty := openLinuxPTY(t, 80, 24)
	origTermios, err := unix.IoctlGetTermios(int(pty.slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("get initial termios: %v", err)
	}

	out := &syncedBuf{}
	drainDone := drainPTYMaster(pty.master, out)

	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		for i := 1; i <= 30; i++ {
			emit(runner.Event{
				Kind:    runner.EventTextFinalized,
				BlockID: fmt.Sprintf("n_%02d", i),
				Text:    fmt.Sprintf("SCROLL-%03d primary-screen line 中文🚀", i),
			})
		}
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Config{
			Runner:        r,
			SessionID:     "pty-scroll",
			ModelName:     "proto",
			Mode:          permission.ModeDefault,
			WorkDir:       "/tmp/work",
			Lang:          i18n.LangEN,
			Input:         pty.slave,
			Output:        pty.slave,
			InitialPrompt: "numbered",
			IsDark:        true,
		})
	}()

	waitForPlain(t, out, "SCROLL-030", 5*time.Second)

	// 退出前测试宽窄交替 resize（40x16 -> 80x24），确认不崩溃且不进入 AltScreen。
	pty.resize(t, 40, 16)
	time.Sleep(40 * time.Millisecond)
	pty.resize(t, 80, 24)
	time.Sleep(40 * time.Millisecond)

	// 通过 /exit 干净退出。
	if _, err := pty.master.Write([]byte("/exit\r")); err != nil {
		t.Fatalf("write /exit: %v", err)
	}

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("ui.Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ui.Run exit")
	}

	// 校验终端模式恢复：退出后 ICANON 与 ECHO 必须回到原状态。
	afterTermios, err := unix.IoctlGetTermios(int(pty.slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("get post-exit termios: %v", err)
	}
	if (afterTermios.Lflag & unix.ICANON) != (origTermios.Lflag & unix.ICANON) {
		t.Fatalf("ICANON not restored: before=%#x after=%#x", origTermios.Lflag, afterTermios.Lflag)
	}
	if (afterTermios.Lflag & unix.ECHO) != (origTermios.Lflag & unix.ECHO) {
		t.Fatalf("ECHO not restored: before=%#x after=%#x", origTermios.Lflag, afterTermios.Lflag)
	}

	_ = pty.slave.Close()
	<-drainDone

	raw := out.String()
	// 严禁进入 AltScreen。
	if strings.Contains(raw, "\x1b[?1049h") || strings.Contains(raw, "\x1b[?47h") {
		t.Fatal("primary-screen TUI must never emit alt-screen enter sequence")
	}
	// 退出必须恢复光标可见。
	if !strings.Contains(raw, "\x1b[?25h") {
		t.Fatal("expected cursor show sequence (?25h) on exit")
	}

	// 编号行核对：每一行恰好提交一次，无丢失、无重复、顺序严格递增。
	plain := ansi.Strip(raw)
	prevIdx := -1
	for i := 1; i <= 30; i++ {
		marker := fmt.Sprintf("SCROLL-%03d", i)
		cnt := strings.Count(plain, marker)
		if cnt != 1 {
			t.Errorf("marker %s count = %d, want 1 (no lost or duplicate scrollback lines)", marker, cnt)
		}
		idx := strings.Index(plain, marker)
		if idx <= prevIdx {
			t.Errorf("marker %s appeared out of order (idx=%d <= prev=%d)", marker, idx, prevIdx)
		}
		prevIdx = idx
	}
}

func TestPTYApprovalPasteImmunityDraftAndEscCancel(t *testing.T) {
	pty := openLinuxPTY(t, 80, 24)
	out := &syncedBuf{}
	drainDone := drainPTYMaster(pty.master, out)

	approvalStarted := make(chan struct{})
	var decisionMu sync.Mutex
	var gotDecision permission.GrantDecision
	slowStarted := make(chan struct{})
	slowCanceled := make(chan struct{})

	r := stubRunner{fn: func(ctx context.Context, req runner.TurnRequest, prompt runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		switch strings.TrimSpace(req.Prompt) {
		case "ask":
			oldS, newS := "a := 1\n", "a := 2\n"
			dl, ds := diff.ParseWithStats(oldS, newS)
			emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{
				CallID: "e1", Name: "edit_file", Status: sessions.ToolOK,
				Diff: &runner.SemanticDiff{Path: "a.go", Lines: dl, Stats: ds},
			}})
			close(approvalStarted)
			resp, err := prompt(ctx, permission.PromptRequest{
				SessionID: req.SessionID,
				CallID:    "b1",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "go test ./internal/ui"},
				Reason:    "Run tests",
			})
			if err != nil {
				res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted}
				emit(runner.Event{Kind: runner.EventTurnInterrupted, Result: &res})
				return res
			}
			decisionMu.Lock()
			gotDecision = resp.Decision
			decisionMu.Unlock()
			emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: "after", Text: "APPROVED:" + string(resp.Decision)})
			res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
			emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
			return res
		default:
			close(slowStarted)
			<-ctx.Done()
			close(slowCanceled)
			res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted, Err: context.Canceled}
			emit(runner.Event{Kind: runner.EventTurnInterrupted, Result: &res})
			return res
		}
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Config{
			Runner:        r,
			SessionID:     "pty-interact",
			ModelName:     "proto",
			Mode:          permission.ModeDefault,
			WorkDir:       "/tmp/work",
			Lang:          i18n.LangEN,
			Input:         pty.slave,
			Output:        pty.slave,
			InitialPrompt: "ask",
			IsDark:        true,
		})
	}()

	<-approvalStarted
	waitForPlain(t, out, "Approval required", 5*time.Second)

	// 发送真实 bracketed paste 序列，包含 y/s/a/Enter，绝不能误触发批准。
	if _, err := pty.master.Write([]byte("\x1b[200~y\ns\na\n\x1b[201~")); err != nil {
		t.Fatalf("write bracketed paste: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	decisionMu.Lock()
	premature := gotDecision
	decisionMu.Unlock()
	if premature != "" {
		t.Fatalf("bracketed paste prematurely resolved approval with %q", premature)
	}

	// 真实按键 'y' 批准。
	if _, err := pty.master.Write([]byte("y")); err != nil {
		t.Fatalf("write y: %v", err)
	}
	waitForPlain(t, out, "APPROVED:once", 5*time.Second)

	// 启动慢回合，测试 Esc 立即中断。
	if _, err := pty.master.Write([]byte("slow\r")); err != nil {
		t.Fatalf("write slow: %v", err)
	}
	select {
	case <-slowStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow turn start")
	}
	time.Sleep(30 * time.Millisecond)
	if _, err := pty.master.Write([]byte("\x1b")); err != nil {
		t.Fatalf("write Esc: %v", err)
	}
	select {
	case <-slowCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("Esc did not cancel active turn promptly")
	}
	waitForPlain(t, out, "Turn interrupted.", 5*time.Second)

	// 退出。
	if _, err := pty.master.Write([]byte("/exit\r")); err != nil {
		t.Fatalf("write /exit: %v", err)
	}
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("ui.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for exit")
	}

	_ = pty.slave.Close()
	<-drainDone
}

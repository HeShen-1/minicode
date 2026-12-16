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
	// 测试进程以 O_NOCTTY 打开副端，内核不会向自身派发 SIGWINCH；显式发送 SIGWINCH
	// 触发 Bubble Tea 从真实 PTY fd 读取新尺寸并向 Model 投递 WindowSizeMsg。
	_ = syscall.Kill(os.Getpid(), syscall.SIGWINCH)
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

func waitForResizeApplied(t *testing.T, pty *linuxPTY, out *syncedBuf, since int, cols, rows uint16, marker string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw := out.String()
		if len(raw) > since && strings.Contains(ansi.Strip(raw[since:]), marker) {
			return
		}
		pty.resize(t, cols, rows)
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %dx%d resize marker %q", cols, rows, marker)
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

func startPTYRun(t *testing.T, ctx context.Context, cancel context.CancelFunc, pty *linuxPTY, r runner.Runner, sessionID, initialPrompt string) (<-chan error, func()) {
	t.Helper()
	errCh := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		errCh <- Run(ctx, Config{
			Runner:        r,
			SessionID:     sessionID,
			ModelName:     "proto",
			Mode:          permission.ModeDefault,
			WorkDir:       "/tmp/work",
			Lang:          i18n.LangEN,
			Input:         pty.slave,
			Output:        pty.slave,
			InitialPrompt: initialPrompt,
			IsDark:        true,
		})
	}()
	waitStop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
	t.Cleanup(waitStop)
	return errCh, waitStop
}

func TestPTYScrollbackNumberedLinesMidSessionResizeAndRestore(t *testing.T) {
	pty := openLinuxPTY(t, 80, 24)
	origTermios, err := unix.IoctlGetTermios(int(pty.slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("get initial termios: %v", err)
	}

	out := &syncedBuf{}
	drainDone := drainPTYMaster(pty.master, out)

	phase1Done := make(chan struct{})
	startPhase2 := make(chan struct{})
	phase2Done := make(chan struct{})
	startPhase3 := make(chan struct{})
	const (
		narrowHead  = "NARROWPROBE0123456789ABCDEFGHIJKLMNOPQRS" // 恰好 40 列
		narrowTail  = "TUVWXYZ01234"                             // 第 41..52 列
		narrowProbe = narrowHead + narrowTail
	)

	r := stubRunner{fn: func(ctx context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		for i := 1; i <= 10; i++ {
			emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: fmt.Sprintf("n_%02d", i), Text: fmt.Sprintf("SCROLL-%03d primary-screen line 中文🚀", i)})
		}
		close(phase1Done)
		select {
		case <-startPhase2:
		case <-ctx.Done():
			return runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted}
		}
		// 阶段 2 在 40x16 窄屏下输出：发送 48 列长行以验证 40 列真实折行生效。
		emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: "narrow_probe", Text: narrowProbe})
		for i := 11; i <= 20; i++ {
			emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: fmt.Sprintf("n_%02d", i), Text: fmt.Sprintf("SCROLL-%03d narrow-40 line", i)})
		}
		close(phase2Done)
		select {
		case <-startPhase3:
		case <-ctx.Done():
			return runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted}
		}
		for i := 21; i <= 30; i++ {
			emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: fmt.Sprintf("n_%02d", i), Text: fmt.Sprintf("SCROLL-%03d restored-80 line 中文🚀", i)})
		}
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	errCh, _ := startPTYRun(t, ctx, cancel, pty, r, "pty-scroll", "numbered")

	// 阶段 1 结束 -> 切到 40x16 -> 等可观测的 40 列裁剪提示落屏，再输出阶段 2 并断言真实 40 列折行断点。
	<-phase1Done
	waitForPlain(t, out, "SCROLL-010", 5*time.Second)
	resizeMark := len(out.String())
	pty.resize(t, 40, 16)
	waitForResizeApplied(t, pty, out, resizeMark, 40, 16, "…")

	narrowStart := len(out.String())
	close(startPhase2)
	<-phase2Done
	waitForPlain(t, out, "SCROLL-020", 5*time.Second)

	narrowSlice := strings.ReplaceAll(ansi.Strip(out.String()[narrowStart:]), "\r", "")
	if strings.Contains(narrowSlice, narrowProbe) {
		t.Fatalf("40-col resize did not wrap 52-col probe:\n%s", narrowSlice)
	}
	lines := strings.Split(narrowSlice, "\n")
	foundWrap := false
	for i := 0; i < len(lines); i++ {
		if !strings.Contains(lines[i], narrowHead) {
			continue
		}
		if w := ansi.StringWidth(strings.TrimSpace(lines[i])); w > 40 {
			t.Fatalf("40-col probe head line width %d > 40: %q", w, lines[i])
		}
		if i+1 < len(lines) && strings.Contains(lines[i+1], narrowTail) {
			foundWrap = true
			break
		}
	}
	if !foundWrap {
		t.Fatalf("expected 40-col wrap breakpoint (%q followed by %q) in:\n%s", narrowHead, narrowTail, narrowSlice)
	}

	restoreMark := len(out.String())
	pty.resize(t, 80, 24)
	waitForResizeApplied(t, pty, out, restoreMark, 80, 24, "draft next message")
	close(startPhase3)

	waitForPlain(t, out, "SCROLL-030", 5*time.Second)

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
	if strings.Contains(raw, "\x1b[?1049h") || strings.Contains(raw, "\x1b[?47h") {
		t.Fatal("primary-screen TUI must never emit alt-screen enter sequence")
	}
	if !strings.Contains(raw, "\x1b[?25h") {
		t.Fatal("expected cursor show sequence (?25h) on exit")
	}

	plain := ansi.Strip(raw)
	prevIdx := -1
	for i := 1; i <= 30; i++ {
		marker := fmt.Sprintf("SCROLL-%03d", i)
		if cnt := strings.Count(plain, marker); cnt != 1 {
			t.Errorf("marker %s count = %d, want 1", marker, cnt)
		}
		idx := strings.Index(plain, marker)
		if idx <= prevIdx {
			t.Errorf("marker %s out of order (idx=%d <= prev=%d)", marker, idx, prevIdx)
		}
		prevIdx = idx
	}
}

func TestPTYApprovalDraftSurvivesPasteAndEscCancel(t *testing.T) {
	pty := openLinuxPTY(t, 80, 24)
	out := &syncedBuf{}
	drainDone := drainPTYMaster(pty.master, out)

	readyForDraft := make(chan struct{})
	proceedToAsk := make(chan struct{})
	decisionCh := make(chan permission.GrantDecision, 1)
	receivedDraftPrompt := make(chan string, 1)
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
			close(readyForDraft)
			<-proceedToAsk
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
			decisionCh <- resp.Decision
			emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: "after", Text: "APPROVED:" + string(resp.Decision)})
			res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
			emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
			return res
		case "draft-keep-me":
			receivedDraftPrompt <- req.Prompt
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
	errCh, _ := startPTYRun(t, ctx, cancel, pty, r, "pty-interact", "ask")

	// 等 Edit 落屏后再键入草稿，避免与 insertAbove 并发差分刷新拆分字面串。
	<-readyForDraft
	waitForPlain(t, out, "Edit a.go", 5*time.Second)
	if _, err := pty.master.Write([]byte("draft-keep-me")); err != nil {
		t.Fatalf("write draft: %v", err)
	}
	waitForPlain(t, out, "keep-me", 5*time.Second)
	close(proceedToAsk)

	waitForPlain(t, out, "Approval required", 5*time.Second)
	waitForPlain(t, out, "draft preserved", 5*time.Second)

	// 发送包含 y/a/Enter（故意不含 s）的真实 bracketed paste，验证绝不误批（同时自然越过 150ms 保护窗）。
	if _, err := pty.master.Write([]byte("\x1b[200~y\na\n\x1b[201~")); err != nil {
		t.Fatalf("write bracketed paste: %v", err)
	}
	select {
	case got := <-decisionCh:
		t.Fatalf("bracketed paste prematurely approved with %q", got)
	case <-time.After(180 * time.Millisecond):
	}

	// 发送与粘贴内容完全不同的真实按键 's'（Session），排除粘贴掩盖真实决策的可能。
	if _, err := pty.master.Write([]byte("s")); err != nil {
		t.Fatalf("write s: %v", err)
	}
	select {
	case got := <-decisionCh:
		if got != permission.OutcomeAllowSession {
			t.Fatalf("decision = %q, want %q", got, permission.OutcomeAllowSession)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for approval decision")
	}
	waitForPlain(t, out, "APPROVED:session", 5*time.Second)

	// 仅按 Enter 提交恢复出来的草稿，证实草稿在审批后毫发无损地留在输入框里。
	if _, err := pty.master.Write([]byte("\r")); err != nil {
		t.Fatalf("submit restored draft: %v", err)
	}
	select {
	case gotPrompt := <-receivedDraftPrompt:
		if gotPrompt != "draft-keep-me" {
			t.Fatalf("submitted restored draft = %q, want %q", gotPrompt, "draft-keep-me")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("restored draft was not submitted cleanly")
	}

	// 启动慢回合，验证 Esc 立即中断。
	if _, err := pty.master.Write([]byte("slow\r")); err != nil {
		t.Fatalf("write slow: %v", err)
	}
	select {
	case <-slowStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow turn start")
	}
	if _, err := pty.master.Write([]byte("\x1b")); err != nil {
		t.Fatalf("write Esc: %v", err)
	}
	select {
	case <-slowCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("Esc did not cancel active turn promptly")
	}
	waitForPlain(t, out, "Turn interrupted.", 5*time.Second)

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

func TestPTYExternalContextCancelPropagatesToRunner(t *testing.T) {
	pty := openLinuxPTY(t, 80, 24)
	out := &syncedBuf{}
	drainDone := drainPTYMaster(pty.master, out)

	runnerStarted := make(chan struct{})
	runnerCanceled := make(chan error, 1)
	r := stubRunner{fn: func(ctx context.Context, req runner.TurnRequest, _ runner.PromptFunc, _ runner.EventFunc) runner.TurnResult {
		close(runnerStarted)
		<-ctx.Done()
		runnerCanceled <- ctx.Err()
		return runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted, Err: ctx.Err()}
	}}

	ctx, cancel := context.WithCancel(context.Background())
	errCh, _ := startPTYRun(t, ctx, cancel, pty, r, "pty-ctx-cancel", "block")

	select {
	case <-runnerStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not start")
	}

	// 取消外部 Run(ctx)，Runner 收到的 turnCtx 必须立刻同步取消。
	cancel()
	select {
	case err := <-runnerCanceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runner ctx.Err() = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceling Run(ctx) did not propagate to Runner ctx")
	}

	select {
	case <-errCh:
	case <-time.After(5 * time.Second):
		t.Fatal("Run(ctx) did not exit after parent ctx cancel")
	}

	_ = pty.slave.Close()
	<-drainDone
}

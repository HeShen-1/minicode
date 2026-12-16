package ui

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/attach"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

func testImageData(name string, rawBytes int) llm.ImageData {
	raw := make([]byte, rawBytes)
	for i := range raw {
		raw[i] = byte(i)
	}
	return llm.ImageData{
		MIME:   "image/png",
		Base64: base64.StdEncoding.EncodeToString(raw),
		Width:  16,
		Height: 16,
		Name:   name,
	}
}

func newAttachTestModel(r runner.Runner, pasteFn func(context.Context) (attach.Result, error), attachFn func(context.Context, string) (attach.Result, error)) *Model {
	if r == nil {
		r = stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
			res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
			emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
			return res
		}}
	}
	return NewModel(Options{
		Runner:        r,
		SessionID:     "sess-attach",
		ModelName:     "test-model",
		Mode:          permission.ModeDefault,
		WorkDir:       "/repo/minicode",
		Lang:          i18n.LangEN,
		InitialWidth:  80,
		InitialHeight: 24,
		ListFiles: func(context.Context) ([]string, error) {
			return []string{"docs/ui.png", "internal/ui/model.go"}, nil
		},
		PasteImage: pasteFn,
		AttachFile: attachFn,
		Hooks: HostHooks{
			OnNew:    func(context.Context) (string, error) { return "", nil },
			OnResume: func(context.Context, string) (string, error) { return "resumed", nil },
		},
	}, make(chan struct{}))
}

func TestPasteMsgNeverTriggersImageClipboardAndExplicitTriggersWork(t *testing.T) {
	var pasteCalls atomic.Int32
	img1 := testImageData("clipboard.png", 2048)
	img2 := testImageData("ui.png", 1024)

	m := newAttachTestModel(nil,
		func(context.Context) (attach.Result, error) {
			pasteCalls.Add(1)
			return attach.Result{Image: &img1}, nil
		},
		func(_ context.Context, path string) (attach.Result, error) {
			if path != "docs/ui.png" {
				return attach.Result{}, attach.ErrPathInvalid
			}
			return attach.Result{Image: &img2}, nil
		},
	)

	// 1) 普通文本 PasteMsg 绝不触发图片剪贴板读取。
	_, cmd := m.Update(tea.PasteMsg{Content: "hello clipboard text"})
	pumpTestCmd(t, m, cmd)
	if pasteCalls.Load() != 0 || len(m.attach.items) != 0 {
		t.Fatalf("tea.PasteMsg must not trigger image paste: calls=%d items=%d", pasteCalls.Load(), len(m.attach.items))
	}

	// 2) Ctrl+V 与 Alt+V 显式触发异步粘贴。
	_, cmd = m.Update(keyPress('v', tea.ModCtrl, ""))
	if !m.attach.loading {
		t.Fatal("expected async loading state after Ctrl+V")
	}
	if !strings.Contains(ansi.Strip(m.View().Content), m.msg.AttachLoading) {
		t.Fatalf("expected loading hint in View:\n%s", ansi.Strip(m.View().Content))
	}
	pumpTestCmd(t, m, cmd)
	if pasteCalls.Load() != 1 || len(m.attach.items) != 1 {
		t.Fatalf("Ctrl+V did not stage image: calls=%d items=%d", pasteCalls.Load(), len(m.attach.items))
	}

	// 3) /attach <path> 附加文件后在 80x24 下完整显示 (/attach clear) 提示；Alt+V 再贴一张。
	pumpTestCmd(t, m, m.handleSlash("/attach docs/ui.png"))
	if len(m.attach.items) != 2 {
		t.Fatalf("/attach docs/ui.png items=%d, want 2", len(m.attach.items))
	}
	if plain80 := ansi.Strip(m.View().Content); !strings.Contains(plain80, "clipboard.png") || !strings.Contains(plain80, "ui.png") || !strings.Contains(plain80, "/attach clear") {
		t.Fatalf("80x24 missing attachment strip or clear hint:\n%s", plain80)
	}
	_, cmd = m.Update(keyPress('v', tea.ModAlt, ""))
	pumpTestCmd(t, m, cmd)
	if pasteCalls.Load() != 2 || len(m.attach.items) != 3 {
		t.Fatalf("Alt+V did not stage image: calls=%d items=%d", pasteCalls.Load(), len(m.attach.items))
	}

	// 4) View 渲染紧凑附件条，并在 40x8 / 40x16 下严格遵守宽高预算且正确偏移光标。
	for _, sz := range [][2]int{{80, 24}, {40, 16}, {40, 8}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) > sz[1] {
			t.Fatalf("size %v: View lines %d > %d:\n%s", sz, len(lines), sz[1], ansi.Strip(v.Content))
		}
		for idx, l := range lines {
			if w := ansi.StringWidth(l); w > sz[0] {
				t.Errorf("size %v line %d width %d > %d: %q", sz, idx, w, sz[0], ansi.Strip(l))
			}
		}
		plain := ansi.Strip(v.Content)
		if !strings.Contains(plain, "attachments:") || !strings.Contains(plain, "clipboard.png") {
			t.Fatalf("size %v missing attachment strip:\n%s", sz, plain)
		}
		if v.Cursor == nil || v.Cursor.Y <= 0 || v.Cursor.Y >= len(lines) {
			t.Fatalf("size %v invalid cursor offset %+v for %d lines", sz, v.Cursor, len(lines))
		}
	}

	// 5) 附加条可见时，@file 与 / 补全在 40x8 下同样不越界。
	m.input.SetValue("@")
	m.input.MoveToEnd()
	syncAtPickerForTest(t, m)
	if lines := strings.Split(m.View().Content, "\n"); len(lines) > 8 {
		t.Fatalf("40x8 with attachment strip + @picker exceeded 8 lines (%d):\n%s", len(lines), ansi.Strip(m.View().Content))
	}
	m.input.SetValue("/")
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited("/")
	if lines := strings.Split(m.View().Content, "\n"); len(lines) > 8 {
		t.Fatalf("40x8 with attachment strip + /picker exceeded 8 lines (%d):\n%s", len(lines), ansi.Strip(m.View().Content))
	}
}

func TestAttachmentAsyncNonBlockingAndEscCancel(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	m := newAttachTestModel(nil, func(ctx context.Context) (attach.Result, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return attach.Result{Err: ctx.Err()}, ctx.Err()
	}, nil)

	_, cmd := m.Update(keyPress('v', tea.ModCtrl, ""))
	if !m.attach.loading || cmd == nil {
		t.Fatal("expected non-blocking async cmd")
	}

	// 加载期间允许正常打字而不阻塞。
	m.Update(keyPress('h', 0, "h"))
	m.Update(keyPress('i', 0, "i"))
	if m.input.Value() != "hi" {
		t.Fatalf("typing blocked during async attach: input=%q", m.input.Value())
	}

	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	<-started

	// Esc 取消正在进行的异步读取并忽略迟到结果。
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.attach.loading {
		t.Fatal("Esc must clear loading state immediately")
	}
	<-canceled
	msg := <-done
	out := pumpTestCmd(t, m, func() tea.Msg { return msg })
	if out != "" || len(m.attach.items) != 0 {
		t.Fatalf("canceled async attach must not stage or print error: out=%q items=%d", out, len(m.attach.items))
	}
}

func TestAttachmentGuardrailsRemovalBackspaceAndReset(t *testing.T) {
	bigImg := testImageData("big.png", 3<<20) // 3 MiB each -> 3rd hits 8 MiB limit
	smallImg := testImageData("small.png", 1024)
	useBig := false

	m := newAttachTestModel(nil, func(context.Context) (attach.Result, error) {
		if useBig {
			return attach.Result{Image: &bigImg}, nil
		}
		return attach.Result{Image: &smallImg}, nil
	}, nil)

	// 1) 数量上限（4 张）。
	for i := 0; i < MaxAttachmentsPerTurn; i++ {
		pumpTestCmd(t, m, m.handleSlash("/paste"))
	}
	if len(m.attach.items) != MaxAttachmentsPerTurn {
		t.Fatalf("staged=%d, want %d", len(m.attach.items), MaxAttachmentsPerTurn)
	}
	out := pumpTestCmd(t, m, m.handleSlash("/paste"))
	if !strings.Contains(out, fmt.Sprintf("max %d", MaxAttachmentsPerTurn)) || len(m.attach.items) != MaxAttachmentsPerTurn {
		t.Fatalf("expected max-count error preserving 4 items, got out=%q len=%d", out, len(m.attach.items))
	}

	// 2) 非空输入框按 Backspace 只删字符，绝不删附件；空输入框按 Backspace 移除最后一张。
	m.input.SetValue("abc")
	m.input.MoveToEnd()
	m.Update(keyPress(tea.KeyBackspace, 0, ""))
	if m.input.Value() != "ab" || len(m.attach.items) != 4 {
		t.Fatalf("Backspace with non-empty input modified attachments: val=%q len=%d", m.input.Value(), len(m.attach.items))
	}
	m.input.Reset()
	m.Update(keyPress(tea.KeyBackspace, 0, ""))
	if len(m.attach.items) != 3 {
		t.Fatalf("Backspace on empty input did not remove last attachment: len=%d", len(m.attach.items))
	}

	// 3) /attach rm <n> 与越界报错、/attach clear。
	out = pumpTestCmd(t, m, m.handleSlash("/attach rm 9"))
	if !strings.Contains(out, "out of range") || len(m.attach.items) != 3 {
		t.Fatalf("expected out-of-range error, got out=%q len=%d", out, len(m.attach.items))
	}
	pumpTestCmd(t, m, m.handleSlash("/attach rm 2"))
	if len(m.attach.items) != 2 {
		t.Fatalf("rm 2 left %d items, want 2", len(m.attach.items))
	}
	pumpTestCmd(t, m, m.handleSlash("/attach clear"))
	if len(m.attach.items) != 0 {
		t.Fatalf("clear left %d items", len(m.attach.items))
	}

	// 4) 单轮总字节上限（8 MiB）。
	useBig = true
	pumpTestCmd(t, m, m.handleSlash("/paste"))
	pumpTestCmd(t, m, m.handleSlash("/paste"))
	out = pumpTestCmd(t, m, m.handleSlash("/paste"))
	if len(m.attach.items) != 2 || !strings.Contains(out, "8.0 MiB") {
		t.Fatalf("expected 8 MiB guard keeping 2 items, got len=%d out=%q", len(m.attach.items), out)
	}

	// 5) /new 与 /resume 均清空已暂存附件。
	pumpTestCmd(t, m, m.handleSlash("/new"))
	if len(m.attach.items) != 0 {
		t.Fatalf("/new did not clear attachments: len=%d", len(m.attach.items))
	}
	useBig = false
	pumpTestCmd(t, m, m.handleSlash("/paste"))
	if len(m.attach.items) != 1 {
		t.Fatal("failed to re-stage before /resume")
	}
	pumpTestCmd(t, m, m.handleSlash("/resume s1"))
	if len(m.attach.items) != 0 {
		t.Fatalf("/resume did not clear attachments: len=%d", len(m.attach.items))
	}
}

func TestAttachmentSubmitBusyPreservationAndApprovalIsolation(t *testing.T) {
	var (
		mu   sync.Mutex
		sent []runner.TurnRequest
	)
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		mu.Lock()
		sent = append(sent, req)
		mu.Unlock()
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}
	img := testImageData("shot.png", 512)
	m := newAttachTestModel(r, func(context.Context) (attach.Result, error) {
		return attach.Result{Image: &img}, nil
	}, nil)

	// 1) 空文本 + 附件提交：自动补短提示词，派发后清空附件并走完流式结束。
	pumpTestCmd(t, m, m.handleSlash("/paste"))
	if len(m.attach.items) != 1 {
		t.Fatal("expected 1 staged attachment")
	}
	_, cmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	if len(m.attach.items) != 0 {
		t.Fatalf("staged attachments must clear after startTurn, got %d", len(m.attach.items))
	}
	promptOut := pumpTestCmd(t, m, cmd)
	if !strings.Contains(promptOut, "shot.png") {
		t.Fatalf("expected committed prompt summary in scrollback, got %q", promptOut)
	}
	mu.Lock()
	gotSent := append([]runner.TurnRequest(nil), sent...)
	mu.Unlock()
	if len(gotSent) != 1 || gotSent[0].Prompt != m.msg.AttachDefaultPrompt || len(gotSent[0].Attachments) != 1 || gotSent[0].Attachments[0].Name != "shot.png" {
		t.Fatalf("empty-text attach turn wrong: %+v", gotSent)
	}

	// 2) 忙状态（running）下提交：保留附件原样不丢失！
	pumpTestCmd(t, m, m.handleSlash("/paste"))
	m.running = true
	m.turnID = 99
	m.input.SetValue("check this")
	out := pumpTestCmd(t, m, m.UpdateAndRunEnterForTest(t))
	if len(m.attach.items) != 1 || m.input.Value() != "check this" || !strings.Contains(out, m.msg.SlashBusyBlocked) {
		t.Fatalf("busy submit must preserve input & attachments: items=%d input=%q out=%q", len(m.attach.items), m.input.Value(), out)
	}

	// 3) 审批激活期间 Ctrl+V / Alt+V 绝不误批且不触发剪贴板读取。
	replyCh := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{
		turnID: 99,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "sess-attach",
				CallID:    "call-1",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "ls"},
			},
			reply: replyCh,
		},
	})
	if m.focus != focusApproval {
		t.Fatalf("expected focusApproval, got %v", m.focus)
	}
	m.Update(keyPress('v', tea.ModCtrl, ""))
	m.Update(keyPress('v', tea.ModAlt, ""))
	select {
	case resp := <-replyCh:
		t.Fatalf("Ctrl+V/Alt+V must never resolve approval: got %+v", resp)
	default:
	}
}

func TestAttachmentBilingualErrors(t *testing.T) {
	cases := []struct {
		err    error
		wantEN string
		wantZH string
	}{
		{attach.ErrNoClipboardTool, "/attach <path>", "/attach <path>"},
		{attach.ErrClipboardNoImage, "Clipboard does not contain", "剪贴板中没有可用图片"},
		{attach.ErrImageTooManyPixels, "64 MP", "6400 万"},
		{attach.ErrImageTooLarge, "size limit", "超出限制"},
		{context.DeadlineExceeded, "Timed out", "超时"},
	}
	for _, tc := range cases {
		m := newAttachTestModel(nil, func(context.Context) (attach.Result, error) {
			return attach.Result{Err: tc.err}, tc.err
		}, nil)
		outEN := pumpTestCmd(t, m, m.handleSlash("/paste"))
		if !strings.Contains(outEN, tc.wantEN) {
			t.Errorf("en error %v = %q, want %q", tc.err, outEN, tc.wantEN)
		}
		m.setLang(i18n.LangZH)
		outZH := pumpTestCmd(t, m, m.handleSlash("/paste"))
		if !strings.Contains(outZH, tc.wantZH) {
			t.Errorf("zh error %v = %q, want %q", tc.err, outZH, tc.wantZH)
		}
	}
}

func TestAttachmentLifecycleEpochQueueAndResumeList(t *testing.T) {
	// [P1-1] 异步粘贴未落地前提交回合，旧代次结果必须被丢弃且不得泄漏到下一轮。
	var (
		mu   sync.Mutex
		sent []runner.TurnRequest
	)
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		mu.Lock()
		sent = append(sent, req)
		mu.Unlock()
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}
	img := testImageData("late.png", 512)
	gatePaste := make(chan struct{})
	m := newAttachTestModel(r, func(ctx context.Context) (attach.Result, error) {
		select {
		case <-gatePaste:
			return attach.Result{Image: &img}, nil
		case <-ctx.Done():
			return attach.Result{Err: ctx.Err()}, ctx.Err()
		}
	}, func(ctx context.Context, path string) (attach.Result, error) {
		res := attach.LoadImageFile(ctx, t.TempDir(), path, attach.DefaultConfig())
		return res, res.Err
	})

	_, pasteCmd := m.Update(keyPress('v', tea.ModCtrl, ""))
	if !m.attach.loading {
		t.Fatal("expected loading before turn submit")
	}
	m.input.SetValue("send now")
	turnCmd := m.UpdateAndRunEnterForTest(t)
	pumpTestCmd(t, m, turnCmd)

	close(gatePaste)
	lateMsg := pasteCmd()
	_, _ = m.Update(lateMsg)
	if len(m.attach.items) != 0 || m.attach.loading {
		t.Fatalf("stale async paste leaked across turn submit: len=%d loading=%v", len(m.attach.items), m.attach.loading)
	}

	// [P1-2] 运行中排队纯文本后，用户为下一轮粘贴的图片不得被自动派发的排队文本窃取。
	img2 := testImageData("for-later.png", 256)
	m2 := newAttachTestModel(r, func(context.Context) (attach.Result, error) {
		return attach.Result{Image: &img2}, nil
	}, nil)
	m2.running = true
	m2.turnID = 50
	m2.queuedPrompt = "next queued text"
	_, pCmd := m2.Update(keyPress('v', tea.ModCtrl, ""))
	pumpTestCmd(t, m2, pCmd)
	if len(m2.attach.items) != 1 {
		t.Fatalf("expected 1 staged image during busy turn, got %d", len(m2.attach.items))
	}
	finCmd := m2.finishTurn(&runner.TurnResult{SessionID: "sess-attach", Outcome: runner.TurnOK})
	pumpTestCmd(t, m2, finCmd)
	mu.Lock()
	last := sent[len(sent)-1]
	mu.Unlock()
	if last.Prompt != "next queued text" || len(last.Attachments) != 0 {
		t.Fatalf("queued text prompt stole staged attachments: %+v", last)
	}
	if len(m2.attach.items) != 1 || m2.attach.items[0].Name != "for-later.png" {
		t.Fatalf("staged image should remain untouched for user's next turn, got %+v", m2.attach.items)
	}

	// [P1-3] 无参数 /resume（仅列表）不得清空暂存附件；带参数 /resume <id> 才清空。
	pumpTestCmd(t, m2, m2.handleSlash("/resume"))
	if len(m2.attach.items) != 1 {
		t.Fatalf("list-only /resume wiped staged attachments: len=%d", len(m2.attach.items))
	}
	pumpTestCmd(t, m2, m2.handleSlash("/resume sess-other"))
	if len(m2.attach.items) != 0 {
		t.Fatalf("/resume <id> did not clear staged attachments: len=%d", len(m2.attach.items))
	}

	// [P0-1] /attach ~ 不 panic 且返回错误提示。
	out := pumpTestCmd(t, m, m.handleSlash("/attach ~"))
	if !strings.Contains(out, m.msg.AttachPathInvalid) {
		t.Fatalf("expected AttachPathInvalid for '/attach ~', got %q", out)
	}
}

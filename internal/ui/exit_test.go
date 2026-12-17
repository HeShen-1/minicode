package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

// findLineIndex 返回包含 needle 的首个视图行号，未找到返回 -1。
func findLineIndex(lines []string, needle string) int {
	for i, l := range lines {
		if strings.Contains(l, needle) {
			return i
		}
	}
	return -1
}

// findLinePrefixIndex 返回以 prefix 开头的首个视图行号（精确匹配列 0 输入提示符 › ）。
func findLinePrefixIndex(lines []string, prefix string) int {
	for i, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return i
		}
	}
	return -1
}

// TestPickersRenderAboveTopDividerWithStableDockedComposer 验证：
// 1) @file、/ 命令菜单、optionPicker 全部渲染在顶部分隔线 ─── 上方；
// 2) 打开、过滤、收起 picker 时贴底输入框与状态栏行号零跳动；
// 3) 物理光标 Y 坐标始终与输入行严格对齐。
func TestPickersRenderAboveTopDividerWithStableDockedComposer(t *testing.T) {
	files := []string{
		"internal/ui/model.go",
		"internal/ui/view.go",
		"internal/ui/optionpicker.go",
		"cmd/minicode/ui_host.go",
	}
	m := newInteractTestModel(files, HostHooks{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
	_ = extractPrintText(m.Init())

	divider := strings.Repeat("─", 20)

	// 基准态（无 picker）：记录顶部分隔线、输入框、底部状态栏与光标 Y 行号。
	baseView := m.View()
	baseLines := strings.Split(ansi.Strip(baseView.Content), "\n")
	baseTopDiv := findLineIndex(baseLines, divider)
	baseInputIdx := findLineIndex(baseLines, "› ")
	baseStatusIdx := findLineIndex(baseLines, "● ")
	if baseTopDiv <= 0 || baseInputIdx != baseTopDiv+1 || baseStatusIdx <= baseInputIdx {
		t.Fatalf("unexpected base docked layout: topDiv=%d input=%d status=%d total=%d", baseTopDiv, baseInputIdx, baseStatusIdx, len(baseLines))
	}
	if baseView.Cursor == nil || baseView.Cursor.Y != baseInputIdx {
		t.Fatalf("base cursor = %+v, want Y=%d", baseView.Cursor, baseInputIdx)
	}

	// 1) 打开 @file 补全：候选项严格在顶部分隔线上方，输入框与光标行号零跳动。
	m.input.SetValue("@")
	m.input.MoveToEnd()
	pumpTestCmd(t, m, m.syncAtPicker())
	if !m.atPickerVisible() {
		t.Fatal("expected @file picker visible")
	}
	atView := m.View()
	atLines := strings.Split(ansi.Strip(atView.Content), "\n")
	atItemIdx := findLineIndex(atLines, "cmd/minicode/ui_host.go")
	atTopDiv := findLineIndex(atLines, divider)
	atInputIdx := findLineIndex(atLines, "› @")
	if atItemIdx < 0 || atItemIdx >= atTopDiv {
		t.Fatalf("@file item must render ABOVE top divider: itemIdx=%d topDiv=%d\n%s", atItemIdx, atTopDiv, ansi.Strip(atView.Content))
	}
	if atTopDiv != baseTopDiv || atInputIdx != baseInputIdx || len(atLines) != len(baseLines) {
		t.Fatalf("opening @file shifted docked composer: topDiv %d->%d, input %d->%d, total %d->%d",
			baseTopDiv, atTopDiv, baseInputIdx, atInputIdx, len(baseLines), len(atLines))
	}
	if atView.Cursor == nil || atView.Cursor.Y != atInputIdx {
		t.Fatalf("@file cursor = %+v, want Y=%d", atView.Cursor, atInputIdx)
	}

	// 过滤 @file 到 1 项：贴底输入框依然纹丝不动。
	m.input.SetValue("@optionpicker")
	m.input.MoveToEnd()
	_ = m.syncAtPicker()
	atFiltView := m.View()
	atFiltLines := strings.Split(ansi.Strip(atFiltView.Content), "\n")
	if idx := findLineIndex(atFiltLines, "› @optionpicker"); idx != baseInputIdx || atFiltView.Cursor == nil || atFiltView.Cursor.Y != baseInputIdx {
		t.Fatalf("filtering @file shifted composer/cursor: inputIdx=%d cursor=%+v want=%d", idx, atFiltView.Cursor, baseInputIdx)
	}

	// 2) 打开 '/' 命令菜单：菜单行严格位于顶部分隔线上方，光标仍对准输入框。
	m.input.SetValue("/")
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited("/")
	_ = m.syncAtPicker()
	slashView := m.View()
	slashLines := strings.Split(ansi.Strip(slashView.Content), "\n")
	slashItemIdx := findLineIndex(slashLines, "▸ /help")
	slashTopDiv := findLineIndex(slashLines, divider)
	slashInputIdx := findLineIndex(slashLines, "› /")
	if slashItemIdx < 0 || slashItemIdx >= slashTopDiv {
		t.Fatalf("slash menu must render ABOVE top divider: itemIdx=%d topDiv=%d", slashItemIdx, slashTopDiv)
	}
	if slashTopDiv != baseTopDiv || slashInputIdx != baseInputIdx {
		t.Fatalf("slash menu shifted docked composer: topDiv %d->%d, input %d->%d", baseTopDiv, slashTopDiv, baseInputIdx, slashInputIdx)
	}
	if slashView.Cursor == nil || slashView.Cursor.Y != slashInputIdx {
		t.Fatalf("slash menu cursor = %+v, want Y=%d", slashView.Cursor, slashInputIdx)
	}

	// 3) 打开 optionPicker（/effort）：选择器严格位于顶部分隔线上方，底部输入框不跳动。
	m.input.Reset()
	m.slashPicker.reset()
	_ = m.handleSlash("/effort")
	optView := m.View()
	optLines := strings.Split(ansi.Strip(optView.Content), "\n")
	optTitleIdx := findLineIndex(optLines, m.msg.PickerTitleEffort)
	optTopDiv := findLineIndex(optLines, divider)
	optInputIdx := findLineIndex(optLines, "› ")
	if optTitleIdx < 0 || optTitleIdx >= optTopDiv {
		t.Fatalf("optionPicker must render ABOVE top divider: titleIdx=%d topDiv=%d", optTitleIdx, optTopDiv)
	}
	if optTopDiv != baseTopDiv || optInputIdx != baseInputIdx || len(optLines) != len(baseLines) {
		t.Fatalf("optionPicker shifted docked composer: topDiv %d->%d, input %d->%d, total %d->%d",
			baseTopDiv, optTopDiv, baseInputIdx, optInputIdx, len(baseLines), len(optLines))
	}
}

func TestCleanExitPathsRenderEmptyViewAndDenyPendingApprovals(t *testing.T) {
	cases := []struct {
		name    string
		trigger func(m *Model) tea.Cmd
	}{
		{
			name: "/exit",
			trigger: func(m *Model) tea.Cmd {
				return m.handleSlash("/exit")
			},
		},
		{
			name: "/quit",
			trigger: func(m *Model) tea.Cmd {
				return m.handleSlash("/quit")
			},
		},
		{
			name: "idle Ctrl+C",
			trigger: func(m *Model) tea.Cmd {
				_, cmd := m.Update(keyPress('c', tea.ModCtrl, ""))
				return cmd
			},
		},
		{
			name: "empty-input Ctrl+D",
			trigger: func(m *Model) tea.Cmd {
				_, cmd := m.Update(keyPress('d', tea.ModCtrl, ""))
				return cmd
			},
		},
		{
			name: "externalQuitMsg",
			trigger: func(m *Model) tea.Cmd {
				_, cmd := m.Update(externalQuitMsg{})
				return cmd
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newInteractTestModel(nil, HostHooks{}, nil)
			m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
			_ = extractPrintText(m.Init())

			cmd := tc.trigger(m)
			if !isQuitCmd(m, cmd) {
				t.Fatalf("%s did not produce quit flush -> tea.QuitMsg", tc.name)
			}
			if !m.quitting {
				t.Fatalf("%s did not set m.quitting=true", tc.name)
			}
			v := m.View()
			if v.Content != "" || v.AltScreen || v.MouseMode != tea.MouseModeNone {
				t.Fatalf("%s quitting View = (content=%q alt=%v mouse=%v), want empty inline view", tc.name, v.Content, v.AltScreen, v.MouseMode)
			}
		})
	}

	// 非空输入按 Ctrl+D 不得退出；运行中按 Ctrl+D 不得退出。
	m := newInteractTestModel(nil, HostHooks{}, nil)
	m.input.SetValue("hello")
	m.input.MoveToEnd()
	_, cmd := m.Update(keyPress('d', tea.ModCtrl, ""))
	if m.quitting || isQuitCmd(m, cmd) {
		t.Fatal("Ctrl+D with non-empty input must not quit")
	}

	m.input.Reset()
	m.running = true
	_, cmd = m.Update(keyPress('d', tea.ModCtrl, ""))
	if m.quitting || isQuitCmd(m, cmd) {
		t.Fatal("Ctrl+D while running must not quit")
	}

	// 审批挂起时 /exit 必须立即拒绝审批、置 quitting=true 并返回空视图。
	replyCh := make(chan permission.AskResponse, 1)
	m.turnID = 77
	m.handleStreamItem(streamItem{
		turnID: 77,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "s-exit",
				CallID:    "c-exit",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"},
			},
			reply: replyCh,
		},
	})
	exitCmd := m.handleSlash("/exit")
	if exitCmd == nil || !m.quitting || m.View().Content != "" {
		t.Fatalf("/exit during approval did not enter clean quitting state")
	}
	select {
	case resp := <-replyCh:
		if resp.Decision != permission.OutcomeDeny {
			t.Fatalf("pending approval on /exit = %v, want deny", resp.Decision)
		}
	default:
		t.Fatal("pending approval was not resolved on /exit")
	}
}

func isQuitCmd(m *Model, cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); ok {
		return true
	}
	if _, ok := msg.(quitFlushMsg); ok {
		_, next := m.Update(msg)
		if next != nil {
			_, isQ := next().(tea.QuitMsg)
			return isQ
		}
	}
	return false
}

// TestShortScreen40x8And40x10PickerStability 回归 P1-2：
// 40×8 与 40×10 短屏（含带 Init 启动头和空历史两种场景）在空闲 -> 打开 /effort -> 过滤无匹配 -> 关闭 四态下，
// View() 高度严格恒定、输入行与顶部分隔线行号零跳动、零额外卷屏、宽不超 40。
func TestShortScreen40x8And40x10PickerStability(t *testing.T) {
	divider := strings.Repeat("─", 20)
	for _, h := range []int{8, 10} {
		for _, withInit := range []bool{false, true} {
			t.Run(fmt.Sprintf("40x%d_init=%v", h, withInit), func(t *testing.T) {
				m := newInteractTestModel(nil, HostHooks{}, nil)
				m.Update(tea.WindowSizeMsg{Width: 40, Height: h})
				if withInit {
					_ = extractPrintText(m.Init())
				}

				wantHeight := h - m.committedLines
				checkState := func(label string, expectCursor bool) (int, int) {
					t.Helper()
					v := m.View()
					lines := strings.Split(ansi.Strip(v.Content), "\n")
					if len(lines) != wantHeight {
						t.Fatalf("%s: View height = %d, want %d (committed=%d):\n%s", label, len(lines), wantHeight, m.committedLines, ansi.Strip(v.Content))
					}
					if m.viewScrolledAbove != 0 {
						t.Fatalf("%s: unexpected scroll overflow viewScrolledAbove=%d", label, m.viewScrolledAbove)
					}
					for i, l := range lines {
						if cw := ansi.StringWidth(l); cw > 40 {
							t.Errorf("%s line %d width %d > 40: %q", label, i, cw, l)
						}
					}
					topDiv := findLineIndex(lines, divider)
					inputIdx := findLinePrefixIndex(lines, "› ")
					if expectCursor && (v.Cursor == nil || v.Cursor.Y != inputIdx) {
						t.Fatalf("%s: cursor=%+v, want Y=%d", label, v.Cursor, inputIdx)
					}
					return topDiv, inputIdx
				}

				baseDiv, baseIn := checkState("idle", true)

				// 1) 横轴 /effort 滑块打开、左右滑动、关闭均不跳动。
				_ = m.handleSlash("/effort")
				openDiv, openIn := checkState("open /effort", false)
				if openDiv != baseDiv || openIn != baseIn {
					t.Fatalf("open /effort jumped composer: div %d->%d, input %d->%d", baseDiv, openDiv, baseIn, openIn)
				}
				m.Update(keyPress(tea.KeyRight, 0, ""))
				slideDiv, slideIn := checkState("slide /effort", false)
				if slideDiv != baseDiv || slideIn != baseIn {
					t.Fatalf("sliding /effort jumped composer: div %d->%d, input %d->%d", baseDiv, slideDiv, baseIn, slideIn)
				}
				m.Update(keyPress(tea.KeyEsc, 0, ""))
				closeEffortDiv, closeEffortIn := checkState("closed /effort", true)
				if closeEffortDiv != baseDiv || closeEffortIn != baseIn {
					t.Fatalf("closing /effort jumped composer: div %d->%d, input %d->%d", baseDiv, closeEffortDiv, baseIn, closeEffortIn)
				}

				// 2) optionPicker（/mode）打开、过滤 0 匹配、关闭同样零跳动。
				_ = m.handleSlash("/mode")
				modeDiv, modeIn := checkState("open /mode", false)
				if modeDiv != baseDiv || modeIn != baseIn {
					t.Fatalf("open /mode jumped composer: div %d->%d, input %d->%d", baseDiv, modeDiv, baseIn, modeIn)
				}
				for _, r := range "zzz" {
					m.Update(keyPress(r, 0, string(r)))
				}
				zeroDiv, zeroIn := checkState("filter 0 match", false)
				if zeroDiv != baseDiv || zeroIn != baseIn {
					t.Fatalf("0-match filter jumped composer: div %d->%d, input %d->%d", baseDiv, zeroDiv, baseIn, zeroIn)
				}

				m.Update(keyPress(tea.KeyEsc, 0, ""))
				closeDiv, closeIn := checkState("closed", true)
				if closeDiv != baseDiv || closeIn != baseIn {
					t.Fatalf("closing picker jumped composer: div %d->%d, input %d->%d", baseDiv, closeDiv, baseIn, closeIn)
				}
			})
		}
	}
}

// TestExternalCtxCancelCleanExitInIdleRunningAndApproval 回归 P1-3：
// 外部 ctx 取消（对应 SIGTERM）在空闲、回合运行中、审批挂起三种场景下均经空帧安全退出，
// 释放待决审批并返回 context.Canceled。
func TestExternalCtxCancelCleanExitInIdleRunningAndApproval(t *testing.T) {
	for _, mode := range []string{"idle", "running", "approval"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			turnStarted := make(chan struct{}, 1)
			approvalReturned := make(chan permission.GrantDecision, 1)
			r := stubRunner{fn: func(tCtx context.Context, req runner.TurnRequest, ask runner.PromptFunc, _ runner.EventFunc) runner.TurnResult {
				select {
				case turnStarted <- struct{}{}:
				default:
				}
				if mode == "approval" {
					resp, _ := ask(tCtx, permission.PromptRequest{
						SessionID: req.SessionID,
						CallID:    "call-sigterm",
						Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"},
					})
					approvalReturned <- resp.Decision
					return runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted, Err: tCtx.Err()}
				}
				<-tCtx.Done()
				return runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted, Err: tCtx.Err()}
			}}

			inR, inW := io.Pipe()
			defer inW.Close()
			opts := Options{
				Runner:        r,
				ModelName:     "test-model",
				Mode:          permission.ModeDefault,
				WorkDir:       "/tmp/work",
				Lang:          i18n.LangEN,
				Input:         inR,
				Output:        io.Discard,
				InitialWidth:  80,
				InitialHeight: 24,
			}
			if mode != "idle" {
				opts.InitialPrompt = "start turn"
			}

			errCh := make(chan error, 1)
			go func() {
				errCh <- Run(ctx, opts)
			}()

			if mode == "idle" {
				time.Sleep(80 * time.Millisecond)
			} else {
				select {
				case <-turnStarted:
					time.Sleep(80 * time.Millisecond)
				case <-time.After(3 * time.Second):
					t.Fatal("timed out waiting for turn start")
				}
			}
			cancel()

			select {
			case err := <-errCh:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Run error = %v, want context.Canceled", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("ui.Run did not exit after external ctx cancel")
			}

			if mode == "approval" {
				select {
				case dec := <-approvalReturned:
					if dec != permission.OutcomeDeny {
						t.Fatalf("approval decision on external cancel = %v, want deny", dec)
					}
				case <-time.After(time.Second):
					t.Fatal("PromptFunc did not unblock on external cancel")
				}
			}
		})
	}
}

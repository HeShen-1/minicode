package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/permission"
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
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newInteractTestModel(nil, HostHooks{}, nil)
			m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
			_ = extractPrintText(m.Init())

			cmd := tc.trigger(m)
			if cmd == nil {
				t.Fatalf("%s returned nil cmd, want tea.Quit", tc.name)
			}
			if _, ok := cmd().(tea.QuitMsg); !ok {
				t.Fatalf("%s cmd did not produce tea.QuitMsg", tc.name)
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
	if m.quitting || (cmd != nil && isQuitCmd(cmd)) {
		t.Fatal("Ctrl+D with non-empty input must not quit")
	}

	m.input.Reset()
	m.running = true
	_, cmd = m.Update(keyPress('d', tea.ModCtrl, ""))
	if m.quitting || (cmd != nil && isQuitCmd(cmd)) {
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

func isQuitCmd(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

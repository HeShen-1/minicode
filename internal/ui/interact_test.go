package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

func newInteractTestModel(files []string, hooks HostHooks, r runner.Runner) *Model {
	if r == nil {
		r = stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
			res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
			emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
			return res
		}}
	}
	return NewModel(Options{
		Runner:        r,
		SessionID:     "sess-interact",
		ModelName:     "test-model",
		Mode:          permission.ModeDefault,
		GateID:        "gate-interact",
		WorkDir:       "/repo/minicode",
		Lang:          i18n.LangEN,
		InitialWidth:  80,
		InitialHeight: 24,
		ListFiles: func(context.Context) ([]string, error) {
			return files, nil
		},
		Hooks: hooks,
	}, make(chan struct{}))
}

func TestAtPickerFuzzyMatchScoringAndSanitization(t *testing.T) {
	files := []string{
		"./internal/agent/agent.go",
		"internal/ui/model.go",
		"internal/runner/model.go",
		"docs/model_notes.md",
		"internal/ui/model_test.go",
		"\x1b[31mevil\x1b[0m/agent_helper.go",
	}
	m := newInteractTestModel(files, HostHooks{}, nil)
	m.input.SetValue("check @model.go")
	m.input.MoveToEnd()

	if !m.atPickerVisible() {
		t.Fatal("expected @file picker visible for @model.go")
	}
	if len(m.atPicker.matches) < 2 {
		t.Fatalf("expected >=2 matches, got %v", m.atPicker.matches)
	}
	// 文件名精确匹配（model.go）必须排在 model_test.go / model_notes.md 之前。
	if !strings.HasSuffix(m.atPicker.matches[0], "/model.go") {
		t.Fatalf("expected filename match */model.go first, got %v", m.atPicker.matches)
	}

	// 模糊子序列匹配（@mdl）与控制符净化（无 ESC 泄漏）。
	m.input.SetValue("@agnt")
	m.input.MoveToEnd()
	m.syncAtPicker()
	if !m.atPickerVisible() {
		t.Fatal("expected fuzzy subsequence match for @agnt")
	}
	for _, match := range m.atPicker.matches {
		if strings.Contains(match, "\x1b") {
			t.Fatalf("atPicker leaked control characters in filename: %q", match)
		}
	}
}

func TestAtPickerNavigationTabEnterAcceptAndLineRange(t *testing.T) {
	files := []string{
		"a1.go", "a2.go", "a3.go", "a4.go",
		"a5.go", "a6.go", "a7.go", "a8.go",
	}
	submitted := make(chan string, 2)
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		submitted <- req.Prompt
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}
	m := newInteractTestModel(files, HostHooks{}, r)
	m.input.SetValue("inspect @a")
	m.input.MoveToEnd()
	if !m.atPickerVisible() {
		t.Fatal("expected picker visible on @a")
	}

	// 向下移动 6 次（跨过 6 行窗口触发滚动），再向上移动 1 次，选中 a6.go（索引 5）。
	for i := 0; i < 6; i++ {
		m.Update(keyPress(tea.KeyDown, 0, ""))
	}
	m.Update(keyPress('p', tea.ModCtrl, ""))
	if m.atPicker.selected != 5 {
		t.Fatalf("selected index = %d, want 5", m.atPicker.selected)
	}

	// Tab 接受补全：替换 @a 为 @a6.go，光标紧贴末尾且候选框立即关闭，方便继续输入 :10-25。
	m.Update(keyPress(tea.KeyTab, 0, ""))
	if m.atPickerVisible() {
		t.Fatal("picker must close immediately after Tab acceptance")
	}
	if got := m.input.Value(); got != "inspect @a6.go" {
		t.Fatalf("after Tab input = %q, want %q", got, "inspect @a6.go")
	}

	m.input.InsertString(":10-25")
	if m.atPickerVisible() {
		t.Fatal("line range suffix :10-25 must not reopen @file picker")
	}
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	select {
	case got := <-submitted:
		if got != "inspect @a6.go:10-25" {
			t.Fatalf("submitted = %q, want %q", got, "inspect @a6.go:10-25")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for submitted prompt")
	}

	// 验证 Enter 也可以直接接受候选而不误提交未完成的提问。
	m.running = false
	m.input.SetValue("@a2")
	m.input.MoveToEnd()
	m.syncAtPicker()
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	select {
	case extra := <-submitted:
		t.Fatalf("Enter while picker open should accept path, not submit turn: got %q", extra)
	case <-time.After(50 * time.Millisecond):
	}
	if m.input.Value() != "@a2.go" {
		t.Fatalf("after Enter accept input = %q, want %q", m.input.Value(), "@a2.go")
	}
}

func TestAtPickerEscPriorityHeightBudgetAndApprovalSafety(t *testing.T) {
	files := make([]string, 0, 20)
	for i := 1; i <= 20; i++ {
		files = append(files, fmt.Sprintf("pkg/file_%02d_with_very_long_name_to_test_truncation.go", i))
	}
	m := newInteractTestModel(files, HostHooks{}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.running = true
	m.turnID = 3
	m.turnCancel = cancel

	m.input.SetValue("fix @file")
	m.input.MoveToEnd()
	if !m.atPickerVisible() {
		t.Fatal("expected picker visible while typing @file")
	}

	// 窄矮屏 40x8 / 40x10 / 40x16 下候选列表严格有界，不超视口宽高。
	for _, sz := range [][2]int{{40, 8}, {40, 10}, {40, 16}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) > sz[1] {
			t.Fatalf("size %v view height %d > %d:\n%s", sz, len(lines), sz[1], ansi.Strip(v.Content))
		}
		for idx, l := range lines {
			if cw := ansi.StringWidth(l); cw > sz[0] {
				t.Errorf("size %v line %d width %d > %d: %q", sz, idx, cw, sz[0], ansi.Strip(l))
			}
		}
	}

	// 第 1 次 Esc 关闭 @file 补全，绝不取消正在运行的回合。
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.atPickerVisible() {
		t.Fatal("first Esc must close @file picker")
	}
	if ctx.Err() != nil {
		t.Fatal("Esc closing @file picker must NOT cancel active turn")
	}

	// 输入新 @token 重新打开，随后收到审批请求：审批必须自动关闭 @file 补全并独占焦点。
	m.input.SetValue("fix @file_01")
	m.input.MoveToEnd()
	m.syncAtPicker()
	if !m.atPickerVisible() {
		t.Fatal("expected picker reopened on updated @token")
	}
	replyCh := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{
		turnID: 3,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "sess-interact",
				CallID:    "c-ap",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "go test ./..."},
			},
			reply: replyCh,
		},
	})
	if m.focus != focusApproval || m.atPickerVisible() {
		t.Fatalf("approval must take exclusive focus and close @file picker (focus=%v picker=%v)", m.focus, m.atPickerVisible())
	}
	// Tab 只能移动审批选项，不能触发 @file 补全。
	m.Update(keyPress(tea.KeyTab, 0, ""))
	if m.approval == nil || m.approval.Selected != 1 {
		t.Fatalf("Tab during approval should move approval selection, got %+v", m.approval)
	}
}

func TestSlashCommandsHostHooksAndUnknownCommandGuard(t *testing.T) {
	runnerCalls := 0
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		runnerCalls++
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}

	var calls []string
	hooks := HostHooks{
		OnNew: func(context.Context) (string, error) {
			calls = append(calls, "new")
			return "reset ok", nil
		},
		OnResume: func(_ context.Context, target string) (string, error) {
			calls = append(calls, "resume:"+target)
			return "resumed " + target, nil
		},
		OnModel: func(_ context.Context, name string) (string, string, error) {
			calls = append(calls, "model:"+name)
			if name == "bad" {
				return "", "", errors.New("unknown model")
			}
			return name, "", nil
		},
		OnCompact: func(context.Context) (string, error) {
			calls = append(calls, "compact")
			return "compacted 900 -> 300", nil
		},
		OnMode: func(_ context.Context, mode string) (string, string, error) {
			calls = append(calls, "mode:"+mode)
			return mode, "", nil
		},
		OnMCP: func(context.Context) (string, error) {
			calls = append(calls, "mcp")
			return "1 server connected", nil
		},
		OnInspect: func(_ context.Context, args string) (string, error) {
			calls = append(calls, "inspect:"+args)
			return "turn 1 · model=claude-sonnet", nil
		},
	}

	m := newInteractTestModel(nil, hooks, r)
	m.turnUsage = llm.Usage{Input: 500, Output: 120}

	// 1) /model 与 /mode 成功返回后立即刷新底部状态栏。
	m.handleSlash("/model claude-sonnet")
	m.handleSlash("/mode plan")
	bottom := ansi.Strip(m.View().Content)
	if !strings.Contains(bottom, "claude-sonnet") || !strings.Contains(bottom, "plan") {
		t.Fatalf("bottom status bar did not reflect updated model/mode:\n%s", bottom)
	}

	// 2) 失败的 /model 钩子不得篡改当前模型。
	errCmd := m.handleSlash("/model bad")
	if m.cfg.ModelName != "claude-sonnet" {
		t.Fatalf("failed OnModel mutated ModelName to %q", m.cfg.ModelName)
	}
	if !strings.Contains(ansi.Strip(fmt.Sprint(errCmd())), "unknown model") {
		t.Fatalf("expected error output from /model bad")
	}

	// 3) 覆盖全部其余极简命令。
	m.handleSlash("/resume s-42")
	m.handleSlash("/compact")
	m.handleSlash("/mcp")
	m.handleSlash("/inspect 2")
	m.handleSlash("/new")
	if m.turnUsage.Input != 0 || m.turnUsage.Output != 0 {
		t.Fatalf("/new should reset turnUsage, got %+v", m.turnUsage)
	}

	wantCalls := []string{
		"model:claude-sonnet", "mode:plan", "model:bad",
		"resume:s-42", "compact", "mcp", "inspect:2", "new",
	}
	if strings.Join(calls, ",") != strings.Join(wantCalls, ",") {
		t.Fatalf("hook call sequence = %v, want %v", calls, wantCalls)
	}

	// 4) 未知 /foo 在 en/zh 下均输出明确错误提示，且绝不送进 LLM。
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		m.setLang(lang)
		m.input.SetValue("/boguscmd")
		m.input.MoveToEnd()
		cmd := m.UpdateAndRunEnterForTest(t)
		out := ansi.Strip(fmt.Sprint(cmd()))
		if !strings.Contains(out, "/boguscmd") || !strings.Contains(out, "/help") {
			t.Fatalf("lang=%s unknown slash output missing command/help hint: %q", lang, out)
		}
	}
	if runnerCalls != 0 {
		t.Fatalf("unknown slash commands must NEVER be sent to LLM Runner, got %d calls", runnerCalls)
	}

	// 5) /help 涵盖蓝图 §8 全部极简命令，/exit 返回 tea.Quit。
	helpOut := ansi.Strip(fmt.Sprint(m.handleSlash("/help")()))
	for _, cmdName := range []string{"/help", "/new", "/resume", "/model", "/compact", "/mode", "/mcp", "/lang", "/inspect", "/exit"} {
		if !strings.Contains(helpOut, cmdName) {
			t.Fatalf("/help missing command %q:\n%s", cmdName, helpOut)
		}
	}
	exitCmd := m.handleSlash("/exit")
	if exitCmd == nil {
		t.Fatal("/exit must return sequence with tea.Quit")
	}
}

func (m *Model) UpdateAndRunEnterForTest(t *testing.T) tea.Cmd {
	t.Helper()
	_, cmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	if cmd == nil {
		t.Fatal("expected non-nil command from Enter")
	}
	return cmd
}

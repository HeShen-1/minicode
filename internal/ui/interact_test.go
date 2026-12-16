package ui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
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

// pumpTestCmd 执行 Update/handleSlash 返回的异步 tea.Cmd（含 BatchMsg 与 Sequence 切片），
// 将加载结果与钩子回执反馈回 Model，并收集打印输出文本。
func pumpTestCmd(t *testing.T, m *Model, cmd tea.Cmd) string {
	t.Helper()
	if cmd == nil {
		return ""
	}
	var out strings.Builder
	var walk func(c tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if msg == nil {
			return
		}
		switch v := msg.(type) {
		case tea.BatchMsg:
			for _, sub := range v {
				walk(sub)
			}
		case atFilesLoadedMsg, optionPickerLoadedMsg, hookResultMsg, initialPromptMsg, attachLoadedMsg, streamItem, streamBatchMsg, streamClosedMsg:
			_, follow := m.Update(msg)
			walk(follow)
		default:
			rv := reflect.ValueOf(msg)
			if rv.Kind() == reflect.Slice && rv.Type().Elem() == reflect.TypeOf((tea.Cmd)(nil)) {
				for i := 0; i < rv.Len(); i++ {
					walk(rv.Index(i).Interface().(tea.Cmd))
				}
				return
			}
			out.WriteString(ansi.Strip(fmt.Sprint(msg)))
		}
	}
	walk(cmd)
	return out.String()
}

func syncAtPickerForTest(t *testing.T, m *Model) {
	t.Helper()
	pumpTestCmd(t, m, m.syncAtPicker())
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
	syncAtPickerForTest(t, m)

	if !m.atPickerVisible() {
		t.Fatal("expected @file picker visible for @model.go")
	}
	if len(m.atPicker.matches) < 2 {
		t.Fatalf("expected >=2 matches, got %v", m.atPicker.matches)
	}
	if !strings.HasSuffix(m.atPicker.matches[0], "/model.go") {
		t.Fatalf("expected filename match */model.go first, got %v", m.atPicker.matches)
	}

	m.input.SetValue("@agnt")
	m.input.MoveToEnd()
	syncAtPickerForTest(t, m)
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
	syncAtPickerForTest(t, m)
	if !m.atPickerVisible() {
		t.Fatal("expected picker visible on @a")
	}

	for i := 0; i < 6; i++ {
		m.Update(keyPress(tea.KeyDown, 0, ""))
	}
	m.Update(keyPress('p', tea.ModCtrl, ""))
	if m.atPicker.selected != 5 {
		t.Fatalf("selected index = %d, want 5", m.atPicker.selected)
	}

	m.Update(keyPress(tea.KeyTab, 0, ""))
	if m.atPickerVisible() {
		t.Fatal("picker must close immediately after Tab acceptance")
	}
	if got := m.input.Value(); got != "inspect @a6.go" {
		t.Fatalf("after Tab input = %q, want %q", got, "inspect @a6.go")
	}

	m.input.InsertString(":10-25")
	syncAtPickerForTest(t, m)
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

	m.running = false
	m.input.SetValue("@a2")
	m.input.MoveToEnd()
	syncAtPickerForTest(t, m)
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
	syncAtPickerForTest(t, m)
	if !m.atPickerVisible() {
		t.Fatal("expected picker visible while typing @file")
	}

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

	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.atPickerVisible() {
		t.Fatal("first Esc must close @file picker")
	}
	if ctx.Err() != nil {
		t.Fatal("Esc closing @file picker must NOT cancel active turn")
	}

	m.input.SetValue("fix @file_01")
	m.input.MoveToEnd()
	syncAtPickerForTest(t, m)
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

	pumpTestCmd(t, m, m.handleSlash("/model claude-sonnet"))
	pumpTestCmd(t, m, m.handleSlash("/mode plan"))
	bottom := ansi.Strip(m.View().Content)
	if !strings.Contains(bottom, "claude-sonnet") || !strings.Contains(bottom, "plan") {
		t.Fatalf("bottom status bar did not reflect updated model/mode:\n%s", bottom)
	}

	errOut := pumpTestCmd(t, m, m.handleSlash("/model bad"))
	if m.cfg.ModelName != "claude-sonnet" {
		t.Fatalf("failed OnModel mutated ModelName to %q", m.cfg.ModelName)
	}
	if !strings.Contains(errOut, "unknown model") {
		t.Fatalf("expected error output from /model bad, got %q", errOut)
	}

	pumpTestCmd(t, m, m.handleSlash("/resume s-42"))
	pumpTestCmd(t, m, m.handleSlash("/compact"))
	pumpTestCmd(t, m, m.handleSlash("/mcp"))
	pumpTestCmd(t, m, m.handleSlash("/inspect 2"))
	pumpTestCmd(t, m, m.handleSlash("/new"))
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

	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		m.setLang(lang)
		m.input.SetValue("/boguscmd")
		m.input.MoveToEnd()
		out := pumpTestCmd(t, m, m.UpdateAndRunEnterForTest(t))
		if !strings.Contains(out, "/boguscmd") || !strings.Contains(out, "/help") {
			t.Fatalf("lang=%s unknown slash output missing command/help hint: %q", lang, out)
		}
	}
	if runnerCalls != 0 {
		t.Fatalf("unknown slash commands must NEVER be sent to LLM Runner, got %d calls", runnerCalls)
	}

	helpOut := pumpTestCmd(t, m, m.handleSlash("/help"))
	for _, cmdName := range []string{"/help", "/new", "/resume", "/model", "/compact", "/mode", "/mcp", "/lang", "/inspect", "/exit"} {
		if !strings.Contains(helpOut, cmdName) {
			t.Fatalf("/help missing command %q:\n%s", cmdName, helpOut)
		}
	}
	if exitCmd := m.handleSlash("/exit"); exitCmd == nil {
		t.Fatal("/exit must return sequence with tea.Quit")
	}
}

func TestSlashLanguageAlias(t *testing.T) {
	m := newInteractTestModel(nil, HostHooks{}, nil)

	if matches := matchingSlashCommands("/langu"); len(matches) != 1 || matches[0] != "/language" {
		t.Fatalf("matchingSlashCommands(/langu) = %v, want [/language]", matches)
	}

	out := pumpTestCmd(t, m, m.handleSlash("/language zh"))
	if m.lang != i18n.LangZH || !strings.Contains(out, i18n.For(i18n.LangZH).SlashLangChanged) {
		t.Fatalf("/language zh failed: lang=%q out=%q", m.lang, out)
	}

	// Alias must also work while a turn is running.
	m.running = true
	out = pumpTestCmd(t, m, m.handleSlash("/language en"))
	if m.lang != i18n.LangEN || !strings.Contains(out, i18n.For(i18n.LangEN).SlashLangChanged) {
		t.Fatalf("/language en while running failed: lang=%q out=%q", m.lang, out)
	}

	_ = m.handleSlash("/language")
	if !m.optionPickerVisible() || m.optionPicker.kind != pickerLang {
		t.Fatalf("/language expected lang picker, got visible=%v kind=%v", m.optionPickerVisible(), m.optionPicker.kind)
	}
	m.Update(keyPress(tea.KeyEsc, 0, ""))
}

func (m *Model) UpdateAndRunEnterForTest(t *testing.T) tea.Cmd {
	t.Helper()
	_, cmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	if cmd == nil {
		t.Fatal("expected non-nil command from Enter")
	}
	return cmd
}

func TestRound3NoQueueDuringHooksAndClearOnSessionSwitch(t *testing.T) {
	newStarted := make(chan struct{}, 1)
	releaseNew := make(chan struct{})
	submitted := make(chan string, 4)

	m := newInteractTestModel(nil, HostHooks{
		OnNew: func(context.Context) (string, error) {
			newStarted <- struct{}{}
			<-releaseNew
			return "session reset", nil
		},
	}, stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		submitted <- req.Prompt
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}})

	m.queuedPrompt = "stale-pre-new"
	m.retainedDraft = "stale-retained"

	// 1) 发起异步 /new 钩子，期间按下 Enter 输入 "old prompt" 不得写入 queuedPrompt。
	m.input.SetValue("/new")
	m.input.MoveToEnd()
	_, hookCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	hookResCh := make(chan tea.Msg, 1)
	go func() { hookResCh <- hookCmd() }()
	<-newStarted

	m.input.SetValue("old prompt")
	m.input.MoveToEnd()
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if m.input.Value() != "old prompt" {
		t.Fatalf("Enter during hookBusy modified draft: %q", m.input.Value())
	}
	if m.queuedPrompt != "stale-pre-new" {
		t.Fatalf("Enter during hookBusy must not overwrite queuedPrompt: %q", m.queuedPrompt)
	}

	// 2) /new 成功后清空一切残留队列与暂存草稿，首轮提交 "new prompt" 绝不自动触发 "old prompt"。
	close(releaseNew)
	m.Update(<-hookResCh)
	if m.queuedPrompt != "" || m.retainedDraft != "" {
		t.Fatalf("/new success did not clear queue/retainedDraft: queued=%q retained=%q", m.queuedPrompt, m.retainedDraft)
	}

	m.input.SetValue("new prompt")
	m.input.MoveToEnd()
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if got := <-submitted; got != "new prompt" {
		t.Fatalf("submitted = %q, want %q", got, "new prompt")
	}
	m.finishTurn(&runner.TurnResult{SessionID: "sess-interact", Outcome: runner.TurnOK})
	select {
	case extra := <-submitted:
		t.Fatalf("unexpected auto-dispatched prompt %q after TurnOK", extra)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestRound3RetainedDraftRecoverySendAndEscDiscard(t *testing.T) {
	submitted := make(chan string, 2)
	m := newInteractTestModel(nil, HostHooks{}, stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		submitted <- req.Prompt
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}})

	m.retainedDraft = "recovered overflow prompt"
	m.queueOverflowWarn = true
	viewPlain := ansi.Strip(m.View().Content)
	if !strings.Contains(viewPlain, "Enter on empty to send") || !strings.Contains(viewPlain, "Esc to discard") {
		t.Fatalf("missing retainedDraft recovery hint in View:\n%s", viewPlain)
	}

	// 空输入框下按 Enter 直接发送 retainedDraft。
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if m.retainedDraft != "" || m.queueOverflowWarn {
		t.Fatalf("sending retainedDraft did not clear state: retained=%q warn=%v", m.retainedDraft, m.queueOverflowWarn)
	}
	select {
	case got := <-submitted:
		if got != "recovered overflow prompt" {
			t.Fatalf("submitted = %q, want %q", got, "recovered overflow prompt")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for retainedDraft submission")
	}

	// 空闲时按 Esc 丢弃 retainedDraft。
	m.finishTurn(&runner.TurnResult{SessionID: "sess-interact", Outcome: runner.TurnOK})
	m.retainedDraft = "discard me"
	m.queueOverflowWarn = true
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.retainedDraft != "" || m.queueOverflowWarn {
		t.Fatalf("Esc when idle did not discard retainedDraft: retained=%q warn=%v", m.retainedDraft, m.queueOverflowWarn)
	}
}

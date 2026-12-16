package ui

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
)

func TestOptionPickerAllSixInteractiveSlashCommands(t *testing.T) {
	var (
		gotModel  string
		gotEffort string
		gotMode   string
		gotResume string
		gotLang   i18n.Lang
	)
	hooks := HostHooks{
		ListModels: func(context.Context) ([]OptionItem, error) {
			return []OptionItem{
				{Value: "anthropic", Label: "anthropic · claude-sonnet", Description: "anthropic · key ready", Active: true},
				{Value: "glm", Label: "glm · glm-5", Description: "openai-compat · key ready"},
				{Value: "deepseek", Label: "deepseek · deepseek-chat", Description: "openai-compat · [missing DEEPSEEK_API_KEY]", Disabled: true},
			}, nil
		},
		OnModel: func(_ context.Context, name string) (string, string, error) {
			gotModel = name
			return "glm-5", "Model: glm-5", nil
		},
		OnEffort: func(_ context.Context, level string) (string, string, error) {
			gotEffort = level
			return level, "", nil
		},
		OnMode: func(_ context.Context, mode string) (string, string, error) {
			gotMode = mode
			return mode, "", nil
		},
		ListSessions: func(context.Context) ([]OptionItem, error) {
			return []OptionItem{
				{Value: "20261216-140000_first", Label: "20261216-140000_first", Description: "2026-12-16 14:00 · 3 turns", Active: true},
				{Value: "20261216-150000_second", Label: "20261216-150000_second", Description: "2026-12-16 15:00 · 5 turns"},
			}, nil
		},
		OnResume: func(_ context.Context, target string) (string, error) {
			gotResume = target
			return "Resumed " + target, nil
		},
		OnLangChange: func(lang i18n.Lang) {
			gotLang = lang
		},
	}

	m := newInteractTestModel(nil, hooks, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.turnUsage = llm.Usage{Input: 300, Output: 100}
	m.lastThinkingText = "verify invariants"
	m.lastThinkingDurMS = 1200

	// 1) /model 异步加载 -> 过滤 "glm" -> Enter 确认热切模型并刷新状态栏。
	pumpTestCmd(t, m, m.handleSlash("/model"))
	if !m.optionPickerVisible() || m.optionPicker.kind != pickerModel {
		t.Fatalf("/model did not open picker: visible=%v kind=%v", m.optionPickerVisible(), m.optionPicker.kind)
	}
	if sel, ok := m.optionPicker.selectedItem(); !ok || sel.Value != "anthropic" {
		t.Fatalf("/model did not pre-select active item: %+v, %v", sel, ok)
	}
	for _, r := range "glm" {
		m.Update(keyPress(r, 0, string(r)))
	}
	viewPlain := ansi.Strip(m.View().Content)
	if !strings.Contains(viewPlain, "filter: glm") || !strings.Contains(viewPlain, "glm-5") {
		t.Fatalf("filtered /model view missing filter/match:\n%s", viewPlain)
	}
	_, confirmCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, confirmCmd)
	if gotModel != "glm" || m.cfg.ModelName != "glm-5" || m.optionPickerVisible() {
		t.Fatalf("/model confirm failed: got=%q model=%q visible=%v", gotModel, m.cfg.ModelName, m.optionPickerVisible())
	}

	// 2) /effort 打开 6 档选择器，移动并选中 high，底部状态栏显示 effort:high；窄屏 (<60) 隐藏 effort。
	_ = m.handleSlash("/effort")
	if !m.optionPickerVisible() || len(m.optionPicker.items) != 6 {
		t.Fatalf("/effort picker expected 6 levels, got visible=%v len=%d", m.optionPickerVisible(), len(m.optionPicker.items))
	}
	m.Update(keyPress(tea.KeyDown, 0, "")) // low
	m.Update(keyPress(tea.KeyDown, 0, "")) // medium
	m.Update(keyPress(tea.KeyDown, 0, "")) // high
	_, effCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, effCmd)
	if gotEffort != "high" || m.currentEffort() != "high" {
		t.Fatalf("/effort confirm = (hook=%q, model=%q), want high", gotEffort, m.currentEffort())
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "effort:high") {
		t.Fatalf("wide bottom bar missing effort:high:\n%s", ansi.Strip(m.View().Content))
	}
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 24})
	if strings.Contains(ansi.Strip(m.View().Content), "effort:high") {
		t.Fatalf("narrow (<60) bottom bar should omit effort:high:\n%s", ansi.Strip(m.View().Content))
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})

	// 3) /mode 打开 4 档选择器，选中 work 生效。
	_ = m.handleSlash("/mode")
	if !m.optionPickerVisible() || len(m.optionPicker.items) != 4 {
		t.Fatalf("/mode picker expected 4 modes, got visible=%v len=%d", m.optionPickerVisible(), len(m.optionPicker.items))
	}
	m.Update(keyPress(tea.KeyDown, 0, "")) // work
	_, modeCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, modeCmd)
	if gotMode != "work" || m.currentMode() != permission.ModeWork {
		t.Fatalf("/mode confirm = (hook=%q, mode=%q), want work", gotMode, m.currentMode())
	}

	// 4) /resume 异步加载会话清单，选第二项恢复并清空旧用量与思考缓存。
	pumpTestCmd(t, m, m.handleSlash("/resume"))
	if !m.optionPickerVisible() || len(m.optionPicker.items) != 2 {
		t.Fatalf("/resume picker expected 2 sessions, got visible=%v len=%d", m.optionPickerVisible(), len(m.optionPicker.items))
	}
	m.Update(keyPress('n', tea.ModCtrl, "")) // second session
	_, resCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, resCmd)
	if gotResume != "20261216-150000_second" || m.turnUsage.Input != 0 || m.lastThinkingText != "" {
		t.Fatalf("/resume confirm failed: got=%q usage=%+v think=%q", gotResume, m.turnUsage, m.lastThinkingText)
	}

	// 5) /lang 打开双语选择器，切到 zh 并触发 OnLangChange。
	_ = m.handleSlash("/lang")
	m.Update(keyPress(tea.KeyDown, 0, "")) // zh
	_, langCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, langCmd)
	if m.lang != i18n.LangZH || gotLang != i18n.LangZH {
		t.Fatalf("/lang picker confirm = (lang=%q, hook=%q), want zh", m.lang, gotLang)
	}

	// 6) /thinking 打开 3 项选择器，选中 on 开启自动展开。
	_ = m.handleSlash("/thinking")
	m.Update(keyPress(tea.KeyUp, 0, "")) // off(2) -> on(1)
	_, thinkCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, thinkCmd)
	if !m.expandThinking {
		t.Fatal("/thinking picker selecting 'on' did not enable expandThinking")
	}
}

func TestOptionPickerFilterCancelCtrlCAndAsyncEpochGuard(t *testing.T) {
	firstStarted := make(chan struct{}, 1)
	firstBlock := make(chan struct{})
	firstDone := make(chan tea.Msg, 1)
	secondDone := make(chan tea.Msg, 1)
	var callNum atomic.Int32

	hooks := HostHooks{
		ListModels: func(ctx context.Context) ([]OptionItem, error) {
			if callNum.Add(1) == 1 {
				firstStarted <- struct{}{}
				<-firstBlock
				return []OptionItem{{Value: "stale-model", Label: "stale-model"}}, nil
			}
			return []OptionItem{{Value: "fresh-model", Label: "fresh-model", Active: true}}, nil
		},
	}

	m := newInteractTestModel(nil, hooks, nil)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
	m.retainedDraft = "keep-me"

	// 启动第 1 次异步加载后按 Esc 取消：绝不丢弃 retainedDraft，且晚到旧结果必须被 epoch 拦截。
	cmd1 := m.handleSlash("/model")
	if !m.optionPicker.loading || !strings.Contains(ansi.Strip(m.View().Content), m.msg.PickerLoading) {
		t.Fatalf("expected loading indicator while ListModels in flight:\n%s", ansi.Strip(m.View().Content))
	}
	go func() { firstDone <- cmd1() }()
	<-firstStarted

	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.optionPickerVisible() || m.optionPicker.loading {
		t.Fatal("Esc must close loading optionPicker")
	}
	if m.retainedDraft != "keep-me" {
		t.Fatalf("Esc on optionPicker mutated retainedDraft: %q", m.retainedDraft)
	}

	// 发起第 2 次加载，释放第 1 次旧结果并回放：旧结果不得覆盖或打开 stale-model。
	cmd2 := m.handleSlash("/model")
	go func() { secondDone <- cmd2() }()
	close(firstBlock)
	m.Update(<-firstDone)
	if !m.optionPicker.loading || len(m.optionPicker.items) != 0 {
		t.Fatalf("stale load response polluted active picker: loading=%v items=%+v", m.optionPicker.loading, m.optionPicker.items)
	}

	// 第 2 次结果抵达：正确展示 fresh-model。
	m.Update(<-secondDone)
	if m.optionPicker.loading || len(m.optionPicker.items) != 1 || m.optionPicker.items[0].Value != "fresh-model" {
		t.Fatalf("fresh load response not applied: loading=%v items=%+v", m.optionPicker.loading, m.optionPicker.items)
	}

	// 输入不匹配过滤词显示无匹配提示，Backspace / Ctrl+U 可恢复；Ctrl+C 仅关闭选择器绝不退出程序。
	for _, r := range "zzz" {
		m.Update(keyPress(r, 0, string(r)))
	}
	if !strings.Contains(ansi.Strip(m.View().Content), m.msg.PickerNoMatch) {
		t.Fatalf("expected no-match message:\n%s", ansi.Strip(m.View().Content))
	}
	m.Update(keyPress(tea.KeyBackspace, 0, ""))
	if m.optionPicker.filter != "zz" {
		t.Fatalf("Backspace filter = %q, want zz", m.optionPicker.filter)
	}
	m.Update(keyPress('u', tea.ModCtrl, ""))
	if m.optionPicker.filter != "" || len(m.optionPicker.filtered) != 1 {
		t.Fatalf("Ctrl+U did not clear filter: filter=%q filtered=%d", m.optionPicker.filter, len(m.optionPicker.filtered))
	}
	_, ctrlCCmd := m.Update(keyPress('c', tea.ModCtrl, ""))
	if ctrlCCmd != nil || m.quitting || m.optionPickerVisible() {
		t.Fatalf("Ctrl+C with open picker must only close picker without quitting: cmd=%v quitting=%v visible=%v", ctrlCCmd != nil, m.quitting, m.optionPickerVisible())
	}
}

func TestOptionPickerBudget40x8AndApprovalFocusIsolation(t *testing.T) {
	m := newInteractTestModel(nil, HostHooks{
		ListSessions: func(context.Context) ([]OptionItem, error) {
			return nil, errors.New("disk offline")
		},
	}, nil)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 8})

	// 异步加载错误必须干净关闭选择器并打印错误。
	errOut := pumpTestCmd(t, m, m.handleSlash("/resume"))
	if m.optionPickerVisible() || !strings.Contains(errOut, "disk offline") {
		t.Fatalf("ListSessions error handling failed: visible=%v out=%q", m.optionPickerVisible(), errOut)
	}

	// 40x8 短窄屏下遍历 6 档 /effort，高度严格 <= 8，行宽严格 <= 40，选中项始终可见。
	_ = m.handleSlash("/effort")
	for step := 0; step < len(validEffortLevels); step++ {
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) > 8 {
			t.Fatalf("40x8 step %d height %d > 8:\n%s", step, len(lines), ansi.Strip(v.Content))
		}
		for i, l := range lines {
			if cw := ansi.StringWidth(l); cw > 40 {
				t.Errorf("40x8 step %d line %d width %d > 40: %q", step, i, cw, ansi.Strip(l))
			}
		}
		sel, ok := m.optionPicker.selectedItem()
		if !ok || !strings.Contains(ansi.Strip(v.Content), "▸ ") || !strings.Contains(ansi.Strip(v.Content), sel.Label) {
			t.Fatalf("40x8 step %d selected %q missing:\n%s", step, sel.Label, ansi.Strip(v.Content))
		}
		m.Update(keyPress(tea.KeyDown, 0, ""))
	}

	// 审批请求到达必须立刻关闭 optionPicker 并抢占独占焦点，严禁渲染任何选择器。
	m.running = true
	m.turnID = 55
	replyCh := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{
		turnID: 55,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "s-55",
				CallID:    "c-55",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "rm -rf /tmp/x"},
			},
			reply: replyCh,
		},
	})
	if m.focus != focusApproval || m.optionPickerVisible() || m.optionPicker.active {
		t.Fatalf("approval must close optionPicker and take focus: focus=%v active=%v", m.focus, m.optionPicker.active)
	}
	viewPlain := ansi.Strip(m.View().Content)
	if strings.Contains(viewPlain, m.msg.PickerTitleEffort) {
		t.Fatalf("View rendered optionPicker during active approval:\n%s", viewPlain)
	}
	if len(strings.Split(m.View().Content, "\n")) > 8 {
		t.Fatalf("40x8 approval View exceeded height 8:\n%s", viewPlain)
	}
}

func TestEffortSlashStandaloneValidationAndBusyGuard(t *testing.T) {
	m := newInteractTestModel(nil, HostHooks{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})

	out := pumpTestCmd(t, m, m.handleSlash("/effort HIGH"))
	if m.currentEffort() != "high" || !strings.Contains(out, "high") {
		t.Fatalf("/effort HIGH failed: effort=%q out=%q", m.currentEffort(), out)
	}

	badOut := pumpTestCmd(t, m, m.handleSlash("/effort turbo"))
	if m.currentEffort() != "high" || !strings.Contains(badOut, "/effort") {
		t.Fatalf("invalid /effort mutated state: effort=%q out=%q", m.currentEffort(), badOut)
	}

	m.running = true
	busyOut := pumpTestCmd(t, m, m.handleSlash("/effort max"))
	if m.currentEffort() != "high" || !strings.Contains(busyOut, m.msg.SlashBusyBlocked) {
		t.Fatalf("busy /effort should be blocked: effort=%q out=%q", m.currentEffort(), busyOut)
	}
}

// TestLateEscAfterSuccessfulModelModeEffortHookSyncsUIState 回归 P1-5：
// OnModel / OnMode / OnEffort 已在引擎完成状态写入（err == nil）但在回执前遇到晚到 Esc 取消，
// UI 状态栏仍必须同步到最新值，绝不与引擎脱节。
func TestLateEscAfterSuccessfulModelModeEffortHookSyncsUIState(t *testing.T) {
	hooks := HostHooks{
		OnModel: func(context.Context, string) (string, string, error) {
			return "late-model", "", nil
		},
		OnEffort: func(context.Context, string) (string, string, error) {
			return "xhigh", "", nil
		},
		OnMode: func(context.Context, string) (string, string, error) {
			return string(permission.ModeWork), "", nil
		},
	}
	m := newInteractTestModel(nil, hooks, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})

	for _, cmdLine := range []string{"/model late-model", "/effort xhigh", "/mode work"} {
		hookCmd := m.handleSlash(cmdLine)
		if hookCmd == nil || !m.hookBusy {
			t.Fatalf("%s did not start async hook", cmdLine)
		}
		// 模拟引擎已完成提交、回执尚未送达前用户按 Esc。
		resMsg := hookCmd()
		m.Update(keyPress(tea.KeyEsc, 0, ""))
		if !m.hookCanceled {
			t.Fatalf("%s Esc did not mark hookCanceled", cmdLine)
		}
		_, outCmd := m.Update(resMsg)
		out := pumpTestCmd(t, m, outCmd)
		if !strings.Contains(out, m.msg.TurnInterrupted) {
			t.Fatalf("%s late Esc output = %q, want interrupted notice", cmdLine, out)
		}
	}

	if m.cfg.ModelName != "late-model" || m.currentEffort() != "xhigh" || m.currentMode() != permission.ModeWork {
		t.Fatalf("late Esc desynced UI state: model=%q effort=%q mode=%q", m.cfg.ModelName, m.currentEffort(), m.currentMode())
	}
	viewPlain := ansi.Strip(m.View().Content)
	for _, want := range []string{"late-model", "effort:xhigh", "work"} {
		if !strings.Contains(viewPlain, want) {
			t.Fatalf("bottom bar missing synced %q after late Esc:\n%s", want, viewPlain)
		}
	}
}

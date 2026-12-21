package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/runner"
)

func TestSlashInitCatalogAndHelp(t *testing.T) {
	if matches := matchingSlashCommands("/ini"); len(matches) != 1 || matches[0] != "/init" {
		t.Fatalf("matchingSlashCommands(\"/ini\") = %v, want [/init]", matches)
	}
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		m := newInteractTestModel(nil, HostHooks{}, nil)
		m.setLang(lang)
		m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
		helpOut := pumpTestCmd(t, m, m.handleSlash("/help"))
		if !strings.Contains(helpOut, "/init") || !strings.Contains(helpOut, i18n.For(lang).SlashDescInit) {
			t.Fatalf("lang=%s /help missing /init entry:\n%s", lang, helpOut)
		}
	}
}

func TestSlashInitFreshTurnDisplayAndPreservesStagedAttachments(t *testing.T) {
	var (
		gotMode string
		gotReqs []runner.TurnRequest
	)
	fullPrompt := "INTERNAL_INIT_INSTRUCTIONS_SHOULD_NOT_DUMP_TO_SCROLLBACK\n<untrusted_workspace_scan>\n  - go.mod\n</untrusted_workspace_scan>"
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		gotReqs = append(gotReqs, req)
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTextDelta, Text: "Generated AGENTS.md"})
		emit(runner.Event{Kind: runner.EventTextFinalized, Text: "Generated AGENTS.md"})
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}
	hooks := HostHooks{
		OnInit: func(_ context.Context, mode string) (InitPlan, error) {
			gotMode = mode
			return InitPlan{
				Display:     "/init",
				Prompt:      fullPrompt,
				WritePolicy: &runner.WriteTargetPolicy{RelPath: "AGENTS.md", ForbidExist: true, ForbidSymlink: true},
			}, nil
		},
	}

	m := newInteractTestModel(nil, hooks, r)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
	// 预先暂存一张图片，验证 /init 绝不窃取用户的待发送附件。
	m.attach.items = []llm.ImageData{{
		Name:   "diagram.png",
		MIME:   "image/png",
		Base64: "AAAA",
	}}

	out := pumpTestCmd(t, m, m.handleSlash("/init"))
	if gotMode != "" {
		t.Fatalf("OnInit mode = %q, want empty", gotMode)
	}
	if len(gotReqs) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(gotReqs))
	}
	if gotReqs[0].Prompt != fullPrompt {
		t.Fatalf("runner prompt = %q, want fullPrompt", gotReqs[0].Prompt)
	}
	if !gotReqs[0].SkipReferences {
		t.Fatal("/init turn must set SkipReferences=true to block @file expansion")
	}
	if gotReqs[0].WritePolicy == nil || gotReqs[0].WritePolicy.RelPath != "AGENTS.md" || !gotReqs[0].WritePolicy.ForbidExist || !gotReqs[0].WritePolicy.ForbidSymlink {
		t.Fatalf("/init turn missing WritePolicy: %+v", gotReqs[0].WritePolicy)
	}
	if len(gotReqs[0].Attachments) != 0 {
		t.Fatalf("/init turn must not carry staged attachments, got %d", len(gotReqs[0].Attachments))
	}
	if len(m.attach.items) != 1 || m.attach.items[0].Name != "diagram.png" {
		t.Fatalf("/init must preserve staged attachments, got %+v", m.attach.items)
	}
	if !strings.Contains(out, "› /init") {
		t.Fatalf("scrollback missing concise '› /init' prompt:\n%s", out)
	}
	if strings.Contains(out, "INTERNAL_INIT_INSTRUCTIONS_SHOULD_NOT_DUMP_TO_SCROLLBACK") {
		t.Fatalf("scrollback must not dump giant internal init prompt:\n%s", out)
	}
}

func TestSlashInitExistingConfirmPickerCancelEscUpdateOverwrite(t *testing.T) {
	var (
		initModes []string
		gotReqs   []runner.TurnRequest
	)
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		gotReqs = append(gotReqs, req)
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}
	hooks := HostHooks{
		OnInit: func(_ context.Context, mode string) (InitPlan, error) {
			initModes = append(initModes, mode)
			if mode == "" {
				return InitPlan{NeedsConfirm: true}, nil
			}
			return InitPlan{
				Display: "/init " + mode,
				Prompt:  "PROMPT_FOR_" + mode,
			}, nil
		},
	}

	m := newInteractTestModel(nil, hooks, r)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.retainedDraft = "keep-draft"

	// 1) 裸 /init 命中既有 AGENTS.md -> 打开 pickerInit（update / overwrite / cancel）。
	pumpTestCmd(t, m, m.handleSlash("/init"))
	if !m.optionPickerVisible() || m.optionPicker.kind != pickerInit || len(m.optionPicker.items) != 3 {
		t.Fatalf("expected pickerInit with 3 options, got visible=%v kind=%v len=%d", m.optionPickerVisible(), m.optionPicker.kind, len(m.optionPicker.items))
	}
	viewPlain := ansi.Strip(m.View().Content)
	for _, want := range []string{m.msg.PickerTitleInit, m.msg.InitOptUpdate, m.msg.InitOptOverwrite, m.msg.InitOptCancel} {
		if !strings.Contains(viewPlain, want) {
			t.Fatalf("pickerInit view missing %q:\n%s", want, viewPlain)
		}
	}

	// 2) Esc 零延迟关闭选择器，不发起回合，不丢弃 retainedDraft。
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.optionPickerVisible() || len(gotReqs) != 0 || m.retainedDraft != "keep-draft" {
		t.Fatalf("Esc on pickerInit failed: visible=%v reqs=%d draft=%q", m.optionPickerVisible(), len(gotReqs), m.retainedDraft)
	}

	// 3) 选择 cancel 打印取消提示，不再次调用 OnInit，也不发起回合。
	pumpTestCmd(t, m, m.handleSlash("/init"))
	m.Update(keyPress(tea.KeyDown, 0, "")) // overwrite
	m.Update(keyPress(tea.KeyDown, 0, "")) // cancel
	_ = m.View()
	now = now.Add(200 * time.Millisecond)
	_, cancelCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	cancelOut := pumpTestCmd(t, m, cancelCmd)
	if m.optionPickerVisible() || len(gotReqs) != 0 || !strings.Contains(cancelOut, m.msg.SlashInitCancelled) {
		t.Fatalf("cancel option failed: visible=%v reqs=%d out=%q", m.optionPickerVisible(), len(gotReqs), cancelOut)
	}

	// 4) 选择 update（默认首项）调用 OnInit("update") 并启动回合。
	pumpTestCmd(t, m, m.handleSlash("/init"))
	_ = m.View()
	now = now.Add(200 * time.Millisecond)
	_, updCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	updOut := pumpTestCmd(t, m, updCmd)
	if len(gotReqs) != 1 || gotReqs[0].Prompt != "PROMPT_FOR_update" || !strings.Contains(updOut, "› /init update") {
		t.Fatalf("update confirm failed: reqs=%+v out=%q", gotReqs, updOut)
	}

	// 5) 选择 overwrite（第二项）调用 OnInit("overwrite") 并启动回合。
	pumpTestCmd(t, m, m.handleSlash("/init"))
	m.Update(keyPress(tea.KeyDown, 0, "")) // overwrite
	_ = m.View()
	now = now.Add(200 * time.Millisecond)
	_, ovwCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	ovwOut := pumpTestCmd(t, m, ovwCmd)
	if len(gotReqs) != 2 || gotReqs[1].Prompt != "PROMPT_FOR_overwrite" || !strings.Contains(ovwOut, "› /init overwrite") {
		t.Fatalf("overwrite confirm failed: reqs=%+v out=%q", gotReqs, ovwOut)
	}
	if got := strings.Join(initModes, ","); got != ",,,update,,overwrite" {
		t.Fatalf("OnInit mode sequence = %q, want ',,,update,,overwrite'", got)
	}
}

func TestSlashInitArgsBusyGuardMissingHookHostErrAndEscCancelInFlight(t *testing.T) {
	calls := 0
	runnerCalls := 0
	var nextErr error
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		runnerCalls++
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}
	hooks := HostHooks{
		OnInit: func(_ context.Context, mode string) (InitPlan, error) {
			calls++
			if nextErr != nil {
				return InitPlan{}, nextErr
			}
			return InitPlan{Display: "/init " + mode, Prompt: "RUN_" + mode}, nil
		},
	}

	m := newInteractTestModel(nil, hooks, r)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})

	// 1) 未知参数报用法错，不触发 OnInit。
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		m.setLang(lang)
		badOut := pumpTestCmd(t, m, m.handleSlash("/init foo"))
		if calls != 0 || !strings.Contains(badOut, i18n.For(lang).SlashInitUsage) {
			t.Fatalf("lang=%s /init foo = (calls=%d out=%q)", lang, calls, badOut)
		}
	}
	m.setLang(i18n.LangEN)

	// 2) 运行中受忙时守卫拦截，不触发 OnInit。
	m.running = true
	busyOut := pumpTestCmd(t, m, m.handleSlash("/init"))
	if calls != 0 || !strings.Contains(busyOut, m.msg.SlashBusyBlocked) {
		t.Fatalf("busy /init = (calls=%d out=%q)", calls, busyOut)
	}
	m.running = false

	// 3) 宿主报错（如 symlink AGENTS.md）打印错误，不开选择器也不启动回合。
	nextErr = errors.New("AGENTS.md is not a regular file (symlink or directory); refusing to modify")
	errOut := pumpTestCmd(t, m, m.handleSlash("/init"))
	if calls != 1 || runnerCalls != 0 || m.optionPickerVisible() || !strings.Contains(errOut, "not a regular file") {
		t.Fatalf("host err handling = (calls=%d runner=%d picker=%v out=%q)", calls, runnerCalls, m.optionPickerVisible(), errOut)
	}
	nextErr = nil

	// 4) OnInit 异步执行中按 Esc：即便钩子随后返回 InitPlan，也绝不开选择器或启动回合。
	hookCmd := m.handleSlash("/init overwrite")
	if hookCmd == nil || !m.hookBusy {
		t.Fatal("expected async OnInit hook to start")
	}
	resMsg := hookCmd()
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if !m.hookCanceled {
		t.Fatal("Esc must mark in-flight OnInit hook canceled")
	}
	_, follow := m.Update(resMsg)
	cancelOut := pumpTestCmd(t, m, follow)
	if runnerCalls != 0 || m.optionPickerVisible() || m.running || !strings.Contains(cancelOut, m.msg.TurnInterrupted) {
		t.Fatalf("Esc during in-flight OnInit = (runner=%d picker=%v running=%v out=%q)", runnerCalls, m.optionPickerVisible(), m.running, cancelOut)
	}

	// 5) 未注入 OnInit 时给出明确宿主不可用警告。
	noHook := newInteractTestModel(nil, HostHooks{}, r)
	noHookOut := pumpTestCmd(t, noHook, noHook.handleSlash("/init"))
	if !strings.Contains(noHookOut, "/init") {
		t.Fatalf("/init without hook = %q", noHookOut)
	}
}

// TestSlashInitPickerUnseenRepeatedAndTinyViewportBlocked 回归 P1-3：
// 未渲染、长按连发 Enter 或极小视口（40x6 + 暂存草稿 + 附件）下绝不允许盲确认 update/overwrite。
func TestSlashInitPickerUnseenRepeatedAndTinyViewportBlocked(t *testing.T) {
	runnerCalls := 0
	var initModes []string
	r := stubRunner{fn: func(_ context.Context, req runner.TurnRequest, _ runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
		runnerCalls++
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}}
	hooks := HostHooks{
		OnInit: func(_ context.Context, mode string) (InitPlan, error) {
			initModes = append(initModes, mode)
			if mode == "" {
				return InitPlan{NeedsConfirm: true}, nil
			}
			return InitPlan{Display: "/init " + mode, Prompt: "PROMPT_" + mode}, nil
		},
	}

	m := newInteractTestModel(nil, hooks, r)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})

	// 1) 打开 pickerInit 后、尚未 View() 渲染前按下 Enter（甚至选到 overwrite）：必须忽略，绝不确认。
	pumpTestCmd(t, m, m.handleSlash("/init"))
	if !m.optionPicker.active || m.optionPicker.renderedVisible {
		t.Fatalf("expected unrendered active pickerInit: active=%v renderedVisible=%v", m.optionPicker.active, m.optionPicker.renderedVisible)
	}
	m.Update(keyPress(tea.KeyDown, 0, "")) // overwrite
	now = now.Add(200 * time.Millisecond)
	_, preCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, preCmd)
	if !m.optionPicker.active || runnerCalls != 0 || len(initModes) != 1 {
		t.Fatalf("pre-render Enter must not confirm pickerInit: active=%v runner=%d modes=%v", m.optionPicker.active, runnerCalls, initModes)
	}

	// 2) 渲染之后，长按连发（IsRepeat=true）的 Enter 同样不得确认。
	_ = m.View()
	if !m.optionPicker.renderedVisible || m.optionPicker.renderedValue != "overwrite" {
		t.Fatalf("View() should record renderedValue=overwrite, got visible=%v val=%q", m.optionPicker.renderedVisible, m.optionPicker.renderedValue)
	}
	_, repCmd := m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter, IsRepeat: true}))
	pumpTestCmd(t, m, repCmd)
	if !m.optionPicker.active || runnerCalls != 0 || len(initModes) != 1 {
		t.Fatalf("repeated Enter must not confirm pickerInit: active=%v runner=%d modes=%v", m.optionPicker.active, runnerCalls, initModes)
	}

	// 3) 普通终端 3ms 缓冲 Enter（IsRepeat=false）命中 150ms 保护窗：必须拒绝；等待 >=150ms 后才放行。
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	pumpTestCmd(t, m, m.handleSlash("/init"))
	_ = m.View()
	now = now.Add(3 * time.Millisecond)
	_, fastCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, fastCmd)
	if !m.optionPicker.active || runnerCalls != 0 || len(initModes) != 2 {
		t.Fatalf("3ms plain-terminal Enter must be blocked by 150ms repeat guard: active=%v runner=%d modes=%v", m.optionPicker.active, runnerCalls, initModes)
	}
	now = now.Add(200 * time.Millisecond)
	_, okCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, okCmd)
	if m.optionPicker.active || runnerCalls != 1 || initModes[len(initModes)-1] != "update" {
		t.Fatalf("Enter after >=150ms + rendered should confirm update: active=%v runner=%d modes=%v", m.optionPicker.active, runnerCalls, initModes)
	}

	// 4) 40x8 下渲染 update 后按 Down 切到 overwrite 但尚未重绘即按 Enter：必须拒绝盲确认；重绘且满 150ms 后才允许确认。
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 8})
	pumpTestCmd(t, m, m.handleSlash("/init"))
	_ = m.View()
	now = now.Add(200 * time.Millisecond)
	m.Update(keyPress(tea.KeyDown, 0, "")) // overwrite（尚未重绘）
	_, unseenMoveCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, unseenMoveCmd)
	if !m.optionPicker.active || runnerCalls != 1 {
		t.Fatalf("40x8 Down+Enter before re-render must not confirm overwrite: active=%v runner=%d", m.optionPicker.active, runnerCalls)
	}
	_ = m.View()
	now = now.Add(200 * time.Millisecond)
	_, seenMoveCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, seenMoveCmd)
	if m.optionPicker.active || runnerCalls != 2 || initModes[len(initModes)-1] != "overwrite" {
		t.Fatalf("40x8 re-rendered overwrite Enter failed: active=%v runner=%d modes=%v", m.optionPicker.active, runnerCalls, initModes)
	}

	// 5) 已打开的 pickerInit 遭遇缩窗至 40x6 + retainedDraft + attachment（不可见）：Enter 被拒，Esc 仍可关闭。
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
	pumpTestCmd(t, m, m.handleSlash("/init"))
	_ = m.View()
	m.retainedDraft = "keep-me"
	m.attach.items = []llm.ImageData{{Name: "img.png", MIME: "image/png", Base64: "AAAA"}}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 6})
	if m.optionPickerVisible() {
		t.Fatalf("expected pickerInit hidden at 40x6 with retainedDraft + attachment (budget=%d)", m.optionPickerRowBudget())
	}
	now = now.Add(200 * time.Millisecond)
	_, hiddenEnterCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, hiddenEnterCmd)
	if !m.optionPicker.active || runnerCalls != 2 {
		t.Fatalf("invisible pickerInit Enter must be rejected: active=%v runner=%d", m.optionPicker.active, runnerCalls)
	}
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.optionPicker.active {
		t.Fatal("Esc must still close hidden pickerInit")
	}

	// 6) 在 40x6 极小视口下直接执行 /init：拒绝打开不可见确认框并打印明确引导提示。
	tinyOut := pumpTestCmd(t, m, m.handleSlash("/init"))
	if m.optionPicker.active || runnerCalls != 2 || !strings.Contains(tinyOut, "/init update") {
		t.Fatalf("tiny viewport /init = (active=%v runner=%d out=%q)", m.optionPicker.active, runnerCalls, tinyOut)
	}
}

// TestSanitizeStripsUnicodeLineAndParagraphSeparators 回归 P2-1：
// 净化路径/文本时必须剥离 U+2028 与 U+2029，防止对抗文件名伪造多行或破坏布局。
func TestSanitizeStripsUnicodeLineAndParagraphSeparators(t *testing.T) {
	raw := "file\u2028injected\u2029line.txt"
	if got := SanitizeInline(raw); got != "fileinjectedline.txt" {
		t.Fatalf("SanitizeInline(%q) = %q, want %q", raw, got, "fileinjectedline.txt")
	}
	if got := SanitizeBlock(raw); got != "fileinjectedline.txt" {
		t.Fatalf("SanitizeBlock(%q) = %q, want %q", raw, got, "fileinjectedline.txt")
	}
}

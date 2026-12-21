package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
)

// HostHooks 由真实会话宿主注入，驱动极简斜杠命令的状态变更与核查动作（蓝图 §8）。
// 所有钩子均通过 tea.Cmd 在独立协程内异步执行，支持 Esc/Ctrl+C 取消而不阻塞界面渲染。
type HostHooks struct {
	OnNew         func(ctx context.Context) (string, error)
	OnResume      func(ctx context.Context, target string) (string, error)
	OnModel       func(ctx context.Context, name string) (newModel string, msg string, err error)
	OnProvider    func(ctx context.Context, name string) (newProvider string, newModel string, msg string, err error)
	OnEffort      func(ctx context.Context, level string) (newEffort string, msg string, err error)
	OnCompact     func(ctx context.Context) (string, error)
	OnMode        func(ctx context.Context, mode string) (newMode string, msg string, err error)
	OnMCP         func(ctx context.Context, args string) (string, error)
	OnInspect     func(ctx context.Context, args string) (string, error)
	OnUndo        func(ctx context.Context) (string, error)
	OnInit        func(ctx context.Context, mode string) (InitPlan, error)
	ListModels    func(ctx context.Context) ([]OptionItem, error)
	ListProviders func(ctx context.Context) ([]OptionItem, error)
	ListSessions  func(ctx context.Context) ([]OptionItem, error)
}

var validEffortLevels = []string{"off", "low", "medium", "high", "xhigh", "max"}

func parseEffortLevel(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "off", true
	}
	for _, v := range validEffortLevels {
		if strings.EqualFold(v, trimmed) {
			return v, true
		}
	}
	return "", false
}

func normalizeEffortOrDefault(raw string) string {
	if lvl, ok := parseEffortLevel(raw); ok {
		return lvl
	}
	return "off"
}

func (m *Model) currentEffort() string {
	if m.effort == "" {
		return "off"
	}
	return m.effort
}

type hookResultMsg struct {
	hookID          int64
	cmd             string
	out             string
	newProvider     string
	newModel        string
	newEffort       string
	newMode         string
	clearUsage      bool
	invalidateFiles bool
	fallback        string
	muted           bool
	initPlan        *InitPlan
	err             error
}

// canSubmitWhileBusy 判断当前输入是否允许在回合或宿主钩子运行中提交（或排队）。
// 仅在 Turn 运行中（非 hookBusy）才允许排队 1 条非斜杠后续消息；钩子运行中保留草稿不动。
func (m *Model) canSubmitWhileBusy(trimmed string) bool {
	if !m.running && !m.hookBusy {
		return true
	}
	if !strings.HasPrefix(trimmed, "/") {
		return m.running && !m.hookBusy && m.queuedPrompt == "" && len(m.attach.items) == 0
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false
	}
	switch strings.ToLower(fields[0]) {
	case "/help", "/thinking", "/exit", "/quit":
		return true
	default:
		return false
	}
}

func (m *Model) handleSlash(line string) tea.Cmd {
	trimmed := strings.TrimSpace(line)
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return nil
	}
	cmd := strings.ToLower(fields[0])
	arg := strings.TrimSpace(trimmed[len(fields[0]):])

	if (m.running || m.hookBusy) && !m.canSubmitWhileBusy(trimmed) {
		return m.printLine(m.pal.Warn, "▸ "+m.msg.SlashBusyBlocked)
	}

	switch cmd {
	case "/help":
		return m.printStyled(m.pal.Muted, formatSlashHelp(m.width, m.msg), false)

	case "/new", "/clear":
		if m.cfg.Hooks.OnNew != nil {
			fn := m.cfg.Hooks.OnNew
			fb := m.msg.SlashClearedWithGrants
			return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
				out, err := fn(ctx)
				return hookResultMsg{cmd: cmd, out: out, clearUsage: true, invalidateFiles: true, fallback: fb, err: err}
			})
		}
		m.turnUsage = llm.Usage{}
		m.queuedPrompt = ""
		m.retainedDraft = ""
		m.queueOverflowWarn = false
		m.clearRetainedThinking()
		m.attach.clear()
		m.atPicker.invalidateFiles()
		if m.cfg.OnResetSession != nil {
			m.cfg.OnResetSession()
			return m.printLine(m.pal.Muted, "✓ "+m.msg.SlashClearedWithGrants)
		}
		if m.cfg.OnClear != nil {
			m.cfg.OnClear()
		}
		return m.printLine(m.pal.Muted, "✓ "+m.msg.SlashCleared)

	case "/resume":
		if arg == "" {
			if m.cfg.Hooks.ListSessions != nil {
				return m.startOptionPickerLoad(pickerResume, m.msg.PickerTitleResume, m.msg.PickerEmptyResume, m.cfg.Hooks.ListSessions)
			}
			if m.cfg.Hooks.OnResume == nil {
				return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
			}
			fn, fb := m.cfg.Hooks.OnResume, m.msg.SlashResumed
			return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
				out, err := fn(ctx, "")
				return hookResultMsg{cmd: cmd, out: out, fallback: fb, err: err}
			})
		}
		return m.runResumeTarget(arg)

	case "/model":
		if arg == "" {
			if m.cfg.Hooks.ListModels != nil {
				title := m.msg.PickerTitleModel
				if p := strings.TrimSpace(SanitizeInline(m.cfg.ProviderName)); p != "" {
					title = fmt.Sprintf(m.msg.PickerTitleModelWithProviderFmt, p)
				}
				return m.startOptionPickerLoad(pickerModel, title, m.msg.PickerEmptyModel, m.cfg.Hooks.ListModels)
			}
			if m.cfg.Hooks.OnModel != nil {
				fn := m.cfg.Hooks.OnModel
				return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
					newModel, out, err := fn(ctx, "")
					return hookResultMsg{cmd: cmd, out: out, newModel: newModel, err: err}
				})
			}
			return m.printLine(m.pal.Muted, fmt.Sprintf(m.msg.SlashModelFmt, nameOrDefault(m.cfg.ModelName)))
		}
		return m.runModelSwitch(arg)

	case "/provider":
		if arg == "" {
			return m.openProviderPicker()
		}
		return m.runProviderSwitch(arg)

	case "/effort":
		if arg == "" {
			return m.openEffortPicker()
		}
		return m.runEffortSwitch(arg)

	case "/compact":
		if m.cfg.Hooks.OnCompact == nil {
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		fn, fb := m.cfg.Hooks.OnCompact, m.msg.SlashCompacted
		return m.startHookCmd(cmd, "compacting", func(ctx context.Context) hookResultMsg {
			out, err := fn(ctx)
			return hookResultMsg{cmd: cmd, out: out, fallback: fb, err: err}
		})

	case "/mode":
		if arg == "" {
			return m.openModePicker()
		}
		return m.runModeSwitch(arg)

	case "/mcp":
		if m.cfg.Hooks.OnMCP == nil {
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		fn, fb := m.cfg.Hooks.OnMCP, m.msg.SlashMCPNone
		return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
			out, err := fn(ctx, arg)
			return hookResultMsg{cmd: cmd, out: out, fallback: fb, err: err}
		})

	case "/thinking":
		return m.handleThinkingSlash(arg)

	case "/inspect":
		if m.cfg.Hooks.OnInspect == nil {
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		fn := m.cfg.Hooks.OnInspect
		return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
			out, err := fn(ctx, arg)
			return hookResultMsg{cmd: cmd, out: out, muted: true, err: err}
		})

	case "/undo":
		if arg != "" {
			return m.printLine(m.pal.Err, "✗ "+m.msg.SlashUndoUsage)
		}
		if m.cfg.Hooks.OnUndo == nil {
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		fn, fb := m.cfg.Hooks.OnUndo, m.msg.SlashUndone
		return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
			out, err := fn(ctx)
			return hookResultMsg{cmd: cmd, out: out, invalidateFiles: true, fallback: fb, err: err}
		})

	case "/init":
		return m.handleInitSlash(arg)

	case "/attach":
		return m.handleAttachSlash(arg)

	case "/paste":
		return m.handlePasteSlash(arg)

	case "/exit", "/quit":
		return m.beginQuit()

	default:
		return m.printLine(m.pal.Err, "✗ "+fmt.Sprintf(m.msg.SlashUnknownFmt, SanitizeInline(cmd)))
	}
}

func (m *Model) runResumeTarget(target string) tea.Cmd {
	if m.cfg.Hooks.OnResume == nil {
		return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, "/resume"))
	}
	fn, fb := m.cfg.Hooks.OnResume, m.msg.SlashResumed
	return m.startHookCmd("/resume", "running", func(ctx context.Context) hookResultMsg {
		out, err := fn(ctx, target)
		return hookResultMsg{cmd: "/resume", out: out, clearUsage: true, invalidateFiles: true, fallback: fb, err: err}
	})
}

func (m *Model) runModelSwitch(name string) tea.Cmd {
	if m.cfg.Hooks.OnModel == nil {
		return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, "/model"))
	}
	fn := m.cfg.Hooks.OnModel
	return m.startHookCmd("/model", "running", func(ctx context.Context) hookResultMsg {
		newModel, out, err := fn(ctx, name)
		return hookResultMsg{cmd: "/model", out: out, newModel: newModel, err: err}
	})
}

func (m *Model) runProviderSwitch(name string) tea.Cmd {
	if m.cfg.Hooks.OnProvider == nil {
		return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, "/provider"))
	}
	fn := m.cfg.Hooks.OnProvider
	return m.startHookCmd("/provider", "running", func(ctx context.Context) hookResultMsg {
		newProvider, newModel, out, err := fn(ctx, name)
		return hookResultMsg{cmd: "/provider", out: out, newProvider: newProvider, newModel: newModel, err: err}
	})
}

func (m *Model) runEffortSwitch(level string) tea.Cmd {
	if m.cfg.Hooks.OnEffort != nil {
		fn := m.cfg.Hooks.OnEffort
		return m.startHookCmd("/effort", "running", func(ctx context.Context) hookResultMsg {
			newEffort, out, err := fn(ctx, level)
			return hookResultMsg{cmd: "/effort", out: out, newEffort: newEffort, err: err}
		})
	}
	parsed, ok := parseEffortLevel(level)
	if !ok {
		return m.printLine(m.pal.Err, fmt.Sprintf("✗ %s", m.msg.SlashEffortUsage))
	}
	m.effort = parsed
	return m.printLine(m.pal.OK, "✓ "+fmt.Sprintf(m.msg.SlashEffortChangedFmt, parsed))
}

func (m *Model) runModeSwitch(mode string) tea.Cmd {
	if m.cfg.Hooks.OnMode != nil {
		fn := m.cfg.Hooks.OnMode
		return m.startHookCmd("/mode", "running", func(ctx context.Context) hookResultMsg {
			newMode, out, err := fn(ctx, mode)
			return hookResultMsg{cmd: "/mode", out: out, newMode: newMode, err: err}
		})
	}
	parsed, err := permission.ParseMode(mode)
	if err != nil {
		return m.printLine(m.pal.Err, fmt.Sprintf("✗ %s · %s", SanitizeInline(err.Error()), m.msg.SlashModeUsage))
	}
	m.applyModeLabel(string(parsed))
	return m.printLine(m.pal.OK, "✓ "+fmt.Sprintf(m.msg.SlashModeChangedFmt, parsed))
}

func (m *Model) startHookCmd(_ string, statusKey string, fn func(context.Context) hookResultMsg) tea.Cmd {
	m.hookID++
	id := m.hookID
	m.hookBusy = true
	m.hookCanceled = false
	m.statusKey = statusKey
	hCtx, cancel := context.WithCancel(m.hookCtx())
	m.hookCancel = cancel
	return func() tea.Msg {
		defer cancel()
		res := fn(hCtx)
		res.hookID = id
		return res
	}
}

func (m *Model) handleHookResult(msg hookResultMsg) tea.Cmd {
	if msg.hookID != m.hookID || !m.hookBusy {
		return nil
	}
	wasCanceled := m.hookCanceled
	m.hookBusy = false
	m.hookCanceled = false
	if m.hookCancel != nil {
		m.hookCancel()
		m.hookCancel = nil
	}
	m.statusKey = ""

	// 若 /new、带目标的 /resume 或 /model /effort /mode 已实际完成引擎状态更新（err == nil），
	// 即便在结果抵达前触发了晚到 Esc 取消，也必须同步刷新 UI 状态栏与会话缓存，避免 UI 与引擎脱节（P1-5）。
	// /undo 无论全部成功还是中途部分失败，只要实际执行过回滚（非取消错误），都必须刷新 @ 文件缓存，
	// 并且即使 Esc 晚到也不得吞掉已落盘的回滚结果与命令副作用提醒。
	undoCompleted := msg.cmd == "/undo" && !errors.Is(msg.err, context.Canceled) && !errors.Is(msg.err, context.DeadlineExceeded)
	if msg.err == nil {
		if msg.clearUsage {
			m.turnUsage = llm.Usage{}
			m.clearRetainedThinking()
			m.attach.clear()
			if !wasCanceled {
				m.queuedPrompt = ""
				m.retainedDraft = ""
				m.queueOverflowWarn = false
			}
		}
		if msg.invalidateFiles {
			m.atPicker.invalidateFiles()
		}
		if clean := strings.TrimSpace(SanitizeInline(msg.newProvider)); clean != "" {
			m.cfg.ProviderName = clean
		}
		if clean := strings.TrimSpace(SanitizeInline(msg.newModel)); clean != "" {
			m.cfg.ModelName = clean
		}
		if clean := strings.TrimSpace(SanitizeInline(msg.newEffort)); clean != "" {
			m.effort = clean
		}
		if msg.newMode != "" {
			m.applyModeLabel(msg.newMode)
		}
	} else if undoCompleted && msg.invalidateFiles {
		m.atPicker.invalidateFiles()
	}

	if wasCanceled && !undoCompleted {
		return m.printLine(m.pal.Warn, "▸ "+m.msg.TurnInterrupted)
	}

	if msg.err != nil {
		restoreCmd := m.restoreQueuedPrompt()
		var errCmd tea.Cmd
		if msg.cmd == "/undo" || msg.cmd == "/mcp" {
			errCmd = m.printStyled(m.pal.Err, "✗ "+strings.TrimSpace(SanitizeBlock(msg.err.Error())), false)
		} else {
			errCmd = m.printLine(m.pal.Err, "✗ "+SanitizeInline(msg.err.Error()))
		}
		return tea.Batch(errCmd, restoreCmd)
	}

	if msg.cmd == "/init" {
		return m.handleInitHookResult(msg)
	}
	if msg.cmd == "/inspect" {
		if clean := strings.TrimSpace(SanitizeBlock(msg.out)); clean != "" {
			return m.printStyled(m.pal.Muted, clean, false)
		}
		return m.printLine(m.pal.Muted, m.msg.SlashInspectEmpty)
	}
	fb := msg.fallback
	switch msg.cmd {
	case "/model":
		fb = fmt.Sprintf(m.msg.SlashModelChangedFmt, nameOrDefault(m.cfg.ModelName))
	case "/provider":
		fb = fmt.Sprintf(m.msg.SlashProviderChangedFmt, nameOrDefault(m.cfg.ProviderName), nameOrDefault(m.cfg.ModelName))
	case "/effort":
		fb = fmt.Sprintf(m.msg.SlashEffortChangedFmt, m.currentEffort())
	case "/mode":
		fb = fmt.Sprintf(m.msg.SlashModeChangedFmt, m.currentMode())
	}
	return m.printOK(msg.out, fb)
}

func (m *Model) cancelActiveHook() tea.Cmd {
	m.hookCanceled = true
	m.statusKey = "interrupted"
	if m.hookCancel != nil {
		m.hookCancel()
	}
	return m.restoreQueuedPrompt()
}

func (m *Model) printOK(out, fallback string) tea.Cmd {
	text := strings.TrimSpace(SanitizeBlock(out))
	if text == "" {
		text = fallback
	}
	return m.printStyled(m.pal.OK, "✓ "+text, false)
}

func (m *Model) applyModeLabel(raw string) {
	if parsed, err := permission.ParseMode(strings.TrimSpace(SanitizeInline(raw))); err == nil {
		m.cfg.Mode = parsed
		if m.cfg.Gate != nil {
			m.cfg.Gate.SetMode(parsed)
		}
	}
}

func (m *Model) hookCtx() context.Context {
	if m.parentCtx != nil {
		return m.parentCtx
	}
	return context.Background()
}

func (m *Model) printLine(st anyStyle, text string) tea.Cmd {
	return m.printStyled(st, text, true)
}

func (m *Model) printStyled(st anyStyle, text string, singleLine bool) tea.Cmd {
	clean := SanitizeBlock(text)
	m.lastCommitted = commitOther
	if singleLine {
		return m.commitPrintln(st.Render(FitWidth(SanitizeInline(clean), m.width)))
	}
	lines := WrapLines(clean, max(10, m.width))
	for i, l := range lines {
		lines[i] = st.Render(l)
	}
	return m.commitPrintln(strings.Join(lines, "\n"))
}

func nameOrDefault(name string) string {
	clean := strings.TrimSpace(SanitizeInline(name))
	if clean == "" {
		return "default"
	}
	return clean
}

package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
)

// HostHooks 由真实会话宿主注入，驱动极简斜杠命令的状态变更与核查动作（蓝图 §8）。
// 所有钩子均通过 tea.Cmd 在独立协程内异步执行，支持 Esc/Ctrl+C 取消而不阻塞界面渲染。
type HostHooks struct {
	OnNew     func(ctx context.Context) (string, error)
	OnResume  func(ctx context.Context, target string) (string, error)
	OnModel   func(ctx context.Context, name string) (newModel string, msg string, err error)
	OnCompact func(ctx context.Context) (string, error)
	OnMode    func(ctx context.Context, mode string) (newMode string, msg string, err error)
	OnMCP     func(ctx context.Context) (string, error)
	OnInspect func(ctx context.Context, args string) (string, error)
}

type hookResultMsg struct {
	hookID          int64
	cmd             string
	out             string
	newModel        string
	newMode         string
	clearUsage      bool
	invalidateFiles bool
	fallback        string
	muted           bool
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
	case "/help", "/lang", "/language", "/thinking", "/exit", "/quit":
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

	case "/lang", "/language":
		if len(fields) == 1 {
			return m.printLine(m.pal.Muted, fmt.Sprintf("lang=%s · %s", m.lang, m.msg.SlashLangUsage))
		}
		lang, err := i18n.ParseLang(fields[1])
		if err != nil {
			return m.printLine(m.pal.Err, fmt.Sprintf("✗ %s · %s", SanitizeInline(err.Error()), m.msg.SlashLangUsage))
		}
		m.setLang(lang)
		return m.printLine(m.pal.OK, "✓ "+m.msg.SlashLangChanged)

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
		if m.cfg.Hooks.OnResume == nil {
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		fn, fb := m.cfg.Hooks.OnResume, m.msg.SlashResumed
		hasTarget := strings.TrimSpace(arg) != ""
		return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
			out, err := fn(ctx, arg)
			return hookResultMsg{cmd: cmd, out: out, clearUsage: hasTarget, invalidateFiles: hasTarget, fallback: fb, err: err}
		})

	case "/model":
		if m.cfg.Hooks.OnModel == nil {
			if arg == "" {
				return m.printLine(m.pal.Muted, fmt.Sprintf(m.msg.SlashModelFmt, modelOrDefault(m.cfg.ModelName)))
			}
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		fn := m.cfg.Hooks.OnModel
		return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
			newModel, out, err := fn(ctx, arg)
			return hookResultMsg{cmd: cmd, out: out, newModel: newModel, err: err}
		})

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
		if m.cfg.Hooks.OnMode != nil {
			fn := m.cfg.Hooks.OnMode
			return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
				newMode, out, err := fn(ctx, arg)
				return hookResultMsg{cmd: cmd, out: out, newMode: newMode, err: err}
			})
		}
		if arg == "" {
			return m.printLine(m.pal.Muted, fmt.Sprintf("mode=%s · %s", m.currentMode(), m.msg.SlashModeUsage))
		}
		parsed, err := permission.ParseMode(arg)
		if err != nil {
			return m.printLine(m.pal.Err, fmt.Sprintf("✗ %s · %s", SanitizeInline(err.Error()), m.msg.SlashModeUsage))
		}
		m.applyModeLabel(string(parsed))
		return m.printLine(m.pal.OK, "✓ "+fmt.Sprintf(m.msg.SlashModeChangedFmt, parsed))

	case "/mcp":
		if m.cfg.Hooks.OnMCP == nil {
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		fn, fb := m.cfg.Hooks.OnMCP, m.msg.SlashMCPNone
		return m.startHookCmd(cmd, "running", func(ctx context.Context) hookResultMsg {
			out, err := fn(ctx)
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

	case "/attach":
		return m.handleAttachSlash(arg)

	case "/paste":
		return m.handlePasteSlash(arg)

	case "/exit", "/quit":
		m.denyAllApprovals()
		m.attach.cancelLoad()
		if m.hookBusy && m.hookCancel != nil {
			m.hookCanceled = true
			m.hookCancel()
		}
		if m.running {
			_ = m.cancelActiveTurn()
		}
		return tea.Sequence(m.commitPrintln(m.pal.Muted.Render(m.msg.SlashGoodbye)), tea.Quit)

	default:
		return m.printLine(m.pal.Err, "✗ "+fmt.Sprintf(m.msg.SlashUnknownFmt, SanitizeInline(cmd)))
	}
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

	// 若 /new 或带目标的 /resume 已实际完成引擎会话切换（err == nil），
	// 即便在结果抵达前触发了晚到 Esc 取消，也必须同步清空旧会话用量、附件与保留思考，防止跨会话泄漏。
	if msg.err == nil && msg.clearUsage {
		m.turnUsage = llm.Usage{}
		m.clearRetainedThinking()
		m.attach.clear()
		if !wasCanceled {
			m.queuedPrompt = ""
			m.retainedDraft = ""
			m.queueOverflowWarn = false
		}
	}
	if msg.err == nil && msg.invalidateFiles {
		m.atPicker.invalidateFiles()
	}

	if wasCanceled {
		return m.printLine(m.pal.Warn, "▸ "+m.msg.TurnInterrupted)
	}

	if msg.err != nil {
		restoreCmd := m.restoreQueuedPrompt()
		errCmd := m.printLine(m.pal.Err, "✗ "+SanitizeInline(msg.err.Error()))
		return tea.Batch(errCmd, restoreCmd)
	}

	if clean := strings.TrimSpace(SanitizeInline(msg.newModel)); clean != "" {
		m.cfg.ModelName = clean
	}
	if msg.newMode != "" {
		m.applyModeLabel(msg.newMode)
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
		fb = fmt.Sprintf(m.msg.SlashModelChangedFmt, modelOrDefault(m.cfg.ModelName))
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

func modelOrDefault(name string) string {
	clean := strings.TrimSpace(SanitizeInline(name))
	if clean == "" {
		return "default"
	}
	return clean
}

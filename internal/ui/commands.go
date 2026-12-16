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
// 缺失某个钩子时界面降级为明确只读/不可用提示，绝不静默假装生效。
type HostHooks struct {
	OnNew     func(ctx context.Context) (string, error)
	OnResume  func(ctx context.Context, target string) (string, error)
	OnModel   func(ctx context.Context, name string) (newModel string, msg string, err error)
	OnCompact func(ctx context.Context) (string, error)
	OnMode    func(ctx context.Context, mode string) (newMode string, msg string, err error)
	OnMCP     func(ctx context.Context) (string, error)
	OnInspect func(ctx context.Context, args string) (string, error)
}

var slashCommands = []string{
	"/help", "/new", "/clear", "/resume", "/model",
	"/compact", "/mode", "/mcp", "/lang", "/inspect", "/exit", "/quit",
}

func matchingSlashCommands(prefix string) []string {
	p := strings.ToLower(strings.TrimSpace(prefix))
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t\n") {
		return nil
	}
	var out []string
	for _, c := range slashCommands {
		if strings.HasPrefix(c, p) {
			out = append(out, c)
		}
	}
	return out
}

// canSubmitWhileBusy 判断当前输入是否允许在回合运行中直接提交（或排队）。
func (m *Model) canSubmitWhileBusy(trimmed string) bool {
	if !m.running {
		return true
	}
	if !strings.HasPrefix(trimmed, "/") {
		return m.queuedPrompt == ""
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false
	}
	switch strings.ToLower(fields[0]) {
	case "/help", "/lang", "/exit", "/quit":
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

	if m.running && !m.canSubmitWhileBusy(trimmed) {
		return m.printLine(m.pal.Warn, "▸ "+m.msg.SlashBusyBlocked)
	}

	switch cmd {
	case "/help":
		return m.printStyled(m.pal.Muted, m.msg.SlashHelp, false)

	case "/lang":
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
		m.turnUsage = llm.Usage{}
		m.atPicker.invalidateFiles()
		if m.cfg.Hooks.OnNew != nil {
			return m.runSimpleHook(m.cfg.Hooks.OnNew, m.msg.SlashClearedWithGrants)
		}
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
		out, err := m.cfg.Hooks.OnResume(m.hookCtx(), arg)
		if err != nil {
			return m.printLine(m.pal.Err, "✗ "+SanitizeInline(err.Error()))
		}
		m.turnUsage = llm.Usage{}
		m.atPicker.invalidateFiles()
		return m.printOK(out, m.msg.SlashResumed)

	case "/model":
		if m.cfg.Hooks.OnModel == nil {
			if arg == "" {
				return m.printLine(m.pal.Muted, fmt.Sprintf(m.msg.SlashModelFmt, modelOrDefault(m.cfg.ModelName)))
			}
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		newModel, out, err := m.cfg.Hooks.OnModel(m.hookCtx(), arg)
		if err != nil {
			return m.printLine(m.pal.Err, "✗ "+SanitizeInline(err.Error()))
		}
		if clean := strings.TrimSpace(SanitizeInline(newModel)); clean != "" {
			m.cfg.ModelName = clean
		}
		return m.printOK(out, fmt.Sprintf(m.msg.SlashModelChangedFmt, modelOrDefault(m.cfg.ModelName)))

	case "/compact":
		if m.cfg.Hooks.OnCompact == nil {
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		return m.runSimpleHook(m.cfg.Hooks.OnCompact, m.msg.SlashCompacted)

	case "/mode":
		if m.cfg.Hooks.OnMode != nil {
			newMode, out, err := m.cfg.Hooks.OnMode(m.hookCtx(), arg)
			if err != nil {
				return m.printLine(m.pal.Err, "✗ "+SanitizeInline(err.Error()))
			}
			m.applyModeLabel(newMode)
			return m.printOK(out, fmt.Sprintf(m.msg.SlashModeChangedFmt, m.currentMode()))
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
		return m.runSimpleHook(m.cfg.Hooks.OnMCP, m.msg.SlashMCPNone)

	case "/inspect":
		if m.cfg.Hooks.OnInspect == nil {
			return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, cmd))
		}
		out, err := m.cfg.Hooks.OnInspect(m.hookCtx(), arg)
		if err != nil {
			return m.printLine(m.pal.Err, "✗ "+SanitizeInline(err.Error()))
		}
		if clean := strings.TrimSpace(SanitizeBlock(out)); clean != "" {
			return m.printStyled(m.pal.Muted, clean, false)
		}
		return m.printLine(m.pal.Muted, m.msg.SlashInspectEmpty)

	case "/exit", "/quit":
		m.denyAllApprovals()
		if m.running {
			m.cancelActiveTurn()
		}
		return tea.Sequence(tea.Println(m.pal.Muted.Render(m.msg.SlashGoodbye)), tea.Quit)

	default:
		return m.printLine(m.pal.Err, "✗ "+fmt.Sprintf(m.msg.SlashUnknownFmt, SanitizeInline(cmd)))
	}
}

func (m *Model) runSimpleHook(fn func(context.Context) (string, error), fallback string) tea.Cmd {
	out, err := fn(m.hookCtx())
	if err != nil {
		return m.printLine(m.pal.Err, "✗ "+SanitizeInline(err.Error()))
	}
	return m.printOK(out, fallback)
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
		return tea.Println(st.Render(FitWidth(SanitizeInline(clean), m.width)))
	}
	lines := WrapLines(clean, max(10, m.width))
	for i, l := range lines {
		lines[i] = st.Render(l)
	}
	return tea.Println(strings.Join(lines, "\n"))
}

func modelOrDefault(name string) string {
	clean := strings.TrimSpace(SanitizeInline(name))
	if clean == "" {
		return "default"
	}
	return clean
}

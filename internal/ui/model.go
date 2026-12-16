package ui

import (
	"context"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
)

type focusState int

const (
	focusInput focusState = iota
	focusApproval
)

// approvalGuardWindow 防止普通终端（无键盘增强协议，OS 按键连发带 IsRepeat=false）
// 在前一条审批刚落槌并切出下一条审批时，被残留的连发 y/s/a/Enter 误批准。
const approvalGuardWindow = 150 * time.Millisecond

type activeTool struct {
	CallID   string
	Name     string
	Progress string
}

// Model 实现 Bubble Tea v2 主屏流式 TUI 状态机（蓝图 §5.1）。
// 已定稿内容通过 tea.Println 一次性写入原生 scrollback；底部受控 View 严格限高，
// 仅承载流式尾部、活跃工具、单行状态条以及单焦点输入/审批区。
type Model struct {
	cfg       Config
	parentCtx context.Context
	progDone  <-chan struct{}

	width  int
	height int
	pal    Palette
	lang   i18n.Lang
	msg    i18n.Messages

	input   textarea.Model
	spinner spinner.Model
	focus   focusState

	slashDismissed bool

	running         bool
	turnID          int64
	turnEnded       bool
	turnCanceled    bool
	turnCancel      context.CancelFunc
	turnCh          <-chan streamItem
	statusKey       string
	turnUsage       llm.Usage
	streamBlocks    map[string]*strings.Builder
	streamOrder     []string
	activeTools     map[string]*activeTool
	activeToolOrder []string

	now             func() time.Time
	approval        *approvalState
	approvalShownAt time.Time
	pendingPrompts  []*approvalState
}

// NewModel 构造主屏流式 TUI 模型（便于在单元测试与真实终端中复用同一状态机）。
func NewModel(cfg Config, progDone <-chan struct{}) *Model {
	lang := cfg.Lang
	if lang == "" {
		lang = i18n.LangEN
	}
	if cfg.Mode == "" {
		cfg.Mode = permission.ModeDefault
	}
	parentCtx := cfg.ParentCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	w, h := cfg.InitialWidth, cfg.InitialHeight
	if w <= 0 {
		w = 80
	}
	if h <= 0 {
		h = 24
	}
	pal := NewPalette(cfg.IsDark)
	msg := i18n.For(lang)

	ta := newInputArea(w, h, pal, msg)
	sp := spinner.New(spinner.WithSpinner(spinner.MiniDot))

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Model{
		cfg:          cfg,
		parentCtx:    parentCtx,
		progDone:     progDone,
		now:          nowFn,
		width:        w,
		height:       h,
		pal:          pal,
		lang:         lang,
		msg:          msg,
		input:        ta,
		spinner:      sp,
		focus:        focusInput,
		streamBlocks: make(map[string]*strings.Builder),
		activeTools:  make(map[string]*activeTool),
	}
}

func newInputArea(width, height int, pal Palette, msg i18n.Messages) textarea.Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.DynamicHeight = true
	ta.MinHeight = 1
	ta.MaxHeight = clampInputHeight(height)
	ta.CharLimit = 0
	ta.EndOfBufferCharacter = ' '
	ta.Placeholder = msg.InputPlaceholder
	ta.SetVirtualCursor(false)
	ta.SetWidth(max(12, width-2))
	// 仅 Shift+Enter 与 Ctrl+J 直接插换行；普通 Enter 由宿主判断续行或提交。
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "ctrl+j"))
	applyInputStyle(&ta, pal)
	ta.Focus()
	return ta
}

func applyInputStyle(ta *textarea.Model, pal Palette) {
	st := textarea.DefaultStyles(pal.IsDark)
	st.Focused.CursorLine = lipgloss.NewStyle()
	st.Blurred.CursorLine = lipgloss.NewStyle()
	st.Focused.Placeholder = pal.Muted
	st.Blurred.Placeholder = pal.Muted
	ta.SetStyles(st)
	ta.SetPromptFunc(2, func(info textarea.PromptInfo) string {
		if info.LineNumber == 0 {
			return pal.Prompt.Render("› ")
		}
		return pal.Muted.Render("· ")
	})
}

func clampInputHeight(termHeight int) int {
	h := termHeight / 3
	if h < 1 {
		return 1
	}
	if h > 5 {
		return 5
	}
	return h
}

// Init 一次性打印极简单行启动头并启动转轮；如配置了初始提示词则紧随其后启动首轮。
func (m *Model) Init() tea.Cmd {
	header := RenderHeader(m.cfg.ModelName, string(m.currentMode()), m.cfg.WorkDir, m.width, m.pal)
	seq := []tea.Cmd{tea.Println(header)}
	if m.cfg.InitialPrompt != "" {
		prompt := m.cfg.InitialPrompt
		seq = append(seq, func() tea.Msg { return initialPromptMsg{prompt: prompt} })
	}
	cmds := []tea.Cmd{tea.Sequence(seq...), m.spinner.Tick}
	if m.cfg.QueryTheme {
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	return tea.Batch(cmds...)
}

// Update 处理键盘、粘贴、窗口尺寸变化与串行 Runner 流消息。
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
		return m, nil

	case tea.BackgroundColorMsg:
		m.pal = NewPalette(msg.IsDark())
		applyInputStyle(&m.input, m.pal)
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case initialPromptMsg:
		return m, m.submitText(msg.prompt)

	case streamItem:
		return m, m.handleStreamItem(msg)

	case streamClosedMsg:
		if msg.turnID == m.turnID && m.running {
			return m, m.finishTurn(nil)
		}
		return m, nil

	case tea.PasteMsg:
		// 审批激活期间坚决吞掉粘贴，绝不允许粘贴正文里的 y/s/a/Enter 误批（蓝图 §5.1）。
		if m.focus == focusApproval {
			return m, nil
		}
		cleaned := SanitizeBlock(msg.Content)
		if cleaned != "" {
			m.input.InsertString(cleaned)
			m.slashDismissed = false
		}
		return m, nil

	case tea.KeyPressMsg:
		return m, m.handleKey(msg)
	}

	if m.focus == focusInput {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) resize(w, h int) {
	if w < 20 {
		w = 20
	}
	if h < 6 {
		h = 6
	}
	m.width = w
	m.height = h
	m.input.SetWidth(max(12, w-2))
	m.input.MaxHeight = clampInputHeight(h)
	if m.input.Height() > m.input.MaxHeight {
		m.input.SetHeight(m.input.MaxHeight)
	}
}

func (m *Model) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.Key()

	if isCtrlC(k) {
		m.denyAllApprovals()
		if m.running {
			m.cancelActiveTurn()
			return nil
		}
		return tea.Quit
	}

	if m.focus == focusApproval && m.approval != nil {
		return m.handleApprovalKey(k)
	}

	// Esc 严格单焦点优先级：1) 关斜杠建议 -> 2) 拒绝审批(上方已处理) -> 3) 取消运行中回合。
	if k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "" {
		if m.slashSuggestionsVisible() {
			m.slashDismissed = true
			return nil
		}
		if m.running {
			m.cancelActiveTurn()
		}
		return nil
	}

	// Enter 处理：仅匹配真实 Enter/Ctrl+M（拒绝 KeyExtended{Text:"enter"}），支持末尾 \ 续行。
	if isPlainEnter(k) {
		val := m.input.Value()
		if hasTrailingContinuation(val) {
			m.input.SetValue(val[:len(val)-1] + "\n")
			m.input.MoveToEnd()
			m.slashDismissed = false
			return nil
		}
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return nil
		}
		// 运行中按下 Enter 若该输入被忙状态拦截，必须原样保留草稿，绝不 Reset。
		if !m.canSubmitWhileBusy(trimmed) {
			return tea.Println(m.pal.Warn.Render(FitWidth("▸ "+m.msg.SlashBusyBlocked, m.width)))
		}
		m.input.Reset()
		m.slashDismissed = false
		return m.submitText(trimmed)
	}

	prev := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.input.Value() != prev {
		m.slashDismissed = false
	}
	return cmd
}

func (m *Model) handleApprovalKey(k tea.Key) tea.Cmd {
	ap := m.approval
	if ap == nil {
		m.focus = focusInput
		return nil
	}
	if k.IsRepeat {
		return nil
	}
	switch {
	case k.Code == tea.KeyLeft && k.Mod == 0 && k.Text == "",
		k.Code == tea.KeyTab && k.Mod == tea.ModShift && k.Text == "":
		ap.move(-1)
		return nil
	case k.Code == tea.KeyRight && k.Mod == 0 && k.Text == "",
		k.Code == tea.KeyTab && k.Mod == 0 && k.Text == "":
		ap.move(1)
		return nil
	}
	if decision, ok := ap.decisionForKey(k); ok {
		// 拒绝操作（Esc/n/d）始终零延迟放行；任何允许操作在审批刚弹出的保护窗口内忽略，
		// 抵御无键盘增强协议终端的 OS 连发键跨弹窗误批。
		if decision != permission.OutcomeDeny && !m.approvalShownAt.IsZero() && m.nowTime().Sub(m.approvalShownAt) < approvalGuardWindow {
			return nil
		}
		m.resolveApproval(ap.Target, decision)
	}
	return nil
}

func (m *Model) nowTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// resolveApproval 按归属目标校验后落槌；如还有排队的并发问询则顺序切至下一条，
// 全部审批结束后原样恢复最初冻结的草稿。
func (m *Model) resolveApproval(target ApprovalTarget, decision permission.GrantDecision) bool {
	if m.approval == nil || !m.approval.resolve(target, decision) {
		return false
	}
	draft := m.approval.FrozenDraft
	if len(m.pendingPrompts) > 0 {
		next := m.pendingPrompts[0]
		m.pendingPrompts = m.pendingPrompts[1:]
		next.FrozenDraft = draft
		next.rebuildChoices(m.msg)
		m.approval = next
		m.approvalShownAt = m.nowTime()
		m.focus = focusApproval
		return true
	}
	m.approval = nil
	m.approvalShownAt = time.Time{}
	m.focus = focusInput
	m.input.SetValue(draft)
	m.input.MoveToEnd()
	m.input.Focus()
	return true
}

// denyAllApprovals 在取消、结束或退出时拒绝当前及全部排队审批，并恢复冻结草稿，
// 确保没有任何并发 PromptFunc 协程被永久挂起。
func (m *Model) denyAllApprovals() {
	if m.approval == nil && len(m.pendingPrompts) == 0 {
		return
	}
	draft := ""
	hasDraft := false
	if m.approval != nil {
		draft = m.approval.FrozenDraft
		hasDraft = true
		m.approval.resolve(m.approval.Target, permission.OutcomeDeny)
		m.approval = nil
	}
	for _, queued := range m.pendingPrompts {
		queued.resolve(queued.Target, permission.OutcomeDeny)
	}
	m.pendingPrompts = nil
	m.approvalShownAt = time.Time{}
	m.focus = focusInput
	if hasDraft {
		m.input.SetValue(draft)
		m.input.MoveToEnd()
		m.input.Focus()
	}
}

func (m *Model) cancelActiveTurn() {
	m.turnCanceled = true
	if m.turnCancel != nil {
		m.turnCancel()
	}
	m.statusKey = "interrupted"
}

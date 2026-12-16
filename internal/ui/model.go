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

type commitKind int

const (
	commitNone commitKind = iota
	commitPrompt
	commitProse
	commitTool
	commitOther
)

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
	atPicker       atPickerState
	queuedPrompt   string
	lastCommitted  commitKind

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

	now            func() time.Time
	approval       *approvalState
	approvalGuard  approvalRepeatGuard
	pendingPrompts []*approvalState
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
			m.syncAtPicker()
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

	m.syncAtPickerIfNeeded()

	// @file 补全交互优先于普通回车发送与 Esc 取消回合，但不抢占审批焦点。
	if m.atPickerVisible() {
		switch {
		case k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "":
			m.atPicker.dismiss()
			return nil
		case (k.Code == tea.KeyUp && k.Mod == 0 && k.Text == "") || (k.Code == 'p' && k.Mod == tea.ModCtrl && k.Text == ""):
			m.atPicker.move(-1)
			return nil
		case (k.Code == tea.KeyDown && k.Mod == 0 && k.Text == "") || (k.Code == 'n' && k.Mod == tea.ModCtrl && k.Text == ""):
			m.atPicker.move(1)
			return nil
		case (k.Code == tea.KeyTab && k.Mod == 0 && k.Text == "") || isPlainEnter(k):
			m.atPicker.accept(&m.input)
			return nil
		}
	}

	// Esc 严格单焦点优先级：1) 关 @file 补全(上方已处理) -> 2) 关斜杠建议 -> 3) 拒绝审批(上方已处理) -> 4) 取消运行中回合。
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

	// Enter 处理：仅匹配真实 Enter/Ctrl+M（拒绝 KeyExtended{Text:"enter"}），支持末尾 \ 续行与忙期单条排队。
	if isPlainEnter(k) {
		val := m.input.Value()
		if hasTrailingContinuation(val) {
			m.input.SetValue(val[:len(val)-1] + "\n")
			m.input.MoveToEnd()
			m.slashDismissed = false
			m.syncAtPicker()
			return nil
		}
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return nil
		}
		// 运行中按下 Enter 若该输入被忙状态拦截（如被拒斜杠或已有排队消息），原样保留草稿绝不清空。
		if !m.canSubmitWhileBusy(trimmed) {
			warn := m.msg.SlashBusyBlocked
			if !strings.HasPrefix(trimmed, "/") && m.queuedPrompt != "" {
				warn = m.msg.QueueFull
			}
			return m.printLine(m.pal.Warn, "▸ "+warn)
		}
		m.input.Reset()
		m.slashDismissed = false
		m.atPicker.close()
		if m.running && !strings.HasPrefix(trimmed, "/") {
			m.queuedPrompt = val
			return nil
		}
		return m.submitText(trimmed)
	}

	prev := m.input.Value()
	prevLine, prevCol := m.input.Line(), m.input.Column()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.input.Value() != prev {
		m.slashDismissed = false
	}
	if m.input.Value() != prev || m.input.Line() != prevLine || m.input.Column() != prevCol {
		m.syncAtPicker()
	}
	return cmd
}

func (m *Model) nowTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *Model) cancelActiveTurn() {
	m.turnCanceled = true
	if m.turnCancel != nil {
		m.turnCancel()
	}
	m.statusKey = "interrupted"
	m.restoreQueuedPrompt()
}

func (m *Model) restoreQueuedPrompt() {
	if m.queuedPrompt == "" {
		return
	}
	restored := m.queuedPrompt
	m.queuedPrompt = ""
	if cur := m.input.Value(); cur != "" {
		m.input.SetValue(restored + "\n" + cur)
	} else {
		m.input.SetValue(restored)
	}
	m.input.MoveToEnd()
	m.slashDismissed = false
	m.syncAtPicker()
}

func (m *Model) submitText(text string) tea.Cmd {
	if strings.HasPrefix(text, "/") {
		return m.handleSlash(text)
	}
	if m.running {
		if m.queuedPrompt == "" {
			m.queuedPrompt = text
			return nil
		}
		return m.printLine(m.pal.Warn, "▸ "+m.msg.QueueFull)
	}
	return m.startTurn(text)
}

func (m *Model) setLang(lang i18n.Lang) {
	m.lang = lang
	m.msg = i18n.For(lang)
	m.input.Placeholder = m.msg.InputPlaceholder
	if m.approval != nil {
		m.approval.rebuildChoices(m.msg)
	}
	for _, queued := range m.pendingPrompts {
		queued.rebuildChoices(m.msg)
	}
}

func (m *Model) syncAtPicker() {
	if m.focus != focusInput {
		m.atPicker.close()
		return
	}
	m.atPicker.sync(m.input, m.cfg.ListFiles, m.parentCtx, m.nowTime())
}

func (m *Model) syncAtPickerIfNeeded() {
	if m.focus != focusInput || m.cfg.ListFiles == nil {
		return
	}
	if m.input.Value() != m.atPicker.lastVal || m.input.Line() != m.atPicker.lastLine || m.input.Column() != m.atPicker.lastCol {
		m.atPicker.sync(m.input, m.cfg.ListFiles, m.parentCtx, m.nowTime())
	}
}

func (m *Model) atPickerVisible() bool {
	if m.focus != focusInput || m.cfg.ListFiles == nil {
		return false
	}
	m.syncAtPickerIfNeeded()
	return m.atPicker.active && len(m.atPicker.matches) > 0
}

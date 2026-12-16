package ui

import (
	"context"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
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
	commitThinking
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

	slashPicker        slashPickerState
	atPicker           atPickerState
	optionPicker       optionPickerState
	attach             attachmentState
	effort             string
	quitting           bool
	queuedPrompt       string
	retainedDraft      string
	queueOverflowWarn  bool
	lastCommitted      commitKind
	committedLines     int
	committedScrolled  int
	committedHistory   []string
	committedSaturated bool
	lastFillerLines    int
	viewScrolledAbove  int
	pendingPrintSync   int
	cursorSyncFlip     bool

	running              bool
	turnID               int64
	turnEnded            bool
	turnCanceled         bool
	turnCancel           context.CancelFunc
	turnCh               <-chan streamItem
	pendingTurnResult    *runner.TurnResult
	hookBusy             bool
	hookCanceled         bool
	hookID               int64
	hookCancel           context.CancelFunc
	statusKey            string
	turnUsage            llm.Usage
	streamBlocks         map[string]*streamBlock
	streamOrder          []string
	thinking             thinkingState
	lastThinkingText     string
	lastThinkingDurMS    int64
	lastThinkingExpanded bool
	expandThinking       bool
	activeTools          map[string]*activeTool
	activeToolOrder      []string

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
		effort:       normalizeEffortOrDefault(cfg.Effort),
		streamBlocks: make(map[string]*streamBlock),
		activeTools:  make(map[string]*activeTool),
	}
}

// Init 一次性打印极简单行启动头并启动转轮；如配置了初始提示词则紧随其后启动首轮。
func (m *Model) Init() tea.Cmd {
	header := RenderHeader(m.cfg.ModelName, string(m.currentMode()), m.cfg.WorkDir, m.width, m.pal)
	// 启动头后附加 1 行呼吸空行，避免底部输入分隔线直接紧贴启动头。
	// Init 显式串联 cursorSyncCmd（仅翻转一次），清空 pendingPrintSync 避免与 printLineMessage 双重翻转抵消。
	seq := []tea.Cmd{m.commitPrintln(header + "\n")}
	m.pendingPrintSync = 0
	if m.cfg.InitialPrompt != "" {
		prompt := m.cfg.InitialPrompt
		seq = append(seq, func() tea.Msg { return initialPromptMsg{prompt: prompt} })
	} else {
		seq = append(seq, cursorSyncCmd)
	}
	cmds := []tea.Cmd{tea.Sequence(seq...), m.spinner.Tick}
	if m.cfg.QueryTheme {
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	return tea.Batch(cmds...)
}

// Update 处理键盘、粘贴、窗口尺寸变化与串行 Runner 流消息。
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.quitting {
		switch msg := msg.(type) {
		case quitFlushMsg:
			return m, tea.Quit
		case streamItem:
			if msg.prompt != nil && msg.prompt.reply != nil {
				select {
				case msg.prompt.reply <- permission.AskResponse{Decision: permission.OutcomeDeny}:
				default:
				}
			}
		}
		return m, nil
	}

	switch msg := msg.(type) {
	case externalQuitMsg:
		return m, m.beginQuit()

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

	case cursorSyncMsg:
		m.cursorSyncFlip = !m.cursorSyncFlip
		return m, nil

	case tea.ColorProfileMsg, tea.EnvMsg, tea.FocusMsg, tea.BlurMsg,
		tea.ModeReportMsg, tea.KeyboardEnhancementsMsg, tea.TerminalVersionMsg, tea.CursorPositionMsg:
		return m, nil

	case streamItem:
		return m, m.handleStreamItem(msg)

	case streamBatchMsg:
		return m, m.handleStreamBatch(msg)

	case streamClosedMsg:
		if msg.turnID == m.turnID && m.running {
			return m, m.finishTurn(m.pendingTurnResult)
		}
		return m, nil

	case atFilesLoadedMsg:
		if m.focus == focusInput && !m.optionPicker.active {
			m.atPicker.onLoaded(msg, m.input, m.nowTime(), m.atPickerPageBudget())
		}
		return m, nil

	case optionPickerLoadedMsg:
		return m, m.handleOptionPickerLoaded(msg)

	case hookResultMsg:
		return m, m.handleHookResult(msg)

	case attachLoadedMsg:
		return m, m.handleAttachLoaded(msg)

	case tea.PasteMsg:
		// 审批激活期间坚决吞掉粘贴，绝不允许粘贴正文里的 y/s/a/Enter 误批（蓝图 §5.1）。
		if m.focus == focusApproval {
			return m, nil
		}
		if m.optionPicker.active || m.optionPicker.loading {
			if !m.optionPicker.loading {
				if clean := SanitizeInline(msg.Content); clean != "" {
					m.optionPicker.setFilter(m.optionPicker.filter+clean, m.optionPickerVisibleBudget())
				}
			}
			return m, nil
		}
		cleaned := SanitizeBlock(msg.Content)
		if cleaned != "" {
			m.input.InsertString(cleaned)
			m.slashPicker.onInputEdited(m.input.Value())
			return m, m.syncAtPicker()
		}
		return m, nil

	case tea.KeyPressMsg:
		return m, m.handleKey(msg)
	}

	if m.focus == focusInput {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		if cmd == nil && m.pendingPrintSync > 0 {
			m.pendingPrintSync--
			m.cursorSyncFlip = !m.cursorSyncFlip
		}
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
	oldW, oldH := m.width, m.height
	m.width = w
	m.height = h
	m.onResizeCommitted(oldW, oldH, w, h)
	m.input.SetWidth(max(12, w-2))
	m.input.MaxHeight = clampInputHeight(h)
	if m.input.Height() > m.input.MaxHeight {
		m.input.SetHeight(m.input.MaxHeight)
	}
	if m.optionPicker.active {
		m.optionPicker.pageSize = m.optionPickerVisibleBudget()
		m.optionPicker.clampSelection()
	}
	if m.atPicker.active {
		m.atPicker.pageSize = m.atPickerPageBudget()
		m.atPicker.clampSelection()
	}
	if m.slashSuggestionsVisible() {
		m.slashPicker.clampSelection(len(matchingSlashItems(m.input.Value())), m.slashPickerPageBudget())
	}
}

func (m *Model) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.Key()

	if isCtrlC(k) {
		return m.handleCtrlC()
	}

	if m.focus == focusApproval && m.approval != nil {
		return m.handleApprovalKey(k)
	}

	if cmd, handled := m.handleOptionPickerKey(k); handled {
		return cmd
	}

	if isCtrlD(k) && !m.running && !m.hookBusy && m.input.Value() == "" {
		return m.beginQuit()
	}

	if isCtrlO(k) {
		return m.expandLastThinking()
	}

	loadCmd := m.syncAtPickerIfNeeded()

	// @file 与斜杠菜单交互优先于普通回车发送与 Esc 取消回合，但不抢占审批焦点。
	if m.atPickerVisible() {
		switch {
		case k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "":
			m.atPicker.dismiss()
			return nil
		case (k.Code == tea.KeyUp && k.Mod == 0 && k.Text == "") || (k.Code == 'p' && k.Mod == tea.ModCtrl && k.Text == ""):
			m.atPicker.move(-1, m.atPickerPageBudget())
			return nil
		case (k.Code == tea.KeyDown && k.Mod == 0 && k.Text == "") || (k.Code == 'n' && k.Mod == tea.ModCtrl && k.Text == ""):
			m.atPicker.move(1, m.atPickerPageBudget())
			return nil
		case (k.Code == tea.KeyTab && k.Mod == 0 && k.Text == "") || isPlainEnter(k):
			m.atPicker.accept(&m.input)
			return nil
		}
	}

	if cmd, handled := m.handleSlashPickerKey(k); handled {
		return tea.Batch(loadCmd, cmd)
	}
	if cmd, handled := m.handleAttachmentKey(k); handled {
		return tea.Batch(loadCmd, cmd)
	}

	// Esc 严格单焦点优先级：1) 关 @file 补全(含异步加载中) -> 2) 关斜杠菜单 -> 3) 拒绝审批 -> 4) 取消异步钩子/运行中回合。
	if k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "" {
		if m.atPickerVisible() || m.atPicker.loading {
			m.atPicker.dismiss()
			return nil
		}
		if m.slashSuggestionsVisible() {
			m.slashPicker.dismiss()
			return nil
		}
		if m.hookBusy {
			return m.cancelActiveHook()
		}
		if m.running {
			return m.cancelActiveTurn()
		}
		if m.attach.loading {
			m.attach.cancelLoad()
			return nil
		}
		if m.retainedDraft != "" {
			m.retainedDraft = ""
			m.queueOverflowWarn = false
		}
		return nil
	}

	// Enter 处理：仅匹配真实 Enter/Ctrl+M（拒绝 KeyExtended{Text:"enter"}），支持末尾 \ 续行、空输入恢复暂存草稿与运行期单条排队。
	if isPlainEnter(k) {
		val := m.input.Value()
		if hasTrailingContinuation(val) {
			m.input.SetValue(val[:len(val)-1] + "\n")
			m.input.MoveToEnd()
			m.slashPicker.onInputEdited(m.input.Value())
			return tea.Batch(loadCmd, m.syncAtPicker())
		}
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			if !m.running && !m.hookBusy && m.retainedDraft != "" {
				draft := strings.TrimSpace(m.retainedDraft)
				m.retainedDraft = ""
				m.queueOverflowWarn = false
				if draft != "" {
					return tea.Batch(loadCmd, m.submitText(draft))
				}
			}
			if len(m.attach.items) > 0 {
				return tea.Batch(loadCmd, m.submitAttachmentsOnly())
			}
			return loadCmd
		}
		// 运行中按下 Enter 若该输入被忙状态拦截（如钩子运行中、被拒斜杠、带附件或已有排队消息），原样保留草稿与附件。
		if !m.canSubmitWhileBusy(trimmed) {
			warn := m.msg.SlashBusyBlocked
			if !strings.HasPrefix(trimmed, "/") && m.running && !m.hookBusy && m.queuedPrompt != "" && len(m.attach.items) == 0 {
				warn = m.msg.QueueFull
			}
			return tea.Batch(loadCmd, m.printLine(m.pal.Warn, "▸ "+warn))
		}
		m.input.Reset()
		m.slashPicker.reset()
		m.atPicker.cancelLoad()
		m.atPicker.close()
		if m.running && !m.hookBusy && !strings.HasPrefix(trimmed, "/") {
			m.queuedPrompt = val
			m.queueOverflowWarn = false
			return loadCmd
		}
		return tea.Batch(loadCmd, m.submitText(trimmed))
	}

	prev := m.input.Value()
	prevLine, prevCol := m.input.Line(), m.input.Column()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.input.Value() != prev {
		m.slashPicker.onInputEdited(m.input.Value())
	}
	if m.input.Value() != prev || m.input.Line() != prevLine || m.input.Column() != prevCol {
		return tea.Batch(loadCmd, cmd, m.syncAtPicker())
	}
	return tea.Batch(loadCmd, cmd)
}

func (m *Model) nowTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *Model) submitText(text string) tea.Cmd {
	if strings.HasPrefix(text, "/") {
		return m.handleSlash(text)
	}
	if m.hookBusy {
		return m.printLine(m.pal.Warn, "▸ "+m.msg.SlashBusyBlocked)
	}
	if m.running {
		if len(m.attach.items) > 0 {
			return m.printLine(m.pal.Warn, "▸ "+m.msg.SlashBusyBlocked)
		}
		if m.queuedPrompt == "" {
			m.queuedPrompt = text
			m.queueOverflowWarn = false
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
	if m.cfg.Hooks.OnLangChange != nil {
		m.cfg.Hooks.OnLangChange(lang)
	}
}

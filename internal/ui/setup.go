package ui

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
)

// SetupOptions 配置 Bubble Tea v2 主屏交互式配置向导。
type SetupOptions struct {
	Lang          i18n.Lang
	AllowSkip     bool
	Detected      config.DetectedSetup
	ConfigPath    string
	EnvCheck      func(name string) bool
	IsDark        bool
	QueryTheme    bool
	InitialWidth  int
	InitialHeight int
	ColorProfile  *colorprofile.Profile
}

// RunSetup 在主屏内联运行 Bubble Tea v2 两步配置向导（绝不启用 AltScreen）。
// 返回填写结果、是否确认保存以及运行错误；用户取消、跳过或中断时返回 (zero, false, nil)。
func RunSetup(ctx context.Context, in io.Reader, out io.Writer, opts SetupOptions) (config.SetupInput, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	progCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	m := newSetupModel(opts)
	teaOpts := []tea.ProgramOption{tea.WithContext(progCtx)}
	if in != nil {
		teaOpts = append(teaOpts, tea.WithInput(in))
	}
	if out != nil {
		teaOpts = append(teaOpts, tea.WithOutput(out))
	}
	if opts.InitialWidth > 0 && opts.InitialHeight > 0 {
		teaOpts = append(teaOpts, tea.WithWindowSize(opts.InitialWidth, opts.InitialHeight))
	}
	if opts.ColorProfile != nil {
		teaOpts = append(teaOpts, tea.WithColorProfile(*opts.ColorProfile))
	}

	finalModel, err := tea.NewProgram(m, teaOpts...).Run()
	if err != nil {
		if errors.Is(err, tea.ErrProgramKilled) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return config.SetupInput{}, false, nil
		}
		return config.SetupInput{}, false, err
	}
	sm, ok := finalModel.(*setupModel)
	if !ok || !sm.submitted {
		return config.SetupInput{}, false, nil
	}
	return sm.result, true, nil
}

type setupStep int

const (
	setupStepPicker setupStep = iota
	setupStepForm
)

const (
	setupFieldProvider = iota
	setupFieldBaseURL
	setupFieldModel
	setupFieldAPIKeyEnv
	setupFieldLanguage
	setupFieldCount
)

type setupOption struct {
	name      string
	template  string // 仅自定义模板项使用（如 custom-openai / custom-anthropic），避免与真实别名冲突
	protocol  string
	baseURL   string
	apiKeyEnv string
	model     string
	source    string // "global", "project", "env", "preset", "custom", "skip"
	envSet    bool
	custom    bool
	skip      bool
}

type setupModel struct {
	opts           SetupOptions
	step           setupStep
	lang           i18n.Lang
	formLang       i18n.Lang
	pal            Palette
	width          int
	height         int
	envCheck       func(string) bool
	options        []setupOption
	cursor         int
	scrollOffset   int
	selected       setupOption
	inputs         [4]textinput.Model
	focus          int
	submitErr      string
	apiKeyPasteErr bool
	submitted      bool
	canceled       bool
	result         config.SetupInput
}

func newSetupModel(opts SetupOptions) *setupModel {
	lang := opts.Lang
	if lang != i18n.LangZH {
		lang = i18n.LangEN
	}
	envCheck := opts.EnvCheck
	if envCheck == nil {
		envCheck = func(name string) bool { return os.Getenv(name) != "" }
	}
	w, h := opts.InitialWidth, opts.InitialHeight
	if w <= 0 {
		w = 80
	}
	if h <= 0 {
		h = 24
	}
	m := &setupModel{
		opts:     opts,
		step:     setupStepPicker,
		lang:     lang,
		formLang: lang,
		pal:      NewPalette(opts.IsDark),
		width:    w,
		height:   h,
		envCheck: envCheck,
		options:  buildSetupOptions(opts.Detected, opts.AllowSkip, envCheck),
	}
	m.syncPickerScroll()
	return m
}

func (m *setupModel) Init() tea.Cmd {
	if m.opts.QueryTheme {
		return tea.RequestBackgroundColor
	}
	return nil
}

func (m *setupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = max(24, msg.Width)
		m.height = max(6, msg.Height)
		m.syncPickerScroll()
		if m.step == setupStepForm {
			m.resizeInputs()
		}
		return m, nil

	case tea.BackgroundColorMsg:
		m.pal = NewPalette(msg.IsDark())
		if m.step == setupStepForm {
			m.applyInputStyles()
		}
		return m, nil

	case tea.PasteMsg:
		if m.step == setupStepForm && m.focus < setupFieldLanguage {
			m.handlePaste(msg.Content)
		}
		return m, nil

	case tea.KeyPressMsg:
		return m, m.handleKey(msg)
	}
	if m.step == setupStepForm && m.focus < setupFieldLanguage {
		var cmd tea.Cmd
		m.inputs[m.focus], cmd = m.inputs[m.focus].Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *setupModel) handlePaste(raw string) {
	cleaned := SanitizeInline(raw)
	if cleaned == "" {
		return
	}
	ti := &m.inputs[m.focus]
	val := []rune(ti.Value())
	pos := min(max(0, ti.Position()), len(val))
	ins := []rune(cleaned)
	next := make([]rune, 0, len(val)+len(ins))
	next = append(next, val[:pos]...)
	next = append(next, ins...)
	next = append(next, val[pos:]...)
	nextStr := string(next)

	// 在 api_key_env 字段粘贴非法环境变量名或明文密钥时直接丢弃，绝不回显到终端。
	// 规则与 config.ValidateSetupInput 完全一致，放行 SK_TEST_TOKEN 等合法大写变量名。
	if m.focus == setupFieldAPIKeyEnv {
		trimmed := strings.TrimSpace(cleaned)
		if isInvalidAPIKeyEnv(strings.TrimSpace(nextStr)) ||
			strings.HasPrefix(trimmed, "sk_live_") || strings.HasPrefix(trimmed, "sk_test_") ||
			strings.ContainsAny(trimmed, "-: \t\r\n") {
			m.apiKeyPasteErr = true
			m.submitErr = m.tr(
				"Enter an ENV VAR NAME like GLM_API_KEY, not the actual secret key.",
				"请输入环境变量名（如 GLM_API_KEY），切勿粘贴实际密钥。",
			)
			return
		}
		m.apiKeyPasteErr = false
	}

	ti.SetValue(nextStr)
	ti.SetCursor(pos + len(ins))
	m.submitErr = ""
}

func (m *setupModel) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.Key()
	if isCtrlC(k) {
		m.canceled = true
		return tea.Quit
	}
	if m.step == setupStepPicker {
		return m.handlePickerKey(k)
	}
	return m.handleFormKey(msg, k)
}

func (m *setupModel) handlePickerKey(k tea.Key) tea.Cmd {
	switch {
	case (k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "") ||
		(k.Code == 'd' && k.Mod == tea.ModCtrl && k.Text == "") ||
		(k.Mod == 0 && k.Text == "q"):
		m.canceled = true
		return tea.Quit
	case m.opts.AllowSkip && k.Mod == 0 && strings.EqualFold(k.Text, "s"):
		m.canceled = true
		return tea.Quit
	case (k.Code == tea.KeyUp && k.Mod == 0) || (k.Code == 'p' && k.Mod == tea.ModCtrl) || (k.Mod == 0 && k.Text == "k"):
		if len(m.options) > 0 {
			m.cursor = (m.cursor - 1 + len(m.options)) % len(m.options)
			m.syncPickerScroll()
		}
		return nil
	case (k.Code == tea.KeyDown && k.Mod == 0) || (k.Code == 'n' && k.Mod == tea.ModCtrl) || (k.Mod == 0 && k.Text == "j"):
		if len(m.options) > 0 {
			m.cursor = (m.cursor + 1) % len(m.options)
			m.syncPickerScroll()
		}
		return nil
	case isPlainEnter(k):
		if len(m.options) == 0 {
			m.canceled = true
			return tea.Quit
		}
		opt := m.options[m.cursor]
		if opt.skip {
			m.canceled = true
			return tea.Quit
		}
		return m.enterForm(opt)
	}
	return nil
}

func (m *setupModel) enterForm(opt setupOption) tea.Cmd {
	if opt.protocol == "" {
		opt.protocol = "openai-compat"
	}
	m.selected = opt
	m.step = setupStepForm
	m.focus = setupFieldProvider
	m.submitErr = ""
	m.apiKeyPasteErr = false
	m.formLang = m.lang

	placeholders := [4]string{"my-provider", "https://api.example.com/v1", "model-id", "OPENAI_API_KEY"}
	if opt.protocol == "anthropic" {
		placeholders[setupFieldBaseURL] = "https://api.anthropic.com"
		placeholders[setupFieldAPIKeyEnv] = "ANTHROPIC_API_KEY"
	}
	values := [4]string{
		SanitizeInline(opt.name),
		SanitizeInline(opt.baseURL),
		SanitizeInline(opt.model),
		SanitizeInline(opt.apiKeyEnv),
	}
	if opt.custom {
		values[setupFieldProvider] = ""
	}

	for i := range m.inputs {
		ti := textinput.New()
		ti.Prompt = ""
		ti.EchoMode = textinput.EchoNormal // 所有字段明文可见，禁止隐藏环境变量名输入
		ti.Placeholder = placeholders[i]
		ti.SetVirtualCursor(false)
		ti.SetValue(values[i])
		ti.CursorEnd()
		ti.Blur()
		m.inputs[i] = ti
	}
	m.applyInputStyles()
	m.resizeInputs()
	return m.inputs[m.focus].Focus()
}

func (m *setupModel) applyInputStyles() {
	st := textinput.DefaultStyles(m.pal.IsDark)
	st.Focused.Placeholder = m.pal.Muted
	st.Blurred.Placeholder = m.pal.Muted
	st.Focused.Prompt = lipgloss.NewStyle()
	st.Blurred.Prompt = lipgloss.NewStyle()
	for i := range m.inputs {
		m.inputs[i].SetStyles(st)
	}
}

func (m *setupModel) resizeInputs() {
	w := m.width - 4
	if m.formInlineLayout() {
		w = m.width - m.formLabelColWidth() - 4
	}
	w = max(12, min(w, 68))
	for i := range m.inputs {
		m.inputs[i].SetWidth(w)
	}
}

func (m *setupModel) setFocus(idx int) tea.Cmd {
	if m.focus < setupFieldLanguage {
		m.inputs[m.focus].Blur()
	}
	m.focus = (idx + setupFieldCount) % setupFieldCount
	if m.focus != setupFieldAPIKeyEnv {
		m.apiKeyPasteErr = false
	}
	if m.focus < setupFieldLanguage {
		m.inputs[m.focus].CursorEnd()
		return m.inputs[m.focus].Focus()
	}
	return nil
}

func (m *setupModel) handleFormKey(msg tea.KeyPressMsg, k tea.Key) tea.Cmd {
	switch {
	case k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "":
		if m.focus < setupFieldLanguage {
			m.inputs[m.focus].Blur()
		}
		m.submitErr = ""
		m.apiKeyPasteErr = false
		m.step = setupStepPicker
		m.syncPickerScroll()
		return nil
	case k.Code == 's' && k.Mod == tea.ModCtrl && k.Text == "":
		return m.trySubmit()
	case (k.Code == tea.KeyTab && k.Mod == 0) || (k.Code == tea.KeyDown && k.Mod == 0):
		return m.setFocus(m.focus + 1)
	case (k.Code == tea.KeyTab && k.Mod == tea.ModShift) || (k.Code == tea.KeyUp && k.Mod == 0):
		return m.setFocus(m.focus - 1)
	case isPlainEnter(k):
		if m.focus < setupFieldLanguage {
			return m.setFocus(m.focus + 1)
		}
		return m.trySubmit()
	}

	if m.focus == setupFieldLanguage {
		switch {
		case k.Code == tea.KeyLeft || k.Code == tea.KeyRight || k.Code == tea.KeySpace ||
			(k.Mod == 0 && (k.Text == " " || k.Text == "h" || k.Text == "l")):
			if m.formLang == i18n.LangEN {
				m.formLang = i18n.LangZH
			} else {
				m.formLang = i18n.LangEN
			}
			m.lang = m.formLang
			m.resizeInputs()
			m.submitErr = ""
		case k.Mod == 0 && strings.EqualFold(k.Text, "e"):
			m.formLang, m.lang = i18n.LangEN, i18n.LangEN
			m.resizeInputs()
			m.submitErr = ""
		case k.Mod == 0 && strings.EqualFold(k.Text, "z"):
			m.formLang, m.lang = i18n.LangZH, i18n.LangZH
			m.resizeInputs()
			m.submitErr = ""
		}
		return nil
	}

	// 兼容不支持 bracketed paste 的终端：单次多字符键入粘贴到 api_key_env 时同样先拦截密钥。
	if m.focus == setupFieldAPIKeyEnv && len([]rune(k.Text)) > 1 {
		m.handlePaste(k.Text)
		return nil
	}

	prev := m.inputs[m.focus].Value()
	var cmd tea.Cmd
	m.inputs[m.focus], cmd = m.inputs[m.focus].Update(msg)
	if m.inputs[m.focus].Value() != prev {
		m.submitErr = ""
		if m.focus == setupFieldAPIKeyEnv {
			m.apiKeyPasteErr = false
		}
	}
	return cmd
}

func (m *setupModel) currentInput() config.SetupInput {
	return config.SetupInput{
		ProviderName: strings.TrimSpace(m.inputs[setupFieldProvider].Value()),
		Protocol:     m.selected.protocol,
		BaseURL:      strings.TrimSpace(m.inputs[setupFieldBaseURL].Value()),
		Model:        strings.TrimSpace(m.inputs[setupFieldModel].Value()),
		APIKeyEnv:    strings.TrimSpace(m.inputs[setupFieldAPIKeyEnv].Value()),
		Language:     string(m.formLang),
	}
}

func (m *setupModel) trySubmit() tea.Cmd {
	in := m.currentInput()
	err := config.ValidateSetupInput(in)
	if err == nil {
		m.result = in
		m.submitted = true
		return tea.Quit
	}
	var invalid *config.SetupInputError
	if errors.As(err, &invalid) {
		m.submitErr = m.localizedValidationError(invalid)
		switch invalid.Field {
		case "provider":
			return m.setFocus(setupFieldProvider)
		case "base_url":
			return m.setFocus(setupFieldBaseURL)
		case "model":
			return m.setFocus(setupFieldModel)
		case "api_key_env":
			return m.setFocus(setupFieldAPIKeyEnv)
		case "language":
			return m.setFocus(setupFieldLanguage)
		}
	}
	m.submitErr = SanitizeInline(err.Error())
	return nil
}

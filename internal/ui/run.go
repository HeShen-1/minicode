package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

// Config 配置 Bubble Tea v2 主屏流式 TUI 宿主。
// Input 与 Output 显式注入，避免 internal/ui 直接读写 os.Stdin/os.Stdout。
type Config struct {
	Runner         runner.Runner
	ParentCtx      context.Context  // 可选父上下文；Run(ctx) 自动注入并在退出时级联取消
	Now            func() time.Time // 可选时钟源（测试注入）；nil 默认 time.Now
	SessionID      string
	ModelName      string
	Mode           permission.Mode
	Gate           *permission.Gate
	GateID         string
	WorkDir        string
	Lang           i18n.Lang
	Input          io.Reader
	Output         io.Writer
	InitialWidth   int
	InitialHeight  int
	InitialPrompt  string
	IsDark         bool
	QueryTheme     bool // true 时启动后向终端查询明暗背景色
	ColorProfile   *colorprofile.Profile
	OnClear        func() // 仅清对话历史（不宣称已清除权限授权）
	OnResetSession func() // 同时重置对话历史与会话级权限授权
}

// Run 启动主屏流式 TUI（严禁启用 AltScreen），阻塞直到用户退出或 ctx 取消。
// 外部 ctx 取消或程序退出时，自动级联取消活跃回合的 turnCtx 并回收全部监听协程。
func Run(ctx context.Context, cfg Config) error {
	if cfg.Runner == nil {
		return fmt.Errorf("ui: Runner is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Lang == "" {
		cfg.Lang = i18n.LangEN
	}
	if cfg.Mode == "" {
		cfg.Mode = permission.ModeDefault
	}

	progCtx, progCancel := context.WithCancel(ctx)
	defer progCancel()
	cfg.ParentCtx = progCtx

	progDone := make(chan struct{})
	defer close(progDone)

	m := NewModel(cfg, progDone)
	opts := []tea.ProgramOption{
		tea.WithContext(progCtx),
	}
	if cfg.Input != nil {
		opts = append(opts, tea.WithInput(cfg.Input))
	}
	if cfg.Output != nil {
		opts = append(opts, tea.WithOutput(cfg.Output))
	}
	if cfg.InitialWidth > 0 && cfg.InitialHeight > 0 {
		opts = append(opts, tea.WithWindowSize(cfg.InitialWidth, cfg.InitialHeight))
	}
	if cfg.ColorProfile != nil {
		opts = append(opts, tea.WithColorProfile(*cfg.ColorProfile))
	}

	p := tea.NewProgram(m, opts...)
	_, err := p.Run()
	// 退出时立即取消父上下文，确保任何在途 Runner / PromptFunc 立刻解除阻塞。
	progCancel()
	m.denyAllApprovals()
	return err
}

// streamItem 把同一回合里的 Runner 事件、权限问询和终态合流到单一 FIFO 通道，
// 确保问询之前的所有已定稿内容都先按序落入原生 scrollback，绝不乱序或竞态。
type streamItem struct {
	turnID int64
	event  *runner.Event
	prompt *promptEnvelope
	done   *runner.TurnResult
}

type promptEnvelope struct {
	req   permission.PromptRequest
	reply chan permission.AskResponse
}

type streamClosedMsg struct {
	turnID int64
}

type initialPromptMsg struct {
	prompt string
}

// startTurnStream 启动单轮 Runner 协程，并返回串行化后的事件/审批通道与取消句柄。
func startTurnStream(parent context.Context, progDone <-chan struct{}, r runner.Runner, turnID int64, req runner.TurnRequest) (<-chan streamItem, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	turnCtx, cancel := context.WithCancel(parent)
	ch := make(chan streamItem, 64)

	terminalEmitted := false
	emit := func(ev runner.Event) {
		switch ev.Kind {
		case runner.EventTurnFinished, runner.EventTurnFailed, runner.EventTurnInterrupted:
			terminalEmitted = true
		}
		evCopy := ev
		select {
		case ch <- streamItem{turnID: turnID, event: &evCopy}:
		case <-progDone:
		}
	}

	promptFn := func(pCtx context.Context, pReq permission.PromptRequest) (permission.AskResponse, error) {
		if err := firstCtxErr(pCtx, turnCtx); err != nil {
			return permission.AskResponse{Decision: permission.OutcomeDeny}, err
		}
		replyCh := make(chan permission.AskResponse, 1)
		env := &promptEnvelope{req: pReq, reply: replyCh}
		select {
		case ch <- streamItem{turnID: turnID, prompt: env}:
		case <-pCtx.Done():
			return permission.AskResponse{Decision: permission.OutcomeDeny}, pCtx.Err()
		case <-turnCtx.Done():
			return permission.AskResponse{Decision: permission.OutcomeDeny}, turnCtx.Err()
		case <-progDone:
			return permission.AskResponse{Decision: permission.OutcomeDeny}, context.Canceled
		}
		select {
		case resp := <-replyCh:
			// 二次校验取消态：当 replyCh 与 ctx.Done() 同时就绪时，select 伪随机命中也不得放行。
			if err := firstCtxErr(pCtx, turnCtx); err != nil {
				return permission.AskResponse{Decision: permission.OutcomeDeny}, err
			}
			return resp, nil
		case <-pCtx.Done():
			return permission.AskResponse{Decision: permission.OutcomeDeny}, pCtx.Err()
		case <-turnCtx.Done():
			return permission.AskResponse{Decision: permission.OutcomeDeny}, turnCtx.Err()
		case <-progDone:
			return permission.AskResponse{Decision: permission.OutcomeDeny}, context.Canceled
		}
	}

	go func() {
		defer close(ch)
		res := r.RunTurn(turnCtx, req, promptFn, emit)
		if terminalEmitted {
			return
		}
		select {
		case ch <- streamItem{turnID: turnID, done: &res}:
		case <-progDone:
		}
	}()

	return ch, cancel
}

func firstCtxErr(ctxs ...context.Context) error {
	for _, c := range ctxs {
		if c != nil && c.Err() != nil {
			return c.Err()
		}
	}
	return nil
}

func waitStreamCmd(turnID int64, ch <-chan streamItem, progDone <-chan struct{}) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case item, ok := <-ch:
			if !ok {
				return streamClosedMsg{turnID: turnID}
			}
			return item
		case <-progDone:
			return streamClosedMsg{turnID: turnID}
		}
	}
}

var slashCommands = []string{"/help", "/lang", "/clear", "/new", "/exit", "/quit"}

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

// hasTrailingContinuation 判断文本末尾是否存在未转义的续行反斜杠（如 "foo \"）。
func hasTrailingContinuation(s string) bool {
	if s == "" || s[len(s)-1] != '\\' {
		return false
	}
	count := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func isCtrlC(k tea.Key) bool {
	return k.Code == 'c' && k.Mod == tea.ModCtrl && k.Text == ""
}

func isPlainEnter(k tea.Key) bool {
	if k.Text != "" {
		return false
	}
	if k.Code == tea.KeyEnter && k.Mod == 0 {
		return true
	}
	return k.Code == 'm' && k.Mod == tea.ModCtrl
}

// canSubmitWhileBusy 判断当前文本是否允许在运行中提交（不抹掉未提交的草稿）。
func (m *Model) canSubmitWhileBusy(trimmed string) bool {
	if !m.running {
		return true
	}
	if !strings.HasPrefix(trimmed, "/") {
		return false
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

func (m *Model) submitText(text string) tea.Cmd {
	if strings.HasPrefix(text, "/") {
		return m.handleSlash(text)
	}
	if m.running {
		return tea.Println(m.pal.Warn.Render(FitWidth("▸ "+m.msg.SlashBusyBlocked, m.width)))
	}
	return m.startTurn(text)
}

func (m *Model) handleSlash(line string) tea.Cmd {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return nil
	}
	cmd := strings.ToLower(fields[0])
	switch cmd {
	case "/help":
		return tea.Println(m.pal.Muted.Render(m.msg.SlashHelp))
	case "/lang":
		if len(fields) == 1 {
			info := fmt.Sprintf("lang=%s · %s", m.lang, m.msg.SlashLangUsage)
			return tea.Println(m.pal.Muted.Render(FitWidth(info, m.width)))
		}
		lang, err := i18n.ParseLang(fields[1])
		if err != nil {
			errLine := fmt.Sprintf("✗ %s · %s", SanitizeInline(err.Error()), m.msg.SlashLangUsage)
			return tea.Println(m.pal.Err.Render(FitWidth(errLine, m.width)))
		}
		m.setLang(lang)
		return tea.Println(m.pal.OK.Render(FitWidth("✓ "+m.msg.SlashLangChanged, m.width)))
	case "/clear", "/new":
		if m.running {
			return tea.Println(m.pal.Warn.Render(FitWidth("▸ "+m.msg.SlashBusyBlocked, m.width)))
		}
		m.turnUsage = llm.Usage{}
		if m.cfg.OnResetSession != nil {
			m.cfg.OnResetSession()
			return tea.Println(m.pal.Muted.Render(FitWidth("✓ "+m.msg.SlashClearedWithGrants, m.width)))
		}
		if m.cfg.OnClear != nil {
			m.cfg.OnClear()
		}
		return tea.Println(m.pal.Muted.Render(FitWidth("✓ "+m.msg.SlashCleared, m.width)))
	case "/exit", "/quit":
		m.denyAllApprovals()
		if m.running {
			m.cancelActiveTurn()
		}
		return tea.Sequence(tea.Println(m.pal.Muted.Render(m.msg.SlashGoodbye)), tea.Quit)
	default:
		return tea.Println(m.pal.Err.Render(FitWidth("✗ "+fmt.Sprintf(m.msg.SlashUnknownFmt, SanitizeInline(cmd)), m.width)))
	}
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

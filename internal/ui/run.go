package ui

import (
	"context"
	"fmt"
	"io"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/attach"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

// Options 配置 Bubble Tea v2 主屏流式 TUI 宿主。
// Input、Output、ListFiles 与 Hooks 显式注入，避免 internal/ui 直接耦合文件系统或 OS 标准流。
type Options struct {
	Runner         runner.Runner
	ParentCtx      context.Context                         // 可选父上下文；Run(ctx) 自动注入并在退出时级联取消
	Now            func() time.Time                        // 可选时钟源（测试注入）；nil 默认 time.Now
	ListFiles      func(context.Context) ([]string, error) // 可选工作区文件列表源，供 @file 模糊补全使用
	PasteImage     func(context.Context) (attach.Result, error)
	AttachFile     func(context.Context, string) (attach.Result, error)
	Hooks          HostHooks // 宿主斜杠命令钩子（/new /resume /model /effort /compact /mode /mcp /inspect）
	SessionID      string
	ProviderName   string
	ModelName      string
	Effort         string // 当前思考强度档位（缺省 "off"）
	Mode           permission.Mode
	Gate           *permission.Gate
	GateID         string
	WorkDir        string
	Workspace      WorkspaceMeta
	Lang           i18n.Lang
	Input          io.Reader
	Output         io.Writer
	InitialWidth   int
	InitialHeight  int
	InitialPrompt  string
	IsDark         bool
	QueryTheme     bool // true 时启动后向终端查询明暗背景色
	ColorProfile   *colorprofile.Profile
	OnClear        func() // 兼容 M1 回调：仅清对话历史（不宣称已清除权限授权）
	OnResetSession func() // 兼容 M1 回调：同时重置对话历史与会话级权限授权
}

// Config 保留 M1 命名兼容，与 Options 等价。
type Config = Options

// Run 启动主屏流式 TUI（严禁启用 AltScreen），阻塞直到用户退出或 ctx 取消。
// 外部 ctx 取消或程序退出时，自动级联取消活跃回合的 turnCtx 并回收全部监听协程。
func Run(ctx context.Context, cfg Options) error {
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

	if err := ctx.Err(); err != nil {
		return err
	}

	// progCtx 负责立即级联取消活跃 Runner 回合与宿主钩子；teaCtx 独立控制 Bubble Tea
	// 生命周期，使外部 ctx 取消 / SIGTERM 时先经 externalQuitMsg 刷出空帧擦除旧界面（P1-3）。
	progCtx, progCancel := context.WithCancel(ctx)
	defer progCancel()
	cfg.ParentCtx = progCtx

	teaCtx, teaCancel := context.WithCancel(context.Background())
	defer teaCancel()

	progDone := make(chan struct{})
	progClosed := false
	closeProgDone := func() {
		if !progClosed {
			progClosed = true
			close(progDone)
		}
	}
	defer closeProgDone()

	m := NewModel(cfg, progDone)
	opts := []tea.ProgramOption{
		tea.WithContext(teaCtx),
		// 禁用 Bubble Tea 内置 SIGINT/SIGTERM 监听，防止它在 externalQuitMsg 之前直接发 QuitMsg
		// 跳过 m.beginQuit() 空帧擦除；由宿主 ctx 取消统一驱动干净退场（P1-3）。
		tea.WithoutSignalHandler(),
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

	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			progCancel()
			sendDone := make(chan struct{})
			go func() {
				defer close(sendDone)
				p.Send(externalQuitMsg{})
			}()
			timer := time.NewTimer(300 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-progDone:
			case <-timer.C:
				teaCancel()
			}
			<-sendDone
		case <-progDone:
		}
	}()

	_, err := p.Run()
	// 退出时立即取消上下文并回收监控协程，确保任何在途 Runner / PromptFunc 立刻解除阻塞。
	progCancel()
	teaCancel()
	closeProgDone()
	<-watchDone
	m.denyAllApprovals()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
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

type streamBatchMsg []streamItem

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

	emit := func(ev runner.Event) {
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
		// 必须在 RunTurn 真正返回后再投递 done 终态信号，确保不会在 RunTurn 退出前启动后续回合或 /new。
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
		var first streamItem
		select {
		case item, ok := <-ch:
			if !ok {
				return streamClosedMsg{turnID: turnID}
			}
			first = item
		case <-progDone:
			return streamClosedMsg{turnID: turnID}
		}

		// 若首条为文本或思考增量，非阻塞合并通道内紧随的同类型同 BlockID 增量，
		// 遇到任意边界事件（不同 BlockID/非增量/审批/终态）立即停止并附于批次尾部，零丢包、零乱序。
		if !isCoalescableDelta(first) {
			return first
		}
		batch := []streamItem{first}
		const maxDrain = 64
		for drained := 0; drained < maxDrain; drained++ {
			select {
			case next, ok := <-ch:
				if !ok {
					if len(batch) == 1 {
						return batch[0]
					}
					return streamBatchMsg(batch)
				}
				last := &batch[len(batch)-1]
				if canCoalesceDelta(*last, next) {
					merged := *last.event
					merged.Text += next.event.Text
					last.event = &merged
					continue
				}
				batch = append(batch, next)
				return streamBatchMsg(batch)
			default:
				if len(batch) == 1 {
					return batch[0]
				}
				return streamBatchMsg(batch)
			}
		}
		if len(batch) == 1 {
			return batch[0]
		}
		return streamBatchMsg(batch)
	}
}

func isCoalescableDelta(it streamItem) bool {
	if it.event == nil || it.prompt != nil || it.done != nil {
		return false
	}
	return it.event.Kind == runner.EventTextDelta || it.event.Kind == runner.EventThinkingDelta
}

func canCoalesceDelta(a, b streamItem) bool {
	if a.turnID != b.turnID || !isCoalescableDelta(a) || !isCoalescableDelta(b) {
		return false
	}
	return a.event.Kind == b.event.Kind && a.event.BlockID == b.event.BlockID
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

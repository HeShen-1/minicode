package ui

import (
	"context"
	"fmt"
	"io"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

// Config 配置 Bubble Tea v2 主屏流式 TUI 宿主。
// Input 与 Output 显式注入，避免 internal/ui 直接读写 os.Stdin/os.Stdout。
type Config struct {
	Runner        runner.Runner
	SessionID     string
	ModelName     string
	Mode          permission.Mode
	Gate          *permission.Gate
	GateID        string
	WorkDir       string
	Lang          i18n.Lang
	Input         io.Reader
	Output        io.Writer
	InitialWidth  int
	InitialHeight int
	InitialPrompt string
	IsDark        bool
	QueryTheme    bool // true 时启动后向终端查询明暗背景色
	ColorProfile  *colorprofile.Profile
	OnClear       func()
}

// Run 启动主屏流式 TUI（严禁启用 AltScreen），阻塞直到用户退出或 ctx 取消。
func Run(ctx context.Context, cfg Config) error {
	if cfg.Runner == nil {
		return fmt.Errorf("ui: Runner is required")
	}
	if cfg.Lang == "" {
		cfg.Lang = i18n.LangEN
	}
	if cfg.Mode == "" {
		cfg.Mode = permission.ModeDefault
	}

	progDone := make(chan struct{})
	defer close(progDone)

	m := NewModel(cfg, progDone)
	opts := []tea.ProgramOption{
		tea.WithContext(ctx),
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

func waitStreamCmd(turnID int64, ch <-chan streamItem) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		item, ok := <-ch
		if !ok {
			return streamClosedMsg{turnID: turnID}
		}
		return item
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

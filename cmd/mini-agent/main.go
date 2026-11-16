// mini-agent 入口:cobra REPL + eval 子命令。
// Ctrl-C 语义照 Python 版:等输入时按下 = 退出;agent 干活时按下 = 中断本轮,历史保留。
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HeShen-1/mini-agent/internal/agent"
	"github.com/HeShen-1/mini-agent/internal/config"
	"github.com/HeShen-1/mini-agent/internal/eval"
	"github.com/HeShen-1/mini-agent/internal/history"
	"github.com/HeShen-1/mini-agent/internal/llm"
	"github.com/HeShen-1/mini-agent/internal/permission"
	"github.com/HeShen-1/mini-agent/internal/sessions"
	"github.com/HeShen-1/mini-agent/internal/task"
	"github.com/HeShen-1/mini-agent/internal/tools"
)

func main() {
	root := &cobra.Command{
		Use:   "mini-agent",
		Short: "个人 CLI code agent(单用户,GLM 中转)",
		RunE: func(cmd *cobra.Command, args []string) error {
			modeFlag, _ := cmd.Flags().GetString("mode")
			mode, err := permission.ParseMode(modeFlag)
			if err != nil {
				return err
			}
			resumeID, _ := cmd.Flags().GetString("resume")
			return repl(mode, resumeID)
		},
	}
	root.Flags().String("mode", "default", "权限档位: default|work|plan|yolo")
	root.Flags().StringP("resume", "r", "", "恢复历史会话(id 见 mini-agent sessions,可用唯一前缀)")
	root.AddCommand(&cobra.Command{
		Use:   "eval",
		Short: "跑 10 任务评测集(改完 prompt/代码后回归)",
		RunE: func(*cobra.Command, []string) error {
			return eval.Run(os.Stdout)
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "sessions",
		Short: "列出本项目的历史会话(新 → 旧;id 列喂给 --resume)",
		RunE: func(*cobra.Command, []string) error {
			return listSessions(os.Stdout)
		},
	})
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

// listSessions 会话列表:sessions 子命令的输出。一行 = 时间 + id + 首问摘要,
// 时间与摘要取自文件内 session_meta / 首条 user 消息(真值),不信任文件名。
func listSessions(out io.Writer) error {
	rows, err := sessions.List(sessions.Dir(), config.BaseDir())
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "本项目还没有历史会话(正常聊一场就有了)。")
		return nil
	}
	for _, r := range rows {
		ts := r.StartedAt.Format("2006-01-02 15:04:05")
		if r.StartedAt.IsZero() {
			ts = "-"
		}
		fmt.Fprintf(out, "%s  %s  %s\n", ts, r.ID, r.Summary)
	}
	return nil
}

// repl 与 eval 走同一条配置路径:LoadSecretEnv(兜底 env)→ config.Load(选 provider)
// → llm.NewProvider(protocol 决定适配器)。密钥只在环境变量里,不落盘。
func repl(mode permission.Mode, resumeID string) error {
	config.LoadSecretEnv() // 必须在 Load 之前(secret.env 兜底终端缺的 env)
	base := config.BaseDir()
	sel, err := config.Load()
	if err != nil {
		return fmt.Errorf("provider 配置: %w", err)
	}
	model, err := llm.NewProvider(sel.Protocol, sel.Model, sel.BaseURL, sel.APIKeyEnv)
	if err != nil {
		return fmt.Errorf("provider 构造: %w", err)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	lines := make(chan string)
	go func() { // 独立 goroutine 读行,主循环才能同时 select 信号
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()

	// 权限门(#17):档位来自 --mode,规则来自 [permissions] 配置段,
	// 问询端读同一 stdin(REPL 与工具共享行源);命令 always-allow
	// 永久写项目配置,文件批准仅本会话。EOF = 拒绝,fail-safe。
	rules, err := config.LoadPermissions()
	if err != nil {
		return fmt.Errorf("permissions 配置: %w", err)
	}
	ask := func(_ permission.Request, _ string) (bool, bool) {
		l, ok := <-lines
		if !ok {
			return false, false
		}
		switch strings.ToLower(strings.TrimSpace(l)) {
		case "y":
			return true, false // 一次
		case "a":
			return true, true // 总是:命令规则永久落项目配置,文件批准仅本会话
		default:
			return false, false
		}
	}
	gate := permission.NewGate(mode, rules, ask, config.AppendAllowCommands)
	// toolset 工厂(#22):主 registry 与子代理共用同一工厂——往工厂里加工具,
	// 主会话与 task 子代理两端同享(子代理侧 task 已剔除,禁止嵌套 spawn)。
	toolset := func(gate *permission.Gate) []tools.Tool {
		return []tools.Tool{
			tools.NewReadFile(base, gate),
			tools.NewWriteFile(base, gate),
			tools.NewRunCommand(base, gate),
		}
	}
	// 会话事件流(#16):首问落盘,一会话一 JSONL,append-only。
	// 每个事件都 fsync,进程崩溃不丢已写入历史;落盘失败只停用记录,不影响会话。
	// 提前建 recorder:task 子代理的血缘(parent_session_id)取自父会话文件。
	rec := sessions.New(sessions.Dir())
	defer rec.Close()
	parentTools := append(toolset(gate), task.NewTool(task.Deps{
		Base:          base,
		Mode:          mode,
		Rules:         rules,
		Ask:           ask,
		Persist:       config.AppendAllowCommands,
		Toolset:       toolset,
		MainModel:     model,
		MainModelName: sel.Model,
		SessionsRoot:  sessions.Dir(),
		ParentID:      func() string { return task.SessionID(rec.Path()) },
		Out:           os.Stdout,
	}))
	reg := tools.NewRegistry(parentTools...)
	meta := sessions.CollectMeta()
	meta.Model = sel.Model // #15 之后实际用的模型来自 provider 配置,元信息必须同源
	ag := &agent.Agent{
		Model:  model,
		System: config.SystemPromptFor(config.Profile(), mode),
		Tools:  reg,
		Out:    os.Stdout,
		Events: rec,                   // agent loop 的 turn/message 事件走同一记录器
		Opts:   config.GenerateOpts(), // #18:默认 nil = GLM thinking 关;MINI_AGENT_THINKING=1 显式开
	}
	fmt.Printf("mini-agent 已启动 (provider=%s, model=%s, profile=%s, mode=%s, 目录=%s)。输入问题,Ctrl-C 或 exit 退出。\n",
		sel.Name, sel.Model, config.Profile(), mode, base)

	messages := []llm.Message{} // 跨轮历史:模型唯一的记忆
	if resumeID != "" {
		// --resume(#19):只重建对话,不重跑工具副作用。重放历史经过
		// sessions.Resume:悬空的 tool_call 已裁掉,末尾挂了过时提示。
		msgs, err := sessions.Resume(sessions.Dir(), base, resumeID)
		if err != nil {
			return fmt.Errorf("恢复会话: %w", err)
		}
		messages = msgs
		fmt.Printf("已恢复会话 %s:重建 %d 条历史消息;上一会话的工具副作用未重跑。\n", resumeID, len(msgs)-1)
	}
	for {
		fmt.Print("\n你> ")
		var line string
		select {
		case l, ok := <-lines:
			if !ok {
				fmt.Println("\n再见!")
				return nil
			}
			line = l
		case <-sig:
			fmt.Println("\n(已中断退出)")
			return nil
		}
		q := strings.TrimSpace(line)
		if q == "" {
			continue
		}
		if q == "exit" || q == "quit" {
			return nil
		}
		rec.Open(meta, q) // 首问定文件名并写 session_meta;后续调用是 no-op
		userMsg := llm.Message{
			Role:   "user",
			Blocks: []llm.Block{{Type: llm.BlockText, Text: q}},
		}
		messages = append(messages, userMsg)
		rec.Message(userMsg) // IR 消息原样内嵌进事件行

		// 对话边界压缩:动手前先瘦身(切点安全,见 history.MaybeCompact)
		history.MaybeCompact(context.Background(), model, &messages, os.Stdout, rec)

		runCtx, cancel := context.WithCancel(context.Background())
		done := make(chan agent.RunResult, 1)
		go func() { done <- ag.Run(runCtx, &messages) }()
		select {
		case res := <-done:
			cancel()
			fmt.Printf("agent> %s\n", res.Answer)
		case <-sig: // 干活时按 Ctrl-C:取消本轮,等收尾,对话继续
			cancel()
			<-done
			fmt.Println("\n(本轮已中断,可继续提问)")
		}
	}
}

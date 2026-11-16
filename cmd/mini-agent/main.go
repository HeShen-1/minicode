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
	"github.com/HeShen-1/mini-agent/internal/sessions"
	"github.com/HeShen-1/mini-agent/internal/tools"
)

func main() {
	root := &cobra.Command{
		Use:   "mini-agent",
		Short: "个人 CLI code agent(单用户,GLM 中转)",
		RunE: func(*cobra.Command, []string) error {
			return repl()
		},
	}
	root.AddCommand(&cobra.Command{
		Use:   "eval",
		Short: "跑 10 任务评测集(改完 prompt/代码后回归)",
		RunE: func(*cobra.Command, []string) error {
			return eval.Run(os.Stdout)
		},
	})
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

// streamPrinter 是 REPL 的打字机渲染口(#23):TextDelta 原文直通 stdout,
// 边到边出;thinking 一段只渲染一次暗色占位行,内容不展开(GLM 默认关,
// MINI_AGENT_THINKING=1 可见占位)。plain ANSI dim,样式化留给 #24(lipgloss)。
type streamPrinter struct {
	w         io.Writer
	wroteText bool // 本轮是否已流出正文(REPL 据此决定状态文案前是否补换行)
	inThink   bool // 当前思考段占位是否已渲染(每段一次,正文到来复位)
}

func (p *streamPrinter) TextDelta(s string) {
	p.wroteText = true
	p.inThink = false
	fmt.Fprint(p.w, s)
}

func (p *streamPrinter) ThinkingDelta(string) {
	if p.inThink {
		return
	}
	p.inThink = true
	fmt.Fprint(p.w, "\x1b[2m  (thinking…)\x1b[0m\n")
}

// repl 与 eval 走同一条配置路径:LoadSecretEnv(兜底 env)→ config.Load(选 provider)
// → llm.NewProvider(protocol 决定适配器)。密钥只在环境变量里,不落盘。
func repl() error {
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

	// 确认门读同一 stdin:REPL 与工具共享一个行源(Python 版同款行为)。
	// EOF(管道结束)= 拒绝,fail-safe。
	ask := func() bool {
		l, ok := <-lines
		if !ok {
			return false
		}
		return strings.EqualFold(strings.TrimSpace(l), "y")
	}

	reg := tools.NewRegistry(
		tools.NewReadFile(base),
		tools.NewWriteFile(base),
		tools.NewRunCommand(base, ask),
	)
	// 会话事件流(#16):首问落盘,一会话一 JSONL,append-only。
	// 每个事件都 fsync,进程崩溃不丢已写入历史;落盘失败只停用记录,不影响会话。
	rec := sessions.New(sessions.Dir())
	defer rec.Close()
	meta := sessions.CollectMeta()
	meta.Model = sel.Model // #15 之后实际用的模型来自 provider 配置,元信息必须同源
	ag := &agent.Agent{
		Model:  model,
		System: config.SystemPrompt(config.Profile()),
		Tools:  reg,
		Out:    os.Stdout,
		Events: rec,                   // agent loop 的 turn/message 事件走同一记录器
		Opts:   config.GenerateOpts(), // #18:默认 nil = GLM thinking 关;MINI_AGENT_THINKING=1 显式开
	}
	fmt.Printf("mini-agent 已启动 (provider=%s, model=%s, profile=%s, 目录=%s)。输入问题,Ctrl-C 或 exit 退出。\n",
		sel.Name, sel.Model, config.Profile(), base)

	messages := []llm.Message{} // 跨轮历史:模型唯一的记忆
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

		fmt.Print("agent> ") // 提示词先落,正文/进度随后流入(打字机)
		runCtx, cancel := context.WithCancel(context.Background())
		printer := &streamPrinter{w: os.Stdout}
		done := make(chan agent.RunResult, 1)
		go func() { done <- ag.RunStream(runCtx, &messages, printer) }()
		select {
		case res := <-done:
			cancel()
			if res.Streamed && !strings.HasSuffix(res.Answer, "\n") {
				fmt.Println() // 正文已流完,收尾换行
			}
			if !res.Streamed {
				if printer.wroteText {
					fmt.Println() // 流了一半被打断/失败,状态文案另起一行
				}
				fmt.Println(res.Answer)
			}
		case <-sig: // 干活时按 Ctrl-C:取消本轮,等收尾,对话继续
			cancel()
			<-done
			fmt.Println("\n(本轮已中断,可继续提问)")
		}
	}
}

// mini-agent 入口:cobra REPL。Ctrl-C 语义照 Python 版:
// 等输入时按下 = 退出;agent 干活时按下 = 中断本轮,历史保留。
package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HeShen-1/mini-agent/internal/agent"
	"github.com/HeShen-1/mini-agent/internal/config"
	"github.com/HeShen-1/mini-agent/internal/llm"
	"github.com/HeShen-1/mini-agent/internal/tools"
)

func main() {
	root := &cobra.Command{
		Use:   "mini-agent",
		Short: "个人 CLI code agent(单用户,GLM 中转)",
		RunE: func(*cobra.Command, []string) error {
			repl()
			return nil
		},
	}
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func repl() {
	config.LoadSecretEnv() // 必须在构造 client 之前(secret.env 兜底)
	base := config.BaseDir()
	ag := &agent.Agent{
		Model:  llm.NewAnthropic(config.Model()),
		System: config.SystemPrompt(config.Profile()),
		Tools:  tools.NewRegistry(tools.NewReadFile(base)),
		Out:    os.Stdout,
	}
	fmt.Printf("mini-agent 已启动 (model=%s, profile=%s, 目录=%s)。输入问题,Ctrl-C 或 exit 退出。\n",
		config.Model(), config.Profile(), base)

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

	messages := []llm.Message{} // 跨轮历史:模型唯一的记忆
	for {
		fmt.Print("\n你> ")
		var line string
		select {
		case l, ok := <-lines:
			if !ok {
				fmt.Println("\n再见!")
				return
			}
			line = l
		case <-sig:
			fmt.Println("\n(已中断退出)")
			return
		}
		q := strings.TrimSpace(line)
		if q == "" {
			continue
		}
		if q == "exit" || q == "quit" {
			return
		}
		messages = append(messages, llm.Message{
			Role:   "user",
			Blocks: []llm.Block{{Type: llm.BlockText, Text: q}},
		})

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

package tools

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/HeShen-1/mini-agent/internal/history"
)

// AskFunc 是确认门的读取端:打印提示后调用,返回是否放行。
// REPL 里接到读行通道;评测里恒 false(非交互 = 拒绝,同 Python 的 EOF 语义)。
type AskFunc func() bool

// NewRunCommand 构造 run_command 工具,human-in-the-loop 确认门。
// shell 的能力没法像路径那样圈死(cd /、curl 都出得去),所以门是
// 人工确认:每条命令人按 y 才执行(stage-1 笔记:能力不可枚举 → 时间点放行)。
// 注意:"用户拒绝"是普通结果而非错误——它是模型的输入,不是死刑。
func NewRunCommand(base string, ask AskFunc) Tool {
	base, _ = filepath.Abs(base)
	return Tool{
		Name:        "run_command",
		Description: "在工作目录内执行一条 shell 命令。每条命令都需要用户按 y 确认。",
		Properties: map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "要执行的命令",
			},
		},
		Required: []string{"command"},
		Run: func(ctx context.Context, input map[string]any) (string, bool) {
			command, _ := input["command"].(string)
			if command == "" {
				return "错误: 缺少 command 参数", true
			}
			fmt.Printf("  [确认] 要执行: %s\n         允许吗? [y/N] ", command)
			if !ask() {
				return "用户拒绝执行该命令。", false
			}
			runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			cmd := exec.CommandContext(runCtx, "sh", "-c", command)
			cmd.Dir = base
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			if runCtx.Err() == context.DeadlineExceeded {
				return "错误: 命令超过 60 秒未完成,已终止。", true
			}
			if err != nil {
				if _, ok := err.(*exec.ExitError); !ok {
					return fmt.Sprintf("错误: 命令无法启动: %v", err), true
				}
			}
			out := stdout.String()
			if s := stderr.String(); s != "" {
				out += "\n[stderr]\n" + s
			}
			return history.Truncate(fmt.Sprintf("[exit %d]\n%s", cmd.ProcessState.ExitCode(), strings.TrimRight(out, "\n"))), false
		},
	}
}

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
	"github.com/HeShen-1/mini-agent/internal/permission"
)

// NewRunCommand 构造 run_command 工具:权限门升级版确认门(#17)。
// shell 的能力没法像路径那样圈死(cd /、curl 都出得去),所以判定全交
// permission.Decide 纯函数流水线:deny 规则 > 黑名单 > 档位逻辑;
// Ask 才问人,人可选"总是允许"(命令规则永久落项目配置)。
// "用户拒绝"仍是普通结果而非错误——它是模型的输入,不是死刑。
func NewRunCommand(base string, gate *permission.Gate) Tool {
	base, _ = filepath.Abs(base)
	return Tool{
		Name:        "run_command",
		Description: "在工作目录内执行一条 shell 命令。",
		Action:      permission.ActionExecute,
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
			req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: command}
			d, reason := gate.Check(req)
			switch d {
			case permission.Deny:
				return fmt.Sprintf("错误: 权限拒绝: %s(如需执行,请让用户调整 --mode 档位或 .mini-agent.toml [permissions] 规则)", reason), true
			case permission.Ask:
				fmt.Printf("  [确认] 要执行: %s\n         原因: %s\n         允许吗? [y=一次/a=总是允许/N=拒绝] ", command, reason)
				if !gate.Prompt(req, reason) {
					return "用户拒绝执行该命令。", false
				}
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

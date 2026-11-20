// agent.go — [agent] 段配置(agent loop 行为口)。config.go 早已超 800 行,
// 新配置优先进 internal/config/ 新文件(AGENTS.md 模块规模条款)。
package config

import (
	"fmt"
	"strings"
)

// agentSpec 是 [agent] 段的解码目标。键用指针以区分「缺省」与「显式 0」。
type agentSpec struct {
	CommandTimeoutMS *int     `toml:"command_timeout_ms"`       // #48:run_command 超时毫秒;缺省 60000,下限 5000
	TodoTool         *bool    `toml:"todo_tool"`                // #47:todo 工具开关;缺省 true
	InteractiveExtra []string `toml:"interactive_extra_commands"` // 评审 #17:追加的交互命令黑名单;内置表不可移除
}

const (
	// DefaultCommandTimeoutMS 命令默认超时(#48):与历史硬编码 60s 同口径。
	DefaultCommandTimeoutMS = 60000
	// MinCommandTimeoutMS 超时下限(#48):低于 5s,「超时前 5s 提示 + 转后台」失去意义。
	MinCommandTimeoutMS = 5000
)

// LoadAgent 解析 [agent] 段(#48):无 toml/无段 → 默认超时;非法值点名报错,
// 绝不静默吞(配置即产品)。
func LoadAgent() (AgentSpec, error) {
	fc, err := loadFile()
	if err != nil {
		return AgentSpec{}, err
	}
	timeout := DefaultCommandTimeoutMS
	if fc.Agent.CommandTimeoutMS != nil {
		v := *fc.Agent.CommandTimeoutMS
		if v < MinCommandTimeoutMS {
			return AgentSpec{}, fmt.Errorf("agent.command_timeout_ms 不能小于 %d( got %d)", MinCommandTimeoutMS, v)
		}
		timeout = v
	}
	todoTool := true
	if fc.Agent.TodoTool != nil {
		todoTool = *fc.Agent.TodoTool
	}
	var extra []string
	for _, name := range fc.Agent.InteractiveExtra {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if strings.ContainsAny(name, " \t") {
			return AgentSpec{}, fmt.Errorf("agent.interactive_extra_commands 的每一项必须是单个命令名( got %q)", name)
		}
		extra = append(extra, name)
	}
	return AgentSpec{CommandTimeoutMS: timeout, TodoTool: todoTool, InteractiveExtra: extra}, nil
}

// AgentSpec 是 LoadAgent 的导出形态(缺省已解析)。
type AgentSpec struct {
	CommandTimeoutMS int
	TodoTool         bool
	InteractiveExtra []string
}

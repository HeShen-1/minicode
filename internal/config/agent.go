// agent.go — [agent] 段配置(agent loop 行为口)。config.go 早已超 800 行,
// 新配置优先进 internal/config/ 新文件(AGENTS.md 模块规模条款)。
package config

import (
	"fmt"
	"strings"
)

// agentSpec 是 [agent] 段的解码目标。键用指针以区分「缺省」与「显式 0」。
type agentSpec struct {
	CommandTimeoutMS    *int     `toml:"command_timeout_ms"`         // #48:run_command 超时毫秒;缺省 60000,下限 5000
	TodoTool            *bool    `toml:"todo_tool"`                  // #47:todo 工具开关;缺省 true
	InteractiveExtra    []string `toml:"interactive_extra_commands"` // 评审 #17:追加的交互命令黑名单;内置表不可移除
	InstructionsBudget  *int     `toml:"instructions_budget"`        // #54:项目指令注入预算;缺省 8000,下限 100
	ProjectInstructions *bool    `toml:"project_instructions"`       // #54:项目指令注入总开关;缺省 true
	CustomCommands      *bool    `toml:"custom_commands"`            // #55:项目自定义斜杠命令开关;缺省 true
	MaxTurns            *int     `toml:"max_turns"`                  // 每问轮数上限;缺省 0 = 不限轮,负值点名报错
	APIRetries          *int     `toml:"api_retries"`                // #63:模型调用瞬时错误的重试次数;缺省 10,0 = 不重试
	ToolOutputMaxLines  *int     `toml:"tool_output_max_lines"`      // 单个工具输出保留行数上限;缺省 50,下限 20
	ToolOutputMaxChars  *int     `toml:"tool_output_max_chars"`      // 单个工具输出保留字符上限;缺省 4000,下限 1000
	BackgroundNotify    *bool    `toml:"background_notify"`          // 后台任务完成即注入回合唤醒 agent;缺省 true
	LoopDetection       *bool    `toml:"loop_detection"`             // #61:重复工具调用检测开关;缺省 true
	TurnCompaction      *bool    `toml:"turn_compaction"`            // #62:轮边界压缩开关;缺省 true
	ParallelTools       *bool    `toml:"parallel_tools"`             // 读写分离并发执行只读工具批次;缺省 true
	PromptCache         *bool    `toml:"prompt_cache"`               // Anthropic 协议 prompt caching 断点;缺省 true
	MaxTokens           *int     `toml:"max_tokens"`                 // 单次生成输出上限;缺省 0 = 协议默认(8192),非零下限 256
	SteerQueue          *bool    `toml:"steer_queue"`                // 忙时入队文本在轮边界直接纠偏当前运行中的 agent;缺省 false
}

const (
	// DefaultCommandTimeoutMS 命令默认超时(#48):与历史硬编码 60s 同口径。
	DefaultCommandTimeoutMS = 60000
	// MinCommandTimeoutMS 超时下限(#48):低于 5s,「超时前 5s 提示 + 转后台」失去意义。
	MinCommandTimeoutMS = 5000
	// DefaultInstructionsBudget 项目指令默认预算(#54):8000 字符够 AGENTS.md 长文,
	// 又不至于把整份仓库文档塞进每问的 system prompt。
	DefaultInstructionsBudget = 8000
	// MinInstructionsBudget 指令预算下限(#54):100 字符以下注入没有意义。
	MinInstructionsBudget = 100
	// DefaultAPIRetries 模型调用瞬时错误的默认重试次数(#63):与 Claude Code /
	// OpenCode 的默认对齐;和 llm.DefaultRetries 同值(llm 的测试钉住)。
	DefaultAPIRetries = 10
	// MinAgentMaxTokens 显式配置 [agent].max_tokens 时的下限(太小连单次工具调用 JSON 都吐不完)。
	MinAgentMaxTokens = 256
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
	budget := DefaultInstructionsBudget
	if fc.Agent.InstructionsBudget != nil {
		v := *fc.Agent.InstructionsBudget
		if v < MinInstructionsBudget {
			return AgentSpec{}, fmt.Errorf("agent.instructions_budget 不能小于 %d( got %d)", MinInstructionsBudget, v)
		}
		budget = v
	}
	projectInstructions := true
	if fc.Agent.ProjectInstructions != nil {
		projectInstructions = *fc.Agent.ProjectInstructions
	}
	customCommands := true
	if fc.Agent.CustomCommands != nil {
		customCommands = *fc.Agent.CustomCommands
	}
	// 轮数上限缺省不限:Claude Code / OpenCode / pi 的主循环默认都不限轮,靠用户打断
	// 与压缩兜底,上限只做可选护栏(调研与决策:docs/agent-loop-limits-research.md)。
	maxTurns := 0
	if fc.Agent.MaxTurns != nil {
		v := *fc.Agent.MaxTurns
		if v < 0 {
			return AgentSpec{}, fmt.Errorf("agent.max_turns 不能为负( got %d)", v)
		}
		maxTurns = v
	}
	apiRetries := DefaultAPIRetries
	if fc.Agent.APIRetries != nil {
		v := *fc.Agent.APIRetries
		if v < 0 {
			return AgentSpec{}, fmt.Errorf("agent.api_retries 不能为负( got %d)", v)
		}
		apiRetries = v
	}
	outLines, outChars, err := decodeToolOutput(fc.Agent.ToolOutputMaxLines, fc.Agent.ToolOutputMaxChars)
	if err != nil {
		return AgentSpec{}, err
	}
	backgroundNotify := true
	if fc.Agent.BackgroundNotify != nil {
		backgroundNotify = *fc.Agent.BackgroundNotify
	}
	loopDetection := true
	if fc.Agent.LoopDetection != nil {
		loopDetection = *fc.Agent.LoopDetection
	}
	turnCompaction := true
	if fc.Agent.TurnCompaction != nil {
		turnCompaction = *fc.Agent.TurnCompaction
	}
	parallelTools := true
	if fc.Agent.ParallelTools != nil {
		parallelTools = *fc.Agent.ParallelTools
	}
	promptCache := true
	if fc.Agent.PromptCache != nil {
		promptCache = *fc.Agent.PromptCache
	}
	maxTokens := 0
	if fc.Agent.MaxTokens != nil {
		v := *fc.Agent.MaxTokens
		if v < 0 || (v > 0 && v < MinAgentMaxTokens) {
			return AgentSpec{}, fmt.Errorf("agent.max_tokens 只能是 0 或 >= %d( got %d)", MinAgentMaxTokens, v)
		}
		maxTokens = v
	}
	steerQueue := false
	if fc.Agent.SteerQueue != nil {
		steerQueue = *fc.Agent.SteerQueue
	}
	return AgentSpec{CommandTimeoutMS: timeout, TodoTool: todoTool, InteractiveExtra: extra,
		InstructionsBudget: budget, ProjectInstructions: projectInstructions, CustomCommands: customCommands,
		MaxTurns: maxTurns, APIRetries: apiRetries, BackgroundNotify: backgroundNotify, LoopDetection: loopDetection,
		TurnCompaction: turnCompaction, ParallelTools: parallelTools, PromptCache: promptCache,
		MaxTokens: maxTokens, SteerQueue: steerQueue,
		ToolOutputMaxLines: outLines, ToolOutputMaxChars: outChars}, nil
}

// AgentSpec 是 LoadAgent 的导出形态(缺省已解析)。
type AgentSpec struct {
	CommandTimeoutMS    int
	TodoTool            bool
	InteractiveExtra    []string
	InstructionsBudget  int
	ProjectInstructions bool
	CustomCommands      bool
	MaxTurns            int  // 每问轮数上限;0 = 不限轮,正数 = 到顶后最后一个模型轮收尾
	APIRetries          int  // 模型调用瞬时错误的重试次数;0 = 不重试
	ToolOutputMaxLines  int  // 单个工具输出保留行数上限(history.Truncate)
	ToolOutputMaxChars  int  // 单个工具输出保留字符上限(history.Truncate)
	BackgroundNotify    bool // 后台任务完成即注入一条回合唤醒 agent
	LoopDetection       bool // 重复工具调用检测(#61):窗口内同签名重复达阈值即停止
	TurnCompaction      bool // 轮边界压缩(#62):loop 每轮开头按阈值瘦身历史
	ParallelTools       bool // 读写分离并发执行只读/并发安全工具批次
	PromptCache         bool // Anthropic 协议 prompt caching 断点开关
	MaxTokens           int  // 单次生成输出上限;0 = 协议默认
	SteerQueue          bool // 忙时入队文本在轮边界直接纠偏当前运行中的 agent
}

// instructions.go — 项目指令自动注入(#54):把项目根的 AGENTS.md / CLAUDE.md /
// MINICODE.md 追加进 system prompt,让 minicode 和 CC/Codex/OpenCode 一样
// 「开局就懂项目」,而不是靠提示词让模型自己去读(那是玩具感的最大来源)。
//
// 安全:注入内容会进模型上下文与缓存,别把密钥写进这些文件(README 明示)。
// 子代理不注入(#22:prompt 即全部背景),只有主会话的 SystemPromptFor 消费这里。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// instructionFiles 发现顺序(#54 验收):第一个命中的即注入,无命中不报错。
var instructionFiles = []string{"AGENTS.md", "CLAUDE.md", "MINICODE.md"}

// LoadInstructions 读项目指令。
// 返回 (正文, 来源文件名, 是否截断, 错误):
//   - 无文件 / 开关关闭 / 空文件 → ("", "", false, nil),调用方不注入、不报错
//   - 超预算 → 保头截断并附「已截断」标注行
//
// 每问重建 system prompt 时重调本函数(与档位热切同节奏):文件改了下一问即生效。
func LoadInstructions(base string) (text, source string, truncated bool, err error) {
	spec, err := LoadAgent()
	if err != nil {
		return "", "", false, err
	}
	return LoadInstructionsWithSpec(base, spec)
}

// LoadInstructionsWithSpec 显式提供项目配置,供隔离工作目录的评测复用同一条注入路径。
func LoadInstructionsWithSpec(base string, spec AgentSpec) (text, source string, truncated bool, err error) {
	return loadInstructions(spec, func(name string) ([]byte, error) {
		return os.ReadFile(filepath.Join(base, name))
	})
}

func loadInstructions(spec AgentSpec, read func(string) ([]byte, error)) (text, source string, truncated bool, err error) {
	if !spec.ProjectInstructions {
		return "", "", false, nil
	}
	if spec.InstructionsBudget < MinInstructionsBudget {
		return "", "", false, fmt.Errorf("agent.instructions_budget 不能小于 %d( got %d)", MinInstructionsBudget, spec.InstructionsBudget)
	}
	for _, name := range instructionFiles {
		data, readErr := read(name)
		if os.IsNotExist(readErr) {
			continue
		}
		if readErr != nil {
			return "", "", false, fmt.Errorf("读取 %s: %w", name, readErr)
		}
		source = name
		text = strings.TrimSpace(string(data))
		break
	}
	if source == "" || text == "" {
		return "", "", false, nil
	}
	// 字符(含中文)口径:按 rune 截,不按字节切坏 UTF-8。
	chars := []rune(text)
	if len(chars) > spec.InstructionsBudget {
		kept := string(chars[:spec.InstructionsBudget])
		return kept + fmt.Sprintf("\n\n> 已截断:项目指令超过 %d 字符预算(来源: %s),仅保留前 %d 字符;完整内容请读取 %s。",
			spec.InstructionsBudget, source, spec.InstructionsBudget, source), source, true, nil
	}
	return text, source, false, nil
}

// AppendProjectInstructions 把项目指令段追加到 system prompt 尾部(#54 注入位置)。
// 错误被吞掉是有意的:提示词重建绝不因为指令文件读失败而中断会话;
// 非法配置在启动的 LoadAgent 处已点名报错,这里只负责拼接。
func AppendProjectInstructions(prompt, base string) string {
	text, source, truncated, err := LoadInstructions(base)
	return appendInstructions(prompt, text, source, truncated, err)
}

// AppendProjectInstructionsWithSpec 与正常路径共用拼接逻辑,避免隔离评测读取宿主配置。
func AppendProjectInstructionsWithSpec(prompt, base string, spec AgentSpec) string {
	text, source, truncated, err := LoadInstructionsWithSpec(base, spec)
	return appendInstructions(prompt, text, source, truncated, err)
}

func appendInstructions(prompt, text, source string, truncated bool, err error) string {
	if err != nil || text == "" {
		return prompt
	}
	head := "## 项目指令(来源: " + source + ")"
	if truncated {
		head += " · 已截断"
	}
	return prompt + "\n\n" + head + "\n\n" + text
}

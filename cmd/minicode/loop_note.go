// loop_note.go — 重复工具调用检测的 REPL 侧提示行(#61)。repl.go 已超 600 行,新逻辑按 AGENTS.md
// 模块规模条款进新文件;出口与 turnLimitNote(statusline.go)同一处——答复
// 下方由 harness 点名,不指望模型自述。
package main

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/agent"
)

// loopDetectedNote 触发 [agent].loop_detection 后落在答复下方的一行。
// 窗口/阈值与 agent 包常量同步;文案面向用户:发生了什么、为什么停、怎么办。
func loopDetectedNote() string {
	return fmt.Sprintf("(检测到重复的工具调用:最近 %d 轮里同一调用重复 %d 次,已停止本轮,可换个说法继续提问)",
		agent.LoopWindow, agent.LoopThreshold)
}

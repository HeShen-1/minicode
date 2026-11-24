// loop_note.go — agent loop 兜底机制的 REPL 侧胶水:提示行(#61 重复工具调用
// 检测、#62 轮边界压缩)与压缩器装配。repl.go 已超 600 行,新逻辑按 AGENTS.md
// 模块规模条款进新文件;出口与 turnLimitNote(statusline.go)同一处——答复
// 下方由 harness 点名,不指望模型自述。
package main

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/sessions"
)

// loopDetectedNote 触发 [agent].loop_detection 后落在答复下方的一行。
// 窗口/阈值与 agent 包常量同步;文案面向用户:发生了什么、为什么停、怎么办。
func loopDetectedNote() string {
	return fmt.Sprintf("(检测到重复的工具调用:最近 %d 轮里同一调用重复 %d 次,已停止本轮,可换个说法继续提问)",
		agent.LoopWindow, agent.LoopThreshold)
}

// turnCompactedNote 一问之内发生过轮边界压缩(#62)时落在答复下方的一行。
// 保留回合数引用 history 常量,文案与实际行为不漂移。
func turnCompactedNote() string {
	return fmt.Sprintf("(本轮中途历史已压缩为摘要,保留了最近 %d 回合的完整工具调用,可继续提问)", history.TurnKeepPairs)
}

// turnCompactorFor 按配置装配轮边界压缩器;关闭或无记录器 → nil(loop 不压缩)。
func turnCompactorFor(enabled bool, rec *sessions.Recorder) agent.TurnCompactor {
	if !enabled {
		return nil
	}
	return history.NewTurnCompactor(rec)
}

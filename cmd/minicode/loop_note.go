// loop_note.go — agent loop 兜底机制的 REPL 侧胶水:提示行(#61 重复工具调用
// 检测、#62 轮边界压缩)与压缩器装配。repl.go 已超 600 行,新逻辑按 AGENTS.md
// 模块规模条款进新文件;出口与 turnLimitNote(statusline.go)同一处——答复
// 下方由 harness 点名,不指望模型自述。
package main

import (
	"fmt"
	"maps"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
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

// truncatedNote 自动续写耗尽后仍因单次输出上限截断时落在答复下方的一行。
func truncatedNote() string {
	return "(模型输出因达到单次生成上限被截断,可输入「继续」接着生成)"
}

// turnCompactorFor 按配置装配轮边界压缩器;关闭 → nil(loop 不压缩)。
func turnCompactorFor(enabled bool, rec *sessions.Recorder, ctxWindow int) agent.TurnCompactor {
	if !enabled {
		return nil
	}
	return history.NewTurnCompactor(rec).WithContextWindow(ctxWindow)
}

// mergeAgentOpts 把 [agent] 段的协议级参数(prompt_cache / max_tokens)合入
// Generate 逃生舱参数,保证 /effort 热切不会冲掉这两项配置。
func mergeAgentOpts(base map[string]any, cfg config.AgentSpec) map[string]any {
	var out map[string]any
	if len(base) > 0 {
		out = maps.Clone(base)
	}
	if !cfg.PromptCache {
		if out == nil {
			out = make(map[string]any)
		}
		out["prompt_cache"] = false
	}
	if cfg.MaxTokens > 0 {
		if out == nil {
			out = make(map[string]any)
		}
		out["max_tokens"] = cfg.MaxTokens
	}
	return out
}

// queueSteeringSource 把 REPL 忙时队列包装成轮边界纠偏源([agent].steer_queue=true 时启用)。
type queueSteeringSource struct {
	src *lineSource
}

func (q queueSteeringSource) DrainSteering() []string {
	if q.src == nil {
		return nil
	}
	var out []string
	for {
		text, ok := q.src.DrainQueue()
		if !ok {
			break
		}
		q.src.EchoQueued(text)
		out = append(out, text)
	}
	return out
}

// steeringSourceFor 按配置决定是否启用轮边界队列纠偏;非 TTY 恒关闭。
func steeringSourceFor(enabled bool, src *lineSource) agent.SteeringSource {
	if !enabled || src == nil || !src.IsTTY() {
		return nil
	}
	return queueSteeringSource{src: src}
}

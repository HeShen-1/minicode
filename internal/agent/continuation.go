// continuation.go — 输出截断自动续写、预算压缩调度与超窗自救辅助。
// 从 agent.go 拆出,保持主循环本体精炼且 (*Agent).Run 稳居第 85 行锚点之内。
package agent

import (
	"context"
	"strings"

	"github.com/HeShen-1/minicode/internal/llm"
)

const (
	// maxOutputContinuations 单问因 max_tokens / length 截断时自动续写的最大次数。
	maxOutputContinuations = 2
	// maxOverflowRecoveries 单问遇到 400 context overflow 时紧急压缩自救的最大次数。
	maxOverflowRecoveries = 2
	// continuationPrompt 截断续写提示:让模型紧接上文补全,不重复已输出内容。
	continuationPrompt = "你的上一次输出因达到单次生成上限被截断，请紧接上文继续完成剩余内容，不要重复已经输出的部分。"
)

// compactTurn 调用注入的轮边界压缩器:优先走带真实 token 用量与强制标志的扩展口,
// 旧实现(只满足基础 TurnCompactor)在非强制路径照常回落。
func (a *Agent) compactTurn(ctx context.Context, messages *[]llm.Message, system string, infos []llm.ToolInfo, lastInputTokens int, force bool) bool {
	if a.TurnCompactor == nil {
		return false
	}
	if rc, ok := a.TurnCompactor.(RequestCompactor); ok {
		return rc.CompactBeforeRequest(ctx, a.Model, messages, a.Out, system, infos, lastInputTokens, force)
	}
	if bc, ok := a.TurnCompactor.(BudgetTurnCompactor); ok {
		return bc.CompactAtTurnStartWithUsage(ctx, a.Model, messages, a.Out, lastInputTokens, force)
	}
	if force {
		return false
	}
	return a.TurnCompactor.CompactAtTurnStart(ctx, a.Model, messages, a.Out)
}

// formatSteeringBlocks 把轮边界收集到的用户纠偏文本整理为追加到当前 user 消息末尾的块。
func formatSteeringBlocks(items []string) []llm.Block {
	var blocks []llm.Block
	for _, s := range items {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		blocks = append(blocks, llm.Block{
			Type: llm.BlockText,
			Text: "[用户中途补充指令]\n" + s,
		})
	}
	return blocks
}

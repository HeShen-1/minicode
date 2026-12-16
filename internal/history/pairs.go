package history

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/llm"
)

// ValidateToolPairs 校验回放和压缩共用的 IR 契约：同一 assistant 消息的
// 全部调用由紧随的 user 消息一次回齐，允许附图、纠偏文本和结果乱序。
func ValidateToolPairs(msgs []llm.Message) error {
	var pending map[string]bool
	for i, m := range msgs {
		expecting := len(pending) > 0
		for _, b := range m.Blocks {
			switch b.Type {
			case llm.BlockToolCall:
				if expecting || m.Role != "assistant" || b.ID == "" || pending[b.ID] {
					return fmt.Errorf("message %d: invalid tool_call %q", i, b.ID)
				}
				if pending == nil {
					pending = make(map[string]bool)
				}
				pending[b.ID] = true
			case llm.BlockToolResult:
				if m.Role != "user" || !pending[b.ID] {
					return fmt.Errorf("message %d: unmatched tool_result %q", i, b.ID)
				}
				delete(pending, b.ID)
			}
		}
		if expecting && len(pending) > 0 {
			return fmt.Errorf("message %d: incomplete tool results", i)
		}
	}
	if len(pending) > 0 {
		return fmt.Errorf("missing tool results at end of history")
	}
	return nil
}

func groups(msgs []llm.Message) (groups [][]string) {
	for _, m := range msgs {
		var ids []string
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolCall {
				ids = append(ids, b.ID)
			}
		}
		if len(ids) > 0 {
			groups = append(groups, ids)
		}
	}
	return
}

func hasToolResult(m llm.Message) bool {
	for _, b := range m.Blocks {
		if b.Type == llm.BlockToolResult {
			return true
		}
	}
	return false
}

// 仅对通过校验的历史取切点。普通问句单独保留，工具结果须连同整组调用保留。
func keepFrom(msgs []llm.Message) int {
	i := len(msgs)
	if i == 0 || !hasToolResult(msgs[i-1]) {
		return max(0, i-1)
	}
	for pairs := 0; pairs < TurnKeepPairs && i >= 2 && hasToolResult(msgs[i-1]); pairs++ {
		i -= 2
	}
	return i
}

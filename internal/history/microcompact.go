// microcompact.go — 廉价微压缩(Micro-Compaction):在触发昂贵的 LLM 全量摘要
// 之前,先把最近 TurnKeepPairs 回合之外的大块旧 tool_result 折叠成短占位。
// 零 API 调用、零延迟、保留完整对话逻辑与工具调用骨架;并通过 CompactSink 落盘,
// 与全量摘要共享同一套事件协议(resume / undo / redo 无缝复原)。
package history

import (
	"fmt"
	"io"
	"strings"

	"github.com/HeShen-1/minicode/internal/llm"
)

const (
	// microCompactMinChars 超过此字节数的早先 tool_result 才会折叠;短结果原样留着更有价值。
	microCompactMinChars = 800
	// microCompactMarker 折叠占位前缀,避免重复折叠。
	microCompactMarker = "[早先 "
)

// MicroCompactTurn 折叠 msgs[:keep] 中超过 microCompactMinChars 的旧 tool_result。
// 返回 (是否发生了折叠, 节省的字符数)。不满足轮边界安全切点或无旧大块时原地不动。
func MicroCompactTurn(messages *[]llm.Message, out io.Writer, sink CompactSink) (folded bool, saved int) {
	msgs := *messages
	if len(msgs) < 2 || ValidateToolPairs(msgs) != nil || msgs[len(msgs)-1].Role != "user" || !hasToolResult(msgs[len(msgs)-1]) {
		return false, 0
	}
	keep := keepFrom(msgs)
	if keep <= 0 {
		return false, 0
	}
	// 建立 callID -> toolName 索引,折叠文案点名工具名,方便模型决定是否重读。
	toolNames := make(map[string]string)
	for _, m := range msgs[:keep] {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolCall && b.ID != "" {
				toolNames[b.ID] = b.Name
			}
		}
	}

	prefix := make([]llm.Message, keep)
	count := 0
	for i := 0; i < keep; i++ {
		m := msgs[i]
		blocks := make([]llm.Block, len(m.Blocks))
		copy(blocks, m.Blocks)
		for j := range blocks {
			b := &blocks[j]
			if b.Type != llm.BlockToolResult || len(b.Text) <= microCompactMinChars {
				continue
			}
			if strings.HasPrefix(b.Text, microCompactMarker) {
				continue
			}
			name := toolNames[b.ID]
			if name == "" {
				name = "tool"
			}
			placeholder := fmt.Sprintf("[早先 %s 输出已折叠(原 %d 字符);如需原文请重新调用]", name, len(b.Text))
			if len(placeholder) >= len(b.Text) {
				continue
			}
			saved += len(b.Text) - len(placeholder)
			b.Text = placeholder
			count++
		}
		prefix[i] = llm.Message{Role: m.Role, Blocks: blocks}
	}
	if count == 0 {
		return false, 0
	}

	kept := append([]llm.Message{}, msgs[keep:]...)
	*messages = append(prefix, kept...)
	if sink != nil {
		sink.Compact(0, keep, prefix)
	}
	if out != nil {
		fmt.Fprintf(out, "  [compact] 微压缩:折叠 %d 条早先工具输出(省 %d 字符)\n", count, saved)
	}
	return true, saved
}

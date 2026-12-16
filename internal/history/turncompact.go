// turncompact.go — 轮边界压缩(#62)。MaybeCompact 只在对话边界触发(用户刚提问、
// agent 动手前);loop 中途历史只增不减、每轮全量重发,token 成本随轮数平方增长,
// 窗口小的模型一问之内撞窗口,表现为 (模型调用失败: ...),整问作废。
//
// 轮边界是安全切点:每轮开头的历史以一条含全部 tool_result 的 user 消息收尾,
// 所以按「整对」从尾部保留最近几轮,不会拆散 tool_call 与它的 tool_result。
// 摘要调用、ack 消息、事件类型与 MaybeCompact 完全同一套,不另起一套语义。
package history

import (
	"context"
	"fmt"
	"io"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
)

// TurnKeepPairs 轮边界压缩在摘要之外保留的最近回合数(一回合 = assistant
// + 紧随的 tool_result user 消息)。取舍:按条数而非字符数——模型正在推进的
// 任务上下文就是「最近几次调用的完整入参/输出」,几轮足够接续;按字符数会让
// 保留区在长输出时只剩一回合、短输出时留一大段,不可预测。2 回合起步,
// 评审可再议。
const TurnKeepPairs = 2

// MaybeCompactTurn 在 loop 每轮开头(模型调用前)按阈值检查历史大小,超阈值
// 则压缩为「摘要 + ack + 最近 TurnKeepPairs 回合」。
//   - 阈值与 MaybeCompact 同一个 config.CompactThresholdChars;
//   - 历史形状不满足「尾部是 user(tool_result)」时不动(不是轮边界,或太短);
//   - 摘要失败 → 保留原历史,本轮照旧(宁可贵,不可崩);
//   - sink 与对话边界压缩同一类型:Compact(from, to, replacement),from=0,
//     to 为替换前下标,sessions 据此复原;resume / undo / redo 走同一消费端。
//
// 返回是否发生了压缩(调用方据此决定是否打印提示行)。
func MaybeCompactTurn(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer, sink CompactSink) bool {
	msgs := *messages
	// 切点校验:轮边界 = 尾部是 user 消息(含 tool_result)。只在 tool_result 轮
	// 做压缩,纯文本 user 消息(如刚问完)是对话边界,归 MaybeCompact。
	if len(msgs) < 2 || msgs[len(msgs)-1].Role != "user" || !hasToolResult(msgs[len(msgs)-1]) {
		return false
	}
	if historyChars(msgs) < config.CompactThresholdChars {
		return false
	}
	keep := keepFrom(msgs)
	if keep <= 0 {
		return false // 全史都在保留区,没有可摘要的旧历史
	}
	summary, err := summarize(ctx, model, msgs[:keep])
	if err != nil {
		fmt.Fprintln(out, "  [compact] 摘要调用失败,本轮保留原历史")
		return false
	}
	summaryMsg := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "[之前对话的摘要]\n" + summary}}}
	ackMsg := llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "收到,我在这个基础上继续。"}}}
	kept := append([]llm.Message{}, msgs[keep:]...) // 复制:原切片与 rewind 快照共享底层数组
	replaced := append([]llm.Message{summaryMsg, ackMsg}, kept...)
	*messages = replaced
	if sink != nil {
		sink.Compact(0, keep, []llm.Message{summaryMsg, ackMsg})
	}
	fmt.Fprintf(out, "  [compact] 轮边界压缩:历史已压缩为摘要(%d 字符),保留最近 %d 回合\n", len(summary), (len(msgs)-keep)/2)
	return true
}

// keepFrom 返回保留区起始下标:从尾部向前收 TurnKeepPairs 个回合。一回合以一条
// assistant 消息开头;只认整对,收够为止。找不到成对结构(全是 user)返回 len(msgs)
// → 没有可摘要部分,调用方不动。
func keepFrom(msgs []llm.Message) int {
	i := len(msgs)
	pairs := 0
	for i > 0 && pairs < TurnKeepPairs {
		// 跳过尾部 user(tool_result)
		if msgs[i-1].Role != "user" {
			return len(msgs)
		}
		i--
		// 对应的 assistant
		if i == 0 || msgs[i-1].Role != "assistant" {
			return len(msgs)
		}
		i--
		pairs++
	}
	return i
}

// hasToolResult 这条 user 消息里是否含 tool_result 块。
func hasToolResult(m llm.Message) bool {
	for _, b := range m.Blocks {
		if b.Type == llm.BlockToolResult {
			return true
		}
	}
	return false
}

// TurnCompactor 实现 agent.TurnCompactor 与扩展的预算/兜底压缩口(#62)。
// 接口长在消费方 agent(与 EventSink 同款约定):agent 不感知 history,history 只负责满足它。
type TurnCompactor struct {
	sink          CompactSink // sessions 记录器;nil = 不记录(测试)
	contextWindow int         // 已知模型上下文窗口 tokens;0 = 仅按字符阈值判定
}

// NewTurnCompactor 构造轮边界压缩器;sink 可为 nil。
func NewTurnCompactor(sink CompactSink) *TurnCompactor { return &TurnCompactor{sink: sink} }

// WithContextWindow 绑定当前模型的上下文窗口(tokens),让轮边界压缩能依据
// 上游真实返回的 usage.Input 占比(默认 80%)提前触发,不再只靠字符估算。
func (c *TurnCompactor) WithContextWindow(tokens int) *TurnCompactor {
	if c != nil && tokens > 0 {
		c.contextWindow = tokens
	}
	return c
}

// SetContextWindow 在 /model 热切后更新上下文窗口上限。
func (c *TurnCompactor) SetContextWindow(tokens int) {
	if c != nil {
		c.contextWindow = tokens
	}
}

// CompactAtTurnStart 见 MaybeCompactTurn。
func (c *TurnCompactor) CompactAtTurnStart(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer) bool {
	return c.CompactAtTurnStartWithUsage(ctx, model, messages, out, 0, false)
}

// CompactAtTurnStartWithUsage 支持真实 token 用量触发、微压缩先行、以及超窗强制兜底。
//   - force=true: 跳过阈值检查,直接全量摘要(用于 400 context overflow 自救)。
//   - 否则当字符超阈值或 lastInputTokens >= 80% contextWindow 时,先尝试廉价的
//     MicroCompactTurn 折叠旧 tool_result;折完后若已低于阈值则免去昂贵的 LLM 摘要,
//     仍超限再走全量摘要。
func (c *TurnCompactor) CompactAtTurnStartWithUsage(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer, lastInputTokens int, force bool) bool {
	msgs := *messages
	if len(msgs) < 2 {
		return false
	}
	if !force {
		if msgs[len(msgs)-1].Role != "user" || !hasToolResult(msgs[len(msgs)-1]) {
			return false
		}
		overChars := historyChars(msgs) >= config.CompactThresholdChars
		overTokens := c.contextWindow > 0 && lastInputTokens >= c.contextWindow*80/100
		if !overChars && !overTokens {
			return false
		}
		// 先尝试廉价微压缩:零 API 调用,尽量不击穿前缀缓存。
		if folded, saved := MicroCompactTurn(messages, out, c.sink); folded {
			stillOverChars := historyChars(*messages) >= config.CompactThresholdChars
			// 估算省下的 token(约 3 字符/token),折后仍超 75% 窗口才升级到全量摘要。
			estRemaining := lastInputTokens - saved/3
			stillOverTokens := c.contextWindow > 0 && estRemaining >= c.contextWindow*75/100
			if !stillOverChars && !stillOverTokens {
				return true
			}
		}
	}
	return compactTurnForce(ctx, model, messages, out, c.sink, force)
}

// compactTurnForce 执行轮边界全量摘要。调用方已完成阈值判定(字符或 token 占比)
// 或 force=true(超窗自救,允许尾部是普通 user 消息)。
func compactTurnForce(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer, sink CompactSink, force bool) bool {
	msgs := *messages
	keep := keepFrom(msgs)
	if force && (keep <= 0 || keep >= len(msgs)) {
		// force 兜底:若尾部不是成对 tool_result(如首轮或续写轮撞 400 超窗),退回保留最后一条 user。
		keep = len(msgs) - 1
	}
	if keep <= 0 || keep >= len(msgs) {
		return false
	}
	summary, err := summarize(ctx, model, msgs[:keep])
	if err != nil {
		if out != nil {
			if force {
				fmt.Fprintln(out, "  [compact] 紧急摘要调用失败,本轮保留原历史")
			} else {
				fmt.Fprintln(out, "  [compact] 摘要调用失败,本轮保留原历史")
			}
		}
		return false
	}
	summaryMsg := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "[之前对话的摘要]\n" + summary}}}
	ackMsg := llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "收到,我在这个基础上继续。"}}}
	kept := append([]llm.Message{}, msgs[keep:]...)
	*messages = append([]llm.Message{summaryMsg, ackMsg}, kept...)
	if sink != nil {
		sink.Compact(0, keep, []llm.Message{summaryMsg, ackMsg})
	}
	if out != nil {
		if force {
			fmt.Fprintf(out, "  [compact] 超窗紧急压缩:历史已压缩为摘要(%d 字符)\n", len(summary))
		} else {
			fmt.Fprintf(out, "  [compact] 轮边界压缩:历史已压缩为摘要(%d 字符),保留最近 %d 回合\n", len(summary), (len(msgs)-keep)/2)
		}
	}
	return true
}

// historyChars 历史字符量,口径与 MaybeCompact 完全一致(文本 + ID + 名 + 入参,
// 图片按视觉 token 估)。
func historyChars(msgs []llm.Message) int {
	total := 0
	for _, m := range msgs {
		for _, b := range m.Blocks {
			total += len(b.Text) + len(b.ID) + len(b.Name) + len(fmt.Sprint(b.Input))
			if b.Image != nil {
				total += CompactImageCost(b.Image)
			}
		}
	}
	return total
}

package history

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/HeShen-1/minicode/internal/llm"
)

const TurnKeepPairs = 2

// TurnCompactor 同时保留旧入口和按请求传入预算的入口。
type TurnCompactor struct {
	sink          CompactSink
	contextWindow int
}

func NewTurnCompactor(sink CompactSink) *TurnCompactor { return &TurnCompactor{sink: sink} }
func (c *TurnCompactor) WithContextWindow(tokens int) *TurnCompactor {
	c.SetContextWindow(tokens)
	return c
}
func (c *TurnCompactor) SetContextWindow(tokens int) {
	if c != nil {
		c.contextWindow = tokens
	}
}

func (c *TurnCompactor) CompactAtTurnStart(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer) bool {
	return c.CompactAtTurnStartWithUsage(ctx, model, messages, out, 0, false)
}

// CompactBeforeRequest 使用实际将发送的 system 与工具（包括收尾轮撤掉工具的情况）。
func (c *TurnCompactor) CompactBeforeRequest(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer, system string, tools []llm.ToolInfo, previous int, force bool) bool {
	b, ok := ctx.Value(budgetKey{}).(ContextBudget)
	if !ok {
		b.WindowTokens = c.contextWindow
	}
	b.System, b.Tools = system, tools
	// 单次实测不能复用于历史已增长的后续请求。
	b.MeasuredTokens = nil
	return c.CompactAtTurnStartWithUsage(WithContextBudget(ctx, b), model, messages, out, previous, force)
}

func (c *TurnCompactor) CompactAtTurnStartWithUsage(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer, previous int, force bool) bool {
	reason := "turn"
	if force {
		reason = "overflow"
	}
	return c.compact(ctx, model, messages, out, reason, previous, true)
}

func MaybeCompactTurn(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer, sink CompactSink) bool {
	return NewTurnCompactor(sink).compact(ctx, model, messages, out, "turn", 0, false)
}

// 对话、手动、轮间及超窗路径共享同一切点、预算和提交逻辑。
// 微压缩先在副本上试算，若还需摘要，失败时不能留下半次压缩或持久化事件。
func (c *TurnCompactor) compact(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer, reason string, previous int, micro bool) bool {
	msgs := *messages
	if out == nil {
		out = io.Discard
	}
	if reason == "turn" && (len(msgs) == 0 || !hasToolResult(msgs[len(msgs)-1])) {
		return false
	}
	b, ok := ctx.Value(budgetKey{}).(ContextBudget)
	if !ok {
		b.WindowTokens = c.contextWindow
	}
	estimate := b.estimate(msgs)
	r := CompactionRecord{TriggerReason: reason, ThresholdTokens: b.threshold(), TokensBefore: estimate, TokenCountSource: "estimated", SummaryStatus: "skipped"}
	if b.MeasuredTokens != nil {
		r.TokensBefore = *b.MeasuredTokens
		r.TokenCountSource = "measured"
	} else if previous > 0 && len(msgs) >= 2 {
		// 上次输入已经包含当时的 system、工具与历史，只追加本轮新增的消息。
		r.TokensBefore = max(estimate, previous+messageTokens(msgs[len(msgs)-2:]))
	}
	r.TokensAfter = r.TokensBefore
	if fn, _ := ctx.Value(observerKey{}).(func(CompactionRecord)); fn != nil {
		defer func() {
			r.PreservedToolCallGroups = groups(*messages)
			fn(r)
		}()
	}
	force := reason == "overflow"
	if !force && reason != "manual" && r.TokensBefore < r.ThresholdTokens {
		r.Fallback = "below_threshold"
		return false
	}
	if err := ValidateToolPairs(msgs); err != nil {
		r.Fallback = "invalid_tool_pairs"
		fmt.Fprintf(out, "  [compact] 工具调用组不完整，保留原历史 (%v)\n", err)
		return false
	}
	keep := keepFrom(msgs)
	if force && len(msgs) >= 2 && hasToolResult(msgs[len(msgs)-1]) {
		// 超窗时可少留一组，但绝不能只保留最后一条结果。
		keep = len(msgs) - 2
	}
	// 连摘要标记和确认消息都放不下时，调用模型也不可能省 token。
	replacement := []llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "[之前对话的摘要]\n"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "收到,我在这个基础上继续。"}}},
	}
	prefixTokens := messageTokens(msgs[:keep])
	if prefixTokens <= messageTokens(replacement) || ctx.Err() != nil {
		r.Fallback = "no_safe_boundary"
		if ctx.Err() != nil {
			r.Fallback = "interrupted"
		}
		if force {
			fmt.Fprintln(out, "  [compact] 无法安全缩短历史，停止超窗重试")
		}
		return false
	}
	candidate := msgs
	if micro && !force {
		var notice strings.Builder
		if folded, _ := MicroCompactTurn(&candidate, &notice, nil); folded {
			after := r.TokensBefore - (estimate - b.estimate(candidate))
			if after < r.ThresholdTokens {
				r.TokensAfter = max(0, after)
				r.Replaced = &MessageRange{To: keep}
				*messages = candidate
				if c.sink != nil {
					c.sink.Compact(0, keep, candidate[:keep])
				}
				fmt.Fprint(out, notice.String())
				return true
			}
		}
	}

	summary, usage, err := summarize(ctx, model, candidate[:keep])
	r.SummaryUsage = usage
	if err != nil || ctx.Err() != nil || strings.TrimSpace(summary) == "" {
		r.SummaryStatus = "failed"
		if ctx.Err() != nil {
			r.SummaryStatus = "interrupted"
		} else if err == nil {
			r.SummaryStatus = "empty"
		}
		r.Fallback = "keep_original"
		fmt.Fprintln(out, "  [compact] 摘要调用失败或为空，本轮保留原历史")
		return false
	}
	replacement[0].Blocks[0].Text += summary
	saved := prefixTokens - messageTokens(replacement)
	if saved <= 0 {
		r.SummaryStatus = "not_shorter"
		r.Fallback = "keep_original"
		fmt.Fprintln(out, "  [compact] 摘要未缩短历史，保留原历史")
		return false
	}
	r.SummaryStatus = "ok"
	r.TokensAfter = max(0, r.TokensBefore-saved)
	r.Replaced = &MessageRange{To: keep}
	*messages = append(replacement, msgs[keep:]...)
	if c.sink != nil {
		c.sink.Compact(0, keep, replacement)
	}
	switch reason {
	case "overflow":
		fmt.Fprintf(out, "  [compact] 超窗紧急压缩:历史已压缩为摘要(%d 字符)\n", len(summary))
	case "turn":
		fmt.Fprintf(out, "  [compact] 轮边界压缩:历史已压缩为摘要(%d 字符),保留最近 %d 回合\n", len(summary), (len(msgs)-keep)/2)
	default:
		fmt.Fprintf(out, "  [compact] 历史已压缩为摘要(%d 字符)\n", len(summary))
	}
	return true
}

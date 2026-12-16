package history

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/HeShen-1/minicode/internal/llm"
)

// ContextBudget 是即将发送的请求预算。MeasuredTokens 只接受与本次完整输入
// 对应的计数（含 system、工具、图片）；上一轮 usage 加增量仍是估算。
// 未知窗口保守按 8K 估算，已知窗口绝不再叠加字符上限。
type ContextBudget struct {
	WindowTokens, OutputReserve int
	TriggerRatio                float64
	MeasuredTokens              *int
	System                      string
	Tools                       []llm.ToolInfo
}

type budgetKey struct{}
type observerKey struct{}

func WithContextBudget(ctx context.Context, b ContextBudget) context.Context {
	return context.WithValue(ctx, budgetKey{}, b)
}

// CompactionRecord 与 sessions 审计契约同口径。TokenCountSource 描述压缩前，
// 成功后的 TokensAfter 为估算；未替换时 Replaced 为 nil。
type CompactionRecord struct {
	TriggerReason                              string
	ThresholdTokens, TokensBefore, TokensAfter int
	TokenCountSource                           string
	Replaced                                   *MessageRange
	PreservedToolCallGroups                    [][]string
	SummaryStatus, Fallback                    string
	SummaryUsage                               llm.Usage
}
type MessageRange struct{ From, To int }

func WithCompactionObserver(ctx context.Context, fn func(CompactionRecord)) context.Context {
	if fn == nil {
		return ctx
	}
	if previous, _ := ctx.Value(observerKey{}).(func(CompactionRecord)); previous != nil {
		return context.WithValue(ctx, observerKey{}, func(r CompactionRecord) { previous(r); fn(r) })
	}
	return context.WithValue(ctx, observerKey{}, fn)
}

func (b ContextBudget) threshold() int {
	ratio := b.TriggerRatio
	if !(ratio > 0 && ratio <= 1) {
		ratio = 0.8
	}
	window := b.WindowTokens
	if window <= 0 {
		window = 8192
	}
	// 未知或小窗口可能连默认输出上限都容不下，至少留一半触发额度给输入。
	limit := max(1, int(float64(window)*ratio))
	return limit - min(max(0, b.OutputReserve), limit/2)
}

// 文本约三字节一 token，图片单独按视觉成本计算，不能把 base64 当文本。
func messageTokens(msgs []llm.Message) int {
	n, visual := 0, 0
	for _, m := range msgs {
		n += len(m.Role) + 6
		for _, b := range m.Blocks {
			n += len(b.Text) + len(b.ID) + len(b.Name) + len(b.Signature)
			if b.Input != nil {
				n += len(fmt.Sprint(b.Input))
			}
			if b.Image != nil {
				visual += CompactImageCost(b.Image) / 4
			}
		}
	}
	return (n+2)/3 + visual
}

func (b ContextBudget) estimate(msgs []llm.Message) int {
	n := len(b.System)
	if len(b.Tools) > 0 {
		raw, _ := json.Marshal(b.Tools)
		n += len(raw)
	}
	return (n+2)/3 + messageTokens(msgs)
}

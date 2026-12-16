package history

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
)

// CompactSink 压缩事件出口(#16):历史在哪被替换,事件就在哪发射。
// 接口长在消费方(history),sessions.Recorder 天然满足它;nil = 不记录。
type CompactSink interface {
	Compact(from, to int, replacement []llm.Message)
}

// CompactNow 跳过阈值，仍须保留完整的最后一次调用组。
func CompactNow(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer, sink CompactSink) {
	NewTurnCompactor(sink).compact(ctx, model, messages, out, "manual", 0, false)
}

// CompactImageCost 估一张图在压缩账本里的「字符成本」(#64)。Anthropic 口径
// 约 (w*h)/750 token,一张 2000px 长边的图 2-5K token;OpenAI 类似量级。
// 按字符 ≈ 4×token 折算并封顶,不用 base64 长度(那是 100× 的虚高,一张图
// 就会把整段历史压掉)。尺寸未知按 1000x1000 算。
func CompactImageCost(img *llm.ImageData) int {
	const perChar = 4
	w, h := img.Width, img.Height
	if w <= 0 || h <= 0 {
		w, h = 1000, 1000
	}
	cost := w * h / 750 * perChar
	if cost > 20000 {
		cost = 20000
	}
	return cost
}

func MaybeCompact(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer, sink CompactSink) {
	NewTurnCompactor(sink).compact(ctx, model, messages, out, "dialog", 0, false)
}

// summarize 调一次模型,把旧历史渲染成 transcript 后压成摘要。
func summarize(ctx context.Context, model llm.LanguageModel, history []llm.Message) (string, llm.Usage, error) {
	var sb strings.Builder
	for _, m := range history {
		for _, b := range m.Blocks {
			switch b.Type {
			case llm.BlockText:
				who := "用户"
				if m.Role == "assistant" {
					who = "助手"
				}
				sb.WriteString(who + ": " + b.Text + "\n")
			case llm.BlockThinking:
				// 思考过程不进摘要原文,避免冗长草稿挤占摘要输入窗口
			case llm.BlockToolCall:
				fmt.Fprintf(&sb, "助手: [调用 %s %v]\n", b.Name, b.Input)
			case llm.BlockToolResult:
				fmt.Fprintf(&sb, "[工具结果] %s\n", b.Text)
			}
		}
	}
	transcript := sb.String()
	// 兜底保护:摘要输入本身也做头尾封顶,防止极端超窗历史把摘要调用一起带崩。
	const maxSummarizeChars = 80000
	if len(transcript) > maxSummarizeChars {
		head := transcript[:maxSummarizeChars*40/100]
		for len(head) > 0 && (head[len(head)-1]&0xC0) == 0x80 {
			head = head[:len(head)-1]
		}
		tail := cutTail(transcript, maxSummarizeChars*60/100)
		transcript = head + "\n\n[... 较早记录已省略 ...]\n\n" + tail
	}
	res, err := llm.Accounted(model, "compact").Generate(ctx, config.CompactPrompt, nil, []llm.Message{{
		Role:   "user",
		Blocks: []llm.Block{{Type: llm.BlockText, Text: transcript}},
	}}, nil)
	return res.Text, res.Usage, err
}

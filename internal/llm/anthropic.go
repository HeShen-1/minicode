package llm

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// AnthropicModel 用官方 SDK 实现 LanguageModel,anthropic 协议直插 GLM 中转。
// 客户端零配置:SDK 自动读 ANTHROPIC_AUTH_TOKEN / ANTHROPIC_BASE_URL
// (client.go 明确支持这两个 env),与 Python 版共用同一份 secret.env。
type AnthropicModel struct {
	client anthropic.Client
	model  string
}

func NewAnthropic(model string) *AnthropicModel {
	return &AnthropicModel{client: anthropic.NewClient(), model: model}
}

// NewAnthropicWithBaseURL 显式指定 base URL(多中转/本地网关场景,#15 路由)。
// 密钥仍走环境(ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY,SDK 自动读),永不落盘。
func NewAnthropicWithBaseURL(model, baseURL string) *AnthropicModel {
	return &AnthropicModel{client: anthropic.NewClient(option.WithBaseURL(baseURL)), model: model}
}

func (m *AnthropicModel) Generate(ctx context.Context, system string, tis []ToolInfo, msgs []Message, opts map[string]any) (Result, error) {
	params := anthropic.MessageNewParams{
		Model:     m.model,
		MaxTokens: 4096,
		System:    []anthropic.TextBlockParam{{Text: system}},
		Messages:  toSDKMessages(msgs),
	}
	for _, ti := range tis {
		params.Tools = append(params.Tools, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name:        ti.Name,
			Description: anthropic.String(ti.Description),
			InputSchema: anthropic.ToolInputSchemaParam{
				Properties: ti.Properties,
				Required:   ti.Required,
			},
		}})
	}
	resp, err := m.client.Messages.New(ctx, params)
	if err != nil {
		return Result{}, err
	}

	var res Result
	res.Usage.Input = int(resp.Usage.InputTokens)
	res.Usage.Output = int(resp.Usage.OutputTokens)
	var texts []string
	for _, block := range resp.Content {
		switch v := block.AsAny().(type) {
		case anthropic.TextBlock:
			texts = append(texts, v.Text)
		case anthropic.ToolUseBlock:
			input := map[string]any{}
			// Input 是 json.RawMessage,必须显式解析,不能当 map 用
			if raw := v.JSON.Input.Raw(); raw != "" && raw != "null" {
				if err := json.Unmarshal([]byte(raw), &input); err != nil {
					input = map[string]any{}
				}
			}
			res.ToolCalls = append(res.ToolCalls, ToolCall{ID: v.ID, Name: v.Name, Input: input})
		}
	}
	res.Text = strings.Join(texts, "\n")
	return res, nil
}

// toSDKMessages 把 IR 历史转成 SDK 参数:assistant 的 tool_call →
// NewToolUseBlock;我们的 tool_result → NewToolResultBlock(ID 必须与
// tool_call 对应,且全部结果放同一条 user 消息——API 要求)。
func toSDKMessages(msgs []Message) []anthropic.MessageParam {
	out := make([]anthropic.MessageParam, 0, len(msgs))
	for _, m := range msgs {
		var blocks []anthropic.ContentBlockParamUnion
		for _, b := range m.Blocks {
			switch b.Type {
			case BlockText:
				blocks = append(blocks, anthropic.NewTextBlock(b.Text))
			case BlockToolCall:
				blocks = append(blocks, anthropic.NewToolUseBlock(b.ID, b.Input, b.Name))
			case BlockToolResult:
				blocks = append(blocks, anthropic.NewToolResultBlock(b.ID, b.Text, b.IsError))
			}
		}
		if m.Role == "assistant" {
			out = append(out, anthropic.NewAssistantMessage(blocks...))
		} else {
			out = append(out, anthropic.NewUserMessage(blocks...))
		}
	}
	return out
}

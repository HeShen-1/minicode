package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// OpenAICompatModel 手写 HTTP 实现 LanguageModel,吃遍所有 OpenAI 兼容后端
// (DeepSeek / Qwen / ollama / 任意中转)——照 fantasy openaicompat 的经验:
// 一个实现吃所有兼容端点。不引官方 SDK:请求形状收敛到最小集合,
// 中转的怪癖(字段回显、错误信封不一致)由适配器吸收,错误即模型输入,上游非致命。
//
// baseURL 原样使用、不补 /v1(DeepSeek 是 https://api.deepseek.com,
// OpenAI 是 https://api.openai.com/v1,补哪头都错);密钥只以环境变量名进配置,
// 值启动时解析成 Authorization: Bearer,永不落盘。
type OpenAICompatModel struct {
	baseURL string
	model   string
	apiKey  string // 空 = 不带鉴权头(ollama 等本地后端)
}

// NewOpenAICompat 构造适配器。apiKeyEnv 是环境变量名(base_url_env 同款模式,
// #15);名字为空 = 匿名后端。名字指向空环境变量是配置错误,工厂层(#18)校验。
func NewOpenAICompat(model, baseURL, apiKeyEnv string) *OpenAICompatModel {
	key := ""
	if apiKeyEnv != "" {
		key = os.Getenv(apiKeyEnv)
	}
	return &OpenAICompatModel{baseURL: strings.TrimRight(baseURL, "/"), model: model, apiKey: key}
}

// ===== 请求形状(chat.completion 的最小集合)=====

// chatMessage 同时覆盖四种角色:system/user(文本)、assistant(文本+tool_calls)、
// tool(回传,tool_call_id 必须对应)。Content omitempty:assistant 只带 tool_calls
// 时 content 缺省,是 OpenAI 协议的合法形状。
type chatMessage struct {
	Role       string            `json:"role"`
	Content    string            `json:"content,omitempty"`
	ToolCalls  []chatToolCallReq `json:"tool_calls,omitempty"`
	ToolCallID string            `json:"tool_call_id,omitempty"`
}

type chatToolCallReq struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"` // 恒 "function"
	Function chatToolCallFunc `json:"function"`
}

type chatToolCallFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // OpenAI 协议:参数是 JSON 字符串,不是对象
}

type chatTool struct {
	Type     string       `json:"type"` // 恒 "function"
	Function chatToolSpec `json:"function"`
}

type chatToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Tools    []chatTool    `json:"tools,omitempty"` // 无工具不发字段,少给中转一个出错机会
}

func (m *OpenAICompatModel) Generate(ctx context.Context, system string, tis []ToolInfo, msgs []Message, opts map[string]any) (Result, error) {
	req := chatRequest{Model: m.model, Messages: toChatMessages(system, msgs)}
	for _, ti := range tis {
		req.Tools = append(req.Tools, chatTool{Type: "function", Function: chatToolSpec{
			Name:        ti.Name,
			Description: ti.Description,
			Parameters:  ti.Properties,
		}})
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return Result{}, fmt.Errorf("openai-compat: 编码请求失败: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return Result{}, fmt.Errorf("openai-compat: 构造请求失败: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if m.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+m.apiKey)
	}
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return Result{}, fmt.Errorf("openai-compat: 请求失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return Result{}, fmt.Errorf("openai-compat: 读响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Result{}, decodeChatError(resp.StatusCode, raw)
	}

	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return Result{}, fmt.Errorf("openai-compat: 响应不是合法 JSON: %w", err)
	}
	return out.toResult()
}

// ===== 响应形状(解析从宽:中转的字段形状不稳,#4)=====

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content   json.RawMessage `json:"content"` // string 或 parts 数组(中转怪癖),两种都吃
			ToolCalls []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func (r chatResponse) toResult() (Result, error) {
	var res Result
	res.Usage.Input = r.Usage.PromptTokens
	res.Usage.Output = r.Usage.CompletionTokens
	if len(r.Choices) == 0 {
		return Result{}, fmt.Errorf("openai-compat: 响应没有 choices(usage in=%d out=%d)",
			r.Usage.PromptTokens, r.Usage.CompletionTokens)
	}
	first := r.Choices[0].Message
	res.Text = extractChatText(first.Content)
	for _, tc := range first.ToolCalls {
		input := map[string]any{}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &input); err != nil {
				return Result{}, fmt.Errorf("openai-compat: tool_call %s 参数不是合法 JSON: %w", tc.ID, err)
			}
		}
		res.ToolCalls = append(res.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Input: input})
	}
	return res, nil
}

// extractChatText 处理 content 的两种形状:标准字符串,以及中转偶尔吐出的
// [{type:"text",text:...}] 数组。nil/空 → 空串。
func extractChatText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var sb strings.Builder
		for i, p := range parts {
			if i > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(p.Text)
		}
		return sb.String()
	}
	return ""
}

// toChatMessages 把 IR 历史转成 chat.completion 的 messages:
// system prompt → 首条 system 消息;assistant 的 text + tool_call 合成一条
// assistant 消息(content 与 tool_calls 可共存);我们的 tool_result →
// 独立 role=tool 消息(OpenAI 协议不收组合回传),tool_call_id 必须对应;
// 同一条 IR user 消息里混 text 时,text 合成一条 user 消息排在 tool 之后。
func toChatMessages(system string, msgs []Message) []chatMessage {
	out := make([]chatMessage, 0, len(msgs)+1)
	if system != "" {
		out = append(out, chatMessage{Role: "system", Content: system})
	}
	for _, m := range msgs {
		var texts []string
		var calls []chatToolCallReq
		for _, b := range m.Blocks {
			switch b.Type {
			case BlockText:
				texts = append(texts, b.Text)
			case BlockToolCall:
				args, _ := json.Marshal(b.Input)
				calls = append(calls, chatToolCallReq{
					ID:       b.ID,
					Type:     "function",
					Function: chatToolCallFunc{Name: b.Name, Arguments: string(args)},
				})
			case BlockToolResult:
				out = append(out, chatMessage{Role: "tool", Content: b.Text, ToolCallID: b.ID})
			}
		}
		if len(texts) > 0 || len(calls) > 0 {
			out = append(out, chatMessage{Role: m.Role, Content: strings.Join(texts, "\n"), ToolCalls: calls})
		}
	}
	return out
}

// decodeChatError 提取错误信息:标准信封 {"error":{"message":...}} 优先,
// 拿不到就回退原始 body 截断——中转的 404/HTML 页面也进错误,不是 panic(#4)。
func decodeChatError(status int, body []byte) error {
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	msg := ""
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Error.Message != "" {
		msg = envelope.Error.Message
		if envelope.Error.Type != "" {
			msg = envelope.Error.Type + ": " + msg
		}
	} else {
		trimmed := strings.TrimSpace(string(body))
		if len(trimmed) > 500 {
			trimmed = trimmed[:500]
		}
		msg = trimmed
	}
	return fmt.Errorf("openai-compat: HTTP %d: %s", status, msg)
}

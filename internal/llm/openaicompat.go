package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"os"
	"strings"

	"github.com/HeShen-1/minicode/internal/textcut"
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
// tool(回传,tool_call_id 必须对应)。Content 是 RawMessage(#64):纯文本时
// 序列化为 JSON 字符串(与此前 string 字段逐字节一致);user 消息含图时是
// OpenAI 标准的 parts 数组 [{type:"text"},{type:"image_url"}]。assistant 只带
// tool_calls 时 content 缺省,是 OpenAI 协议的合法形状。
// role=tool 的消息 OpenAI 协议不收图片:read_file 读图时图片块挪进紧随其后的
// 一条 user 消息(OpenAI 官方推荐做法),tool_call_id 留在 ImageBlockID 备查。
type chatMessage struct {
	Role       string            `json:"role"`
	Content    json.RawMessage   `json:"content,omitempty"`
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

// chatContentPart 是 user 多模态消息的一个 part:text 或 image_url(data URL)。
type chatContentPart struct {
	Type     string        `json:"type"` // "text" | "image_url"
	Text     string        `json:"text,omitempty"`
	ImageURL *chatImageURL `json:"image_url,omitempty"`
}

type chatImageURL struct {
	URL string `json:"url"` // data:{mime};base64,{data}
}

// chatContent 把一段 blocks 的文本与图片编成 content:无图 → JSON 字符串
// (旧行为);有图 → parts 数组。空文本且无图 → nil(字段省略)。
func chatContent(texts []string, images []*ImageData) json.RawMessage {
	if len(images) == 0 {
		s := strings.Join(texts, "\n")
		if s == "" {
			return nil
		}
		return json.RawMessage(jsonString(s))
	}
	var parts []chatContentPart
	for _, t := range texts {
		if t != "" {
			parts = append(parts, chatContentPart{Type: "text", Text: t})
		}
	}
	for _, img := range images {
		parts = append(parts, chatContentPart{Type: "image_url", ImageURL: &chatImageURL{
			URL: "data:" + img.MIME + ";base64," + img.Base64,
		}})
	}
	raw, _ := json.Marshal(parts)
	return raw
}

// jsonString 编一个 JSON 字符串字面量;json.Marshal 对 string 不会失败。
func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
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
	Model           string        `json:"model"`
	Messages        []chatMessage `json:"messages"`
	Tools           []chatTool    `json:"tools,omitempty"`            // 无工具不发字段,少给中转一个出错机会
	MaxTokens       int           `json:"max_tokens,omitempty"`       // 显式配置才发,兼容不认该字段的端点
	ReasoningEffort string        `json:"reasoning_effort,omitempty"` // 显式非空才发,兼容不认该字段的旧中转
	Stream          bool          `json:"stream,omitempty"`           // GenerateStream 才发(#23);非流式不带字段
}

func (m *OpenAICompatModel) Generate(ctx context.Context, system string, tis []ToolInfo, msgs []Message, opts map[string]any) (Result, error) {
	httpReq, err := m.newChatHTTPPost(ctx, system, tis, msgs, opts, false)
	if err != nil {
		return Result{}, err
	}
	observeRequest(httpReq)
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
		return Result{}, decodeChatError(resp, raw)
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
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage chatUsage `json:"usage"`
}

func (r chatResponse) toResult() (Result, error) {
	var res Result
	res.Usage = r.Usage.counts()
	if len(r.Choices) == 0 {
		return res, fmt.Errorf("openai-compat: 响应没有 choices(usage in=%d out=%d)",
			res.Usage.Input, res.Usage.Output)
	}
	first := r.Choices[0].Message
	res.StopReason = r.Choices[0].FinishReason
	res.Text = extractChatText(first.Content)
	for _, tc := range first.ToolCalls {
		input := map[string]any{}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &input); err != nil {
				return res, fmt.Errorf("openai-compat: tool_call %s 参数不是合法 JSON: %w", tc.ID, err)
			}
		}
		res.ToolCalls = append(res.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Input: input})
	}
	return res, nil
}

// prompt_tokens 已含缓存命中，保留 nil 以区别后端未报告和明确返回零。
type chatUsage struct {
	PromptTokens     *int `json:"prompt_tokens"`
	CompletionTokens *int `json:"completion_tokens"`
	Details          struct {
		Cached *int `json:"cached_tokens"`
		Write  *int `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
}

func (u chatUsage) counts() (out Usage) {
	if u.PromptTokens != nil {
		out.Input, out.InputKnown = *u.PromptTokens, true
	}
	if u.CompletionTokens != nil {
		out.Output, out.OutputKnown = *u.CompletionTokens, true
	}
	if u.Details.Cached != nil {
		out.CacheRead, out.CacheReadKnown = *u.Details.Cached, true
	}
	if u.Details.Write != nil {
		out.CacheCreation, out.CacheCreationKnown = *u.Details.Write, true
	}
	return out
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
// 图片(#64):user 消息的图进同一条 user 消息的 parts;tool_result 附属的图
// (read_file 读图)挪进紧随的 user 消息——role=tool 不收多模态内容。
func toChatMessages(system string, msgs []Message) []chatMessage {
	out := make([]chatMessage, 0, len(msgs)+1)
	if system != "" {
		out = append(out, chatMessage{Role: "system", Content: chatContent([]string{system}, nil)})
	}
	for _, m := range msgs {
		var texts []string
		var images []*ImageData
		var toolImages []*ImageData
		var calls []chatToolCallReq
		for _, b := range m.Blocks {
			switch b.Type {
			case BlockText:
				texts = append(texts, b.Text)
			case BlockImage:
				if b.ID != "" {
					toolImages = append(toolImages, b.Image) // tool_result 附属图
				} else {
					images = append(images, b.Image)
				}
			case BlockToolCall:
				args, _ := json.Marshal(b.Input)
				calls = append(calls, chatToolCallReq{
					ID:       b.ID,
					Type:     "function",
					Function: chatToolCallFunc{Name: b.Name, Arguments: string(args)},
				})
			case BlockToolResult:
				out = append(out, chatMessage{Role: "tool", Content: chatContent([]string{b.Text}, nil), ToolCallID: b.ID})
			}
		}
		if len(texts) > 0 || len(calls) > 0 || len(images) > 0 {
			out = append(out, chatMessage{Role: m.Role, Content: chatContent(texts, images), ToolCalls: calls})
		}
		if len(toolImages) > 0 {
			out = append(out, chatMessage{Role: "user", Content: chatContent(nil, toolImages)})
		}
	}
	return out
}

// newChatHTTPPost 是 Generate 与 GenerateStream 共用的请求组装:
// POST {baseURL}/chat/completions,JSON body,可选 Bearer。
func (m *OpenAICompatModel) newChatHTTPPost(ctx context.Context, system string, tis []ToolInfo, msgs []Message, opts map[string]any, stream bool) (*http.Request, error) {
	if err := checkOptions("openai-compat", opts); err != nil {
		return nil, err
	}
	req := chatRequest{Model: m.model, Messages: toChatMessages(system, msgs), Stream: stream}
	if v, ok := opts["max_tokens"].(int); ok && v > 0 {
		req.MaxTokens = v
	}
	if v, ok := opts["reasoning_effort"].(string); ok && v != "" {
		req.ReasoningEffort = v
	}
	for _, ti := range tis {
		schema := map[string]any{"type": "object", "properties": ti.properties()}
		if len(ti.Required) > 0 {
			schema["required"] = ti.Required
		}
		req.Tools = append(req.Tools, chatTool{Type: "function", Function: chatToolSpec{
			Name:        ti.Name,
			Description: ti.Description,
			Parameters:  schema,
		}})
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("openai-compat: 编码请求失败: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("openai-compat: 构造请求失败: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if m.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+m.apiKey)
	}
	return httpReq, nil
}

// decodeChatError 提取错误信息:标准信封 {"error":{"message":...}} 优先,
// 拿不到就回退原始 body 截断——中转的 404/HTML 页面也进错误,不是 panic(#4)。
// 返回 StatusError:文案不变,另带状态码、响应体与服务端等待提示供重试判定(#63)。
func decodeChatError(resp *http.Response, body []byte) error {
	status := resp.StatusCode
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
			trimmed = textcut.Cut(trimmed, 500)
		}
		msg = trimmed
	}
	return NewStatusError(status, body, fmt.Sprintf("openai-compat: HTTP %d: %s", status, msg), resp.Header)
}

// GenerateStream 同参数流式:POST /chat/completions 的 SSE,解析 data: 行与 [DONE]。
// 请求级失败(建连/取消/非 200)走返回值 error;流中途失败走 EventError 事件,
// 之后不再有 Done。
func (m *OpenAICompatModel) GenerateStream(ctx context.Context, system string, tis []ToolInfo, msgs []Message, opts map[string]any) (iter.Seq[StreamEvent], error) {
	httpReq, err := m.newChatHTTPPost(ctx, system, tis, msgs, opts, true)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "text/event-stream")
	observeRequest(httpReq)
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai-compat: 请求失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, decodeChatError(resp, raw)
	}
	return streamChatEvents(resp.Body), nil
}

// streamChatEvents 解析 OpenAI 兼容 SSE:空行/注释行跳过,只有 data: 行携带
// 数据;[DONE] 结束。chunk 不是合法 JSON → EventError(病态响应不静默吞,#4);
// 读流失败(含 ctx 取消,%w 保留 errors.Is 判定)→ EventError。
func streamChatEvents(body io.ReadCloser) iter.Seq[StreamEvent] {
	return func(yield func(StreamEvent) bool) {
		defer body.Close()
		scn := bufio.NewScanner(body)
		scn.Buffer(make([]byte, 64*1024), 8*1024*1024)
		acc := newChatStreamAcc()
		for scn.Scan() {
			line := strings.TrimSpace(scn.Text())
			if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				break
			}
			var chunk chatStreamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				yield(StreamEvent{Kind: EventError, Err: fmt.Errorf("openai-compat: 流 chunk 不是合法 JSON: %w", err)})
				return
			}
			for _, ev := range acc.consume(chunk) {
				if !yield(ev) {
					return
				}
			}
		}
		if err := scn.Err(); err != nil {
			yield(StreamEvent{Kind: EventError, Err: fmt.Errorf("openai-compat: 读流失败: %w", err)})
			return
		}
		for _, ev := range acc.finish() {
			yield(ev)
		}
	}
}

// chatStreamChunk 是流式 chunk 的形状:delta 增量 + finish_reason + 可选 usage
// (usage 可能随 finish chunk 同来,也可能在末尾独立 chunk,字段都可缺席)。
type chatStreamChunk struct {
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Content          json.RawMessage      `json:"content"`
			ReasoningContent json.RawMessage      `json:"reasoning_content"`
			Reasoning        json.RawMessage      `json:"reasoning"`
			ToolCalls        []chatStreamToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason any `json:"finish_reason"` // null 或 string
	} `json:"choices"`
	Usage *chatUsage `json:"usage"`
}

type chatStreamToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// chatStreamAcc 把流 chunk 翻译成事件:文本/usage 即到即发(消费方以最后一次
// Usage 为准),tool_calls 按 delta.tool_calls 的 index 拼装,finish_reason
// 或 [DONE] 时定稿。err 非 nil 时 finish 不再发 Done(Error 后无 Done 契约)。
type chatStreamAcc struct {
	tools     map[int]*chatStreamTool
	order     []int
	usage     Usage
	usageSeen bool
	stop      string
	err       error
}

type chatStreamTool struct {
	id, name string
	args     strings.Builder
}

func newChatStreamAcc() *chatStreamAcc {
	return &chatStreamAcc{tools: map[int]*chatStreamTool{}}
}

// consume 翻译一个 chunk:usage → Usage 事件;delta.content → TextDelta;
// delta.tool_calls → 按 index 拼装;finish_reason → 定稿已拼装的 tool_calls。
func (a *chatStreamAcc) consume(c chatStreamChunk) []StreamEvent {
	var out []StreamEvent
	if c.Usage != nil {
		a.usage = c.Usage.counts()
		a.usageSeen = true
		out = append(out, StreamEvent{Kind: EventUsage, Usage: a.usage})
	}
	if len(c.Choices) > 0 {
		ch := c.Choices[0]
		// DeepSeek / GLM / OpenRouter 等 OpenAI 兼容推理端点通过 reasoning_content 或 reasoning 流式返回思考增量；
		// 宽容解析 string / parts 数组，忽略未知对象形状，绝不因非字符串推理字段丢弃整条 SSE chunk。
		if reasoning := extractChatText(ch.Delta.ReasoningContent); reasoning != "" {
			out = append(out, StreamEvent{Kind: EventThinkingDelta, Text: reasoning})
		} else if reasoning := extractChatText(ch.Delta.Reasoning); reasoning != "" {
			out = append(out, StreamEvent{Kind: EventThinkingDelta, Text: reasoning})
		}
		if txt := extractChatText(ch.Delta.Content); txt != "" {
			out = append(out, StreamEvent{Kind: EventTextDelta, Text: txt})
		}
		for _, tc := range ch.Delta.ToolCalls {
			t := a.tool(tc.Index)
			if t.id == "" {
				t.id = tc.ID
			}
			if tc.Function.Name != "" {
				t.name = tc.Function.Name
			}
			t.args.WriteString(tc.Function.Arguments)
		}
		if ch.FinishReason != nil {
			a.stop = fmt.Sprint(ch.FinishReason)
			out = append(out, a.flushTools()...)
		}
	}
	return out
}

// tool 取(或建)指定 index 的拼装器,并记录首次出现顺序(emit 顺序 = 到达顺序)。
// tool 取(或建)指定 index 的拼装器,emit 顺序 = 到达顺序(order 记录首次出现)。
func (a *chatStreamAcc) tool(idx int) *chatStreamTool {
	if t, ok := a.tools[idx]; ok {
		return t
	}
	t := &chatStreamTool{}
	a.tools[idx] = t
	a.order = append(a.order, idx)
	return t
}

// flushTools 定稿已拼装的 tool_calls:参数 JSON 解析(坏参数 → EventError,
// 与非流式 Generate 的严格语义一致);定稿后清空拼装器。err 置位 → finish 不发 Done。
func (a *chatStreamAcc) flushTools() []StreamEvent {
	var out []StreamEvent
	for _, idx := range a.order {
		t := a.tools[idx]
		input := map[string]any{}
		if raw := strings.TrimSpace(t.args.String()); raw != "" {
			if err := json.Unmarshal([]byte(raw), &input); err != nil {
				a.err = fmt.Errorf("openai-compat: tool_call %s 参数不是合法 JSON: %w", t.id, err)
				out = append(out, StreamEvent{Kind: EventError, Err: a.err})
				a.tools = map[int]*chatStreamTool{}
				a.order = nil
				return out
			}
		}
		out = append(out, StreamEvent{Kind: EventToolCall, Call: ToolCall{ID: t.id, Name: t.name, Input: input}})
	}
	a.tools = map[int]*chatStreamTool{}
	a.order = nil
	return out
}

// finish 在 [DONE]/EOF 后调用:补发未定稿的 tool_calls + Done;
// err 置位时不再发 Done(Error 后无 Done 契约)。
func (a *chatStreamAcc) finish() []StreamEvent {
	out := a.flushTools()
	if a.err != nil {
		return out
	}
	return append(out, StreamEvent{Kind: EventDone, StopReason: a.stop})
}

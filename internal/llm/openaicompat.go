package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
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

type chatStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatRequest struct {
	Model           string             `json:"model"`
	Messages        []chatMessage      `json:"messages"`
	Tools           []chatTool         `json:"tools,omitempty"`            // 无工具不发字段,少给中转一个出错机会
	MaxTokens       int                `json:"max_tokens,omitempty"`       // 显式配置才发,兼容不认该字段的端点
	ReasoningEffort string             `json:"reasoning_effort,omitempty"` // 显式非空才发,兼容不认该字段的旧中转
	Stream          bool               `json:"stream,omitempty"`           // GenerateStream 才发(#23);非流式不带字段
	StreamOptions   *chatStreamOptions `json:"stream_options,omitempty"`   // 流式请求显式要求末尾附带 usage chunk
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
	if hasJSONValue(out.Error) {
		return Result{Usage: out.Usage.counts()}, decodeChatEnvelopeError(raw, out.Error, resp.Header)
	}
	return out.toResult()
}

// ===== 响应形状(解析从宽:中转的字段形状不稳,#4)=====

type chatResponse struct {
	Error   json.RawMessage `json:"error"` // OpenRouter / GLM 等中转可能在 HTTP 200 JSON 中携带错误信封
	Choices []struct {
		Message struct {
			Content          json.RawMessage `json:"content"`           // string 或 parts 数组(中转怪癖),两种都吃
			ReasoningContent json.RawMessage `json:"reasoning_content"` // DeepSeek / GLM 非流式推理字段
			Reasoning        json.RawMessage `json:"reasoning"`         // OpenRouter 等回落推理字段
			ToolCalls        []struct {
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
	// 非流式推理提取与流式同优先级：reasoning_content 优先，缺省回落 reasoning。
	if reasoning := extractChatText(first.ReasoningContent); reasoning != "" {
		res.Thinking = append(res.Thinking, ThinkingBlock{Text: reasoning})
	} else if reasoning := extractChatText(first.Reasoning); reasoning != "" {
		res.Thinking = append(res.Thinking, ThinkingBlock{Text: reasoning})
	}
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
// DeepSeek 在顶层返回 prompt_cache_hit_tokens 而非 prompt_tokens_details.cached_tokens，
// 作为 Details.Cached 缺失时的回退。
type chatUsage struct {
	PromptTokens         *int `json:"prompt_tokens"`
	CompletionTokens     *int `json:"completion_tokens"`
	PromptCacheHitTokens *int `json:"prompt_cache_hit_tokens"`
	Details              struct {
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
	} else if u.PromptCacheHitTokens != nil {
		out.CacheRead, out.CacheReadKnown = *u.PromptCacheHitTokens, true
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
		for _, p := range parts {
			if p.Text == "" {
				continue
			}
			if sb.Len() > 0 {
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
	if stream {
		req.StreamOptions = &chatStreamOptions{IncludeUsage: true}
	}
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

// hasJSONValue 判断原始 JSON 字段是否非空且非 null。
func hasJSONValue(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

// parseErrorCode 兼容提取整数或字符串形态的 error.code（如 OpenRouter 的 429 与 GLM 的 "1308"/"1261"）。
func parseErrorCode(raw json.RawMessage) (str string, num int, hasNum bool) {
	if !hasJSONValue(raw) {
		return "", 0, false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if n, err := strconv.Atoi(s); err == nil {
			return s, n, true
		}
		return s, 0, false
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return strconv.Itoa(n), n, true
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil && float64(int(f)) == f {
		n = int(f)
		return strconv.Itoa(n), n, true
	}
	return strings.TrimSpace(string(raw)), 0, false
}

type parsedChatError struct {
	displayMsg  string // 面向用户的展示文案（允许回退截断原文）
	semanticMsg string // 仅来自 error.message 或纯字符串 "error":"..."，绝不含 error.metadata 原文
	errType     string
	codeStr     string
	codeNum     int
	hasCodeNum  bool
}

// parseChatErrorField 宽容解码 error 字段，同时严格区分展示文案（displayMsg）
// 与语义文案（semanticMsg）：对象缺少 message 时 displayMsg 回退截断原文以便定位，
// 但 semanticMsg 保持为空，绝不让 error.metadata 原文渗入限流/额度/超窗分类。
func parseChatErrorField(errField json.RawMessage) parsedChatError {
	var obj struct {
		Message string          `json:"message"`
		Type    string          `json:"type"`
		Code    json.RawMessage `json:"code"`
	}
	if err := json.Unmarshal(errField, &obj); err == nil {
		codeStr, codeNum, hasCodeNum := parseErrorCode(obj.Code)
		errType := strings.TrimSpace(obj.Type)
		semMsg := strings.TrimSpace(obj.Message)
		dispMsg := semMsg
		if errType != "" && dispMsg != "" {
			dispMsg = errType + ": " + dispMsg
		} else if dispMsg == "" && errType != "" {
			dispMsg = errType
		} else if dispMsg == "" && codeStr != "" {
			dispMsg = "code " + codeStr
		}
		if dispMsg == "" {
			trimmed := strings.TrimSpace(string(errField))
			if len(trimmed) > 500 {
				trimmed = textcut.Cut(trimmed, 500)
			}
			dispMsg = trimmed
		}
		return parsedChatError{
			displayMsg:  dispMsg,
			semanticMsg: semMsg,
			errType:     errType,
			codeStr:     codeStr,
			codeNum:     codeNum,
			hasCodeNum:  hasCodeNum,
		}
	}
	var s string
	if err := json.Unmarshal(errField, &s); err == nil {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return parsedChatError{displayMsg: trimmed, semanticMsg: trimmed}
		}
	}
	trimmed := strings.TrimSpace(string(errField))
	if len(trimmed) > 500 {
		trimmed = textcut.Cut(trimmed, 500)
	}
	return parsedChatError{displayMsg: trimmed}
}

// classifyEnvelopeStatus 将 HTTP 200 信封内的错误码/类型/语义文案映射到等价 HTTP 状态码，
// 让 retry.go 的 plan() 与 overflow.go 的 IsContextOverflow() 准确分类；
// 仅依据结构化 (codeNum, errType, codeStr, semanticMsg)，绝不扫描外层或 metadata 原文。
func classifyEnvelopeStatus(p parsedChatError) int {
	if p.hasCodeNum {
		switch {
		case p.codeNum >= 400 && p.codeNum <= 599:
			return p.codeNum
		case p.codeNum == 1261:
			return http.StatusBadRequest
		case p.codeNum == 1308:
			return http.StatusTooManyRequests
		case p.codeNum == 1305:
			return 529
		}
	}
	switch strings.ToLower(p.errType) {
	case "overloaded_error":
		return 529
	case "rate_limit_error", "insufficient_quota":
		return http.StatusTooManyRequests
	case "server_error", "api_error":
		return http.StatusBadGateway
	case "invalid_request_error", "context_length_exceeded":
		return http.StatusBadRequest
	case "authentication_error":
		return http.StatusUnauthorized
	case "permission_error":
		return http.StatusForbidden
	}
	switch strings.ToLower(p.codeStr) {
	case "rate_limit_exceeded", "insufficient_quota":
		return http.StatusTooManyRequests
	case "context_length_exceeded":
		return http.StatusBadRequest
	case "server_error":
		return http.StatusBadGateway
	}
	if quotaSignal.MatchString(p.semanticMsg) || quotaSignal.MatchString(p.errType) || quotaSignal.MatchString(p.codeStr) {
		return http.StatusTooManyRequests
	}
	if matchesOverflowSignal(p.semanticMsg) || matchesOverflowSignal(p.errType) || matchesOverflowSignal(p.codeStr) {
		return http.StatusBadRequest
	}
	return 0
}

// decodeNormalizedErrorSignals 对完整错误体执行 JSON 解码（还原 \uXXXX 转义并去除首尾空白）
// 与归一化分类，避免 >8 KiB 截断或空白/Unicode 转义丢失 1308/1261/rate_limit_exceeded；
// 当存在结构化 {"error": ...} 信封时，仅基于解码后的 (semanticMsg, errType, codeStr, codeNum)
// 判定，绝不让外层 metadata 或仅含 metadata 的 error 对象污染限流/额度/超窗结果。
func decodeNormalizedErrorSignals(body []byte) (quota, overflow, rateLimited bool) {
	fullBody := string(body)
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	hasErrorField := json.Unmarshal(body, &envelope) == nil && hasJSONValue(envelope.Error)
	if !hasErrorField {
		rateLimited = rateLimitTokenSignal.MatchString(fullBody)
		quota = quotaSignal.MatchString(fullBody)
		if strictOverflowSignal.MatchString(fullBody) {
			overflow = true
		} else if !rateLimited {
			overflow = matchesOverflowSignal(fullBody)
		}
		return quota, overflow, rateLimited
	}

	p := parseChatErrorField(envelope.Error)
	lowerType := strings.ToLower(p.errType)
	lowerCode := strings.ToLower(p.codeStr)

	rateLimited = lowerType == "rate_limit_error" ||
		lowerCode == "rate_limit_exceeded" ||
		rateLimitTokenSignal.MatchString(p.errType) ||
		rateLimitTokenSignal.MatchString(p.codeStr) ||
		rateLimitTokenSignal.MatchString(p.semanticMsg)

	quota = (p.hasCodeNum && p.codeNum == 1308) ||
		lowerType == "insufficient_quota" ||
		lowerCode == "insufficient_quota" ||
		quotaSignal.MatchString(p.semanticMsg) ||
		quotaSignal.MatchString(p.codeStr) ||
		quotaSignal.MatchString(p.errType)

	if (p.hasCodeNum && p.codeNum == 1261) ||
		lowerCode == "context_length_exceeded" ||
		lowerType == "context_length_exceeded" ||
		strictOverflowSignal.MatchString(p.semanticMsg) ||
		strictOverflowSignal.MatchString(p.errType) ||
		strictOverflowSignal.MatchString(p.codeStr) {
		overflow = true
	} else if !rateLimited {
		overflow = matchesOverflowSignal(p.semanticMsg) || matchesOverflowSignal(p.errType) || matchesOverflowSignal(p.codeStr)
	}
	return quota, overflow, rateLimited
}

// decodeChatEnvelopeError 解码 HTTP 200 JSON / SSE 中的 {"error": ...} 信封。
// 保留原始 body 与响应头供 retry.go 与 overflow.go 判定额度、超窗及 Retry-After/x-should-retry。
func decodeChatEnvelopeError(rawBody []byte, errField json.RawMessage, header http.Header) error {
	p := parseChatErrorField(errField)
	if status := classifyEnvelopeStatus(p); status != 0 {
		return NewStatusError(status, rawBody, fmt.Sprintf("openai-compat: HTTP %d: %s", status, p.displayMsg), header)
	}
	return fmt.Errorf("openai-compat: %s", p.displayMsg)
}

// decodeChatError 提取错误信息:标准信封 {"error":{"message":...}} 优先,
// 拿不到就回退原始 body 截断——中转的 404/HTML 页面也进错误,不是 panic(#4)。
// 返回 StatusError:文案不变,另带状态码、响应体与服务端等待提示供重试判定(#63)。
func decodeChatError(resp *http.Response, body []byte) error {
	status := resp.StatusCode
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	msg := ""
	if err := json.Unmarshal(body, &envelope); err == nil && hasJSONValue(envelope.Error) {
		msg = parseChatErrorField(envelope.Error).displayMsg
	} else {
		trimmed := strings.TrimSpace(string(body))
		if len(trimmed) > 500 {
			trimmed = textcut.Cut(trimmed, 500)
		}
		msg = trimmed
	}
	return NewStatusError(status, body, fmt.Sprintf("openai-compat: HTTP %d: %s", status, msg), resp.Header)
}

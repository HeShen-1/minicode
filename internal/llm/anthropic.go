package llm

import (
	"context"
	"encoding/json"
	"iter"
	"os"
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

const (
	defaultMaxTokens      = 8192  // 单次生成上限(兼顾大文件写入与长 diff;可由 [agent].max_tokens 覆盖)
	defaultThinkingBudget = 2048  // thinking 开启时的默认程度
	maxThinkingBudget     = 32768 // 程度上限(只校验形状,与生成上限脱钩)
)

// thinkingFromOpts 把 opts 的 thinking 约定键转成 SDK 参数。
// 默认显式关:GLM 中转默认开 thinking(#4 实测:吃光 max_tokens、延迟近半),
// 不显式发 disabled 就等于烧钱。opts["thinking"]=true 显式开;
// opts["thinking_budget"] 覆盖程度(effort 五档的内部形状),越界(非
// [1024, maxThinkingBudget))回落默认。程度与 max_tokens 无 coupling:
// 选 effort 不改生成上限、不改上下文窗口。
func thinkingFromOpts(opts map[string]any) anthropic.ThinkingConfigParamUnion {
	on := false
	if v, ok := opts["thinking"].(bool); ok {
		on = v
	}
	if !on {
		return anthropic.ThinkingConfigParamUnion{OfDisabled: &anthropic.ThinkingConfigDisabledParam{}}
	}
	budget := int64(defaultThinkingBudget)
	if v, ok := opts["thinking_budget"].(int); ok {
		budget = int64(v)
	}
	if budget < 1024 || budget > maxThinkingBudget {
		budget = defaultThinkingBudget
	}
	return anthropic.ThinkingConfigParamUnion{OfEnabled: &anthropic.ThinkingConfigEnabledParam{BudgetTokens: budget}}
}

// 两个构造函数都关掉 SDK 自带重试(默认 2 次):重试统一由 retry.go 的装饰器管,
// 否则两套策略叠加——一次「重试」背后是 SDK 的三次尝试,退避节奏与可见性都对不上。
func NewAnthropic(model string) *AnthropicModel {
	return newAnthropic(model, "", "")
}

// NewAnthropicWithBaseURL 显式指定 base URL(多中转/本地网关场景,#15 路由)。
// 密钥仍走环境(ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY),永不落盘。
func NewAnthropicWithBaseURL(model, baseURL string) *AnthropicModel {
	return newAnthropic(model, baseURL, "")
}

func newAnthropic(model, baseURL, apiKeyEnv string) *AnthropicModel {
	opts := []option.RequestOption{option.WithMaxRetries(0), option.WithMiddleware(captureMiddleware)}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	// 显式按优先级解析环境凭据，避免同时设置了 ANTHROPIC_API_KEY 与 ANTHROPIC_AUTH_TOKEN 时
	// 触发 SDK 默认 environmentCredential 的 log.Println 污染交互终端；
	// 同时在凭据之后重放 ANTHROPIC_CUSTOM_HEADERS，维持 SDK 原生优先级，不覆盖中转自定义 Authorization 头。
	if cred := resolveAnthropicCredential(apiKeyEnv); cred != nil {
		opts = append(opts, cred)
		opts = append(opts, anthropicCustomHeaderOpts()...)
	}
	return &AnthropicModel{client: anthropic.NewClient(opts...), model: model}
}

func anthropicCustomHeaderOpts() []option.RequestOption {
	raw, ok := os.LookupEnv("ANTHROPIC_CUSTOM_HEADERS")
	if !ok || raw == "" {
		return nil
	}
	var opts []option.RequestOption
	for _, line := range strings.Split(raw, "\n") {
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		if key == "" {
			continue
		}
		opts = append(opts, option.WithHeader(key, strings.TrimSpace(line[colon+1:])))
	}
	return opts
}

func resolveAnthropicCredential(apiKeyEnv string) option.RequestOption {
	if apiKeyEnv != "" {
		if v := os.Getenv(apiKeyEnv); v != "" {
			if apiKeyEnv == "ANTHROPIC_AUTH_TOKEN" {
				return option.WithAuthToken(v)
			}
			return option.WithAPIKey(v)
		}
	}
	if v := os.Getenv("ANTHROPIC_API_KEY"); v != "" {
		return option.WithAPIKey(v)
	}
	if v := os.Getenv("ANTHROPIC_AUTH_TOKEN"); v != "" {
		return option.WithAuthToken(v)
	}
	return nil
}

func (m *AnthropicModel) Generate(ctx context.Context, system string, tis []ToolInfo, msgs []Message, opts map[string]any) (Result, error) {
	if err := checkOptions("anthropic", opts); err != nil {
		return Result{}, err
	}
	params := m.buildParams(system, tis, msgs, opts)
	resp, err := m.client.Messages.New(ctx, params)
	if err != nil {
		return Result{}, err
	}

	var res Result
	res.Usage = anthropicUsage(resp.Usage)
	res.StopReason = string(resp.StopReason)
	var texts []string
	for _, block := range resp.Content {
		switch v := block.AsAny().(type) {
		case anthropic.ThinkingBlock:
			if v.Thinking != "" || v.Signature != "" {
				res.Thinking = append(res.Thinking, ThinkingBlock{Text: v.Thinking, Signature: v.Signature})
			}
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

// buildParams 是 Generate 与 GenerateStream 共用的请求构造:同一形状的
// model / max_tokens / system / tools / thinking(#23 流式与非流式必须同形状,
// 差异只有 stream:true,由 SDK 的 NewStreaming 自动附加)。
func (m *AnthropicModel) buildParams(system string, tis []ToolInfo, msgs []Message, opts map[string]any) anthropic.MessageNewParams {
	maxTokens := int64(defaultMaxTokens)
	if v, ok := opts["max_tokens"].(int); ok && v > 0 {
		maxTokens = int64(v) // 逃生舱覆盖;effort 不写此键(思考程度与生成上限无关)
	}
	thinking := thinkingFromOpts(opts)
	// Anthropic Messages API 要求启用手动 thinking 时 max_tokens 严格大于 thinking.budget_tokens；
	// 不足时把思考预算叠加到回复上限之上，既守住协议约束又保留完整回复余量。
	if thinking.OfEnabled != nil && maxTokens <= thinking.OfEnabled.BudgetTokens {
		maxTokens += thinking.OfEnabled.BudgetTokens
	}
	promptCache := promptCacheEnabled(opts)
	sysBlock := anthropic.TextBlockParam{Text: system}
	if promptCache && system != "" {
		sysBlock.CacheControl = anthropic.NewCacheControlEphemeralParam()
	}
	sdkMsgs := toSDKMessages(msgs)
	if promptCache {
		markLastUserCacheControl(sdkMsgs)
	}
	params := anthropic.MessageNewParams{
		Model:     m.model,
		MaxTokens: maxTokens,
		System:    []anthropic.TextBlockParam{sysBlock},
		Messages:  sdkMsgs,
		Thinking:  thinking,
	}
	for i, ti := range tis {
		tp := &anthropic.ToolParam{
			Name:        ti.Name,
			Description: anthropic.String(ti.Description),
			InputSchema: anthropic.ToolInputSchemaParam{
				Properties: ti.properties(),
				Required:   ti.Required,
			},
		}
		// 最后一个工具定义打缓存断点:覆盖静态 system + tools 前缀
		if promptCache && i == len(tis)-1 {
			tp.CacheControl = anthropic.NewCacheControlEphemeralParam()
		}
		params.Tools = append(params.Tools, anthropic.ToolUnionParam{OfTool: tp})
	}
	return params
}

// promptCacheEnabled 读取 opts["prompt_cache"] 开关:缺省开,显式 false 关闭
// (兼容不支持 cache_control 的老中转)。
func promptCacheEnabled(opts map[string]any) bool {
	if v, ok := opts["prompt_cache"].(bool); ok {
		return v
	}
	return true
}

// markLastUserCacheControl 给最后一条 user 消息的最后一个可缓存内容块打 ephemeral 断点,
// 让多轮 agent loop 的历史前缀得以命中服务端 KV 缓存。
func markLastUserCacheControl(msgs []anthropic.MessageParam) {
	for i := len(msgs) - 1; i >= 0; i-- {
		u := msgs[i].OfUser
		if u == nil || len(u.Content) == 0 {
			continue
		}
		for j := len(u.Content) - 1; j >= 0; j-- {
			b := &u.Content[j]
			cc := anthropic.NewCacheControlEphemeralParam()
			switch {
			case b.OfText != nil:
				b.OfText.CacheControl = cc
				return
			case b.OfToolResult != nil:
				b.OfToolResult.CacheControl = cc
				return
			case b.OfImage != nil:
				b.OfImage.CacheControl = cc
				return
			}
		}
	}
}

// GenerateStream 同 Generate 的参数与请求形状(含 opts 逃生舱),走 SSE:
// message_start → content_block_* → message_delta → message_stop。
// 请求级失败走返回值 error;流中途失败走 EventError 事件(之后不再有 Done)。
func (m *AnthropicModel) GenerateStream(ctx context.Context, system string, tis []ToolInfo, msgs []Message, opts map[string]any) (iter.Seq[StreamEvent], error) {
	if err := checkOptions("anthropic", opts); err != nil {
		return nil, err
	}
	params := m.buildParams(system, tis, msgs, opts)
	stream := m.client.Messages.NewStreaming(ctx, params)
	if err := stream.Err(); err != nil {
		return nil, err
	}
	return func(yield func(StreamEvent) bool) {
		defer stream.Close()
		acc := &anthropicStreamAcc{
			tools:    map[int64]*anthropicToolAcc{},
			thinking: map[int64]*anthropicThinkingAcc{},
		}
		for stream.Next() {
			for _, ev := range acc.consume(stream.Current()) {
				if !yield(ev) {
					return
				}
			}
		}
		if err := stream.Err(); err != nil {
			if acc.usageSeen && !acc.usageEmitted && !yield(StreamEvent{Kind: EventUsage, Usage: acc.usage}) {
				return
			}
			yield(StreamEvent{Kind: EventError, Err: err})
			return
		}
		for _, ev := range acc.finish() {
			yield(ev)
		}
	}, nil
}

// anthropicToolAcc 在流内拼装一个 tool_use 块:start 给 id/name,
// input_json_delta 逐段追加参数 JSON,content_block_stop 时解析成完整 ToolCall。
// 参数 JSON 解析失败按非流式同款宽容(空 map):工具拿空参跑一次并失败,
// 是世界新状态,不炸整个流;id 不做前缀校验(#4 中转吐 call_* 风格),原样回传。
type anthropicToolAcc struct {
	id, name string
	json     strings.Builder
}

// anthropicThinkingAcc 在流内拼装一个 thinking 块(正文 + 签名),
// content_block_stop 时定稿发射 EventThinking,供多轮工具调用原样回传。
type anthropicThinkingAcc struct {
	text      strings.Builder
	signature strings.Builder
}

// anthropicStreamAcc 是 SSE → StreamEvent 的翻译状态机:consume 逐事件翻译,
// finish 在流正常结束时补发兜底 Usage + Done。usage 口径 = input+output(#4)。
type anthropicStreamAcc struct {
	tools        map[int64]*anthropicToolAcc
	thinking     map[int64]*anthropicThinkingAcc
	usage        Usage
	baseInput    int // message_start/delta 的 input_tokens(不含 cache),与 cache 字段合成 Usage.Input
	usageSeen    bool
	usageEmitted bool
	stop         string
}

// consume 翻译一个 SDK 事件,返回待发射事件(0..n 个)。
func (a *anthropicStreamAcc) consume(ev anthropic.MessageStreamEventUnion) []StreamEvent {
	switch v := ev.AsAny().(type) {
	case anthropic.MessageStartEvent:
		a.usage = anthropicUsage(v.Message.Usage)
		a.baseInput = int(v.Message.Usage.InputTokens)
		a.usageSeen = a.usage != (Usage{})
	case anthropic.ContentBlockStartEvent:
		switch cb := v.ContentBlock.AsAny().(type) {
		case anthropic.ToolUseBlock:
			a.tools[v.Index] = &anthropicToolAcc{id: cb.ID, name: cb.Name}
		case anthropic.ThinkingBlock:
			acc := &anthropicThinkingAcc{}
			acc.text.WriteString(cb.Thinking)
			acc.signature.WriteString(cb.Signature)
			a.thinking[v.Index] = acc
			if cb.Thinking != "" {
				return []StreamEvent{{Kind: EventThinkingDelta, Text: cb.Thinking}}
			}
		}
	case anthropic.ContentBlockDeltaEvent:
		switch d := v.Delta.AsAny().(type) {
		case anthropic.TextDelta:
			return []StreamEvent{{Kind: EventTextDelta, Text: d.Text}}
		case anthropic.ThinkingDelta:
			if acc := a.thinking[v.Index]; acc != nil {
				acc.text.WriteString(d.Thinking)
			}
			return []StreamEvent{{Kind: EventThinkingDelta, Text: d.Thinking}}
		case anthropic.SignatureDelta:
			if acc := a.thinking[v.Index]; acc != nil {
				acc.signature.WriteString(d.Signature)
			}
		case anthropic.InputJSONDelta:
			if acc := a.tools[v.Index]; acc != nil {
				acc.json.WriteString(d.PartialJSON)
			}
		}
	case anthropic.ContentBlockStopEvent:
		if acc := a.thinking[v.Index]; acc != nil {
			delete(a.thinking, v.Index)
			txt, sig := acc.text.String(), acc.signature.String()
			if txt != "" || sig != "" {
				return []StreamEvent{{Kind: EventThinking, Thinking: ThinkingBlock{Text: txt, Signature: sig}}}
			}
		}
		if acc := a.tools[v.Index]; acc != nil {
			delete(a.tools, v.Index)
			input := map[string]any{}
			if raw := strings.TrimSpace(acc.json.String()); raw != "" && raw != "null" {
				if err := json.Unmarshal([]byte(raw), &input); err != nil {
					input = map[string]any{}
				}
			}
			return []StreamEvent{{Kind: EventToolCall, Call: ToolCall{ID: acc.id, Name: acc.name, Input: input}}}
		}
	case anthropic.MessageDeltaEvent:
		// delta 只更新实际报告的字段，不能因缺席抹掉 start 的计数。
		before := a.usage
		u := v.Usage
		if u.JSON.InputTokens.Valid() {
			a.baseInput, a.usage.InputKnown = int(u.InputTokens), true
		}
		if u.JSON.CacheReadInputTokens.Valid() {
			a.usage.CacheRead, a.usage.CacheReadKnown = int(u.CacheReadInputTokens), true
		}
		if u.JSON.CacheCreationInputTokens.Valid() {
			a.usage.CacheCreation, a.usage.CacheCreationKnown = int(u.CacheCreationInputTokens), true
		}
		if u.JSON.OutputTokens.Valid() {
			a.usage.Output, a.usage.OutputKnown = int(u.OutputTokens), true
		}
		a.usage.Input = a.baseInput + a.usage.CacheRead + a.usage.CacheCreation
		changed := before != a.usage
		a.usageSeen = true
		a.stop = string(v.Delta.StopReason)
		if !a.usageEmitted || changed {
			a.usageEmitted = true
			return []StreamEvent{{Kind: EventUsage, Usage: a.usage}}
		}
	}
	return nil
}

// finish 在流正常结束时补发:兜底 Usage(message_delta 从未携带 usage 时)+ Done。
func (a *anthropicStreamAcc) finish() []StreamEvent {
	var out []StreamEvent
	if a.usageSeen && !a.usageEmitted {
		out = append(out, StreamEvent{Kind: EventUsage, Usage: a.usage})
	}
	out = append(out, StreamEvent{Kind: EventDone, StopReason: a.stop})
	return out
}

// toSDKMessages 把 IR 历史转成 SDK 参数:assistant 的 tool_call →
// NewToolUseBlock;我们的 tool_result → NewToolResultBlock(ID 必须与
// tool_call 对应,且全部结果放同一条 user 消息——API 要求)。
// image 块(#64):user 消息里 → 独立 image 块;紧跟 tool_result 的 image
// (read_file 读图)→ 内嵌进该 tool_result 的 content(GLM 中转实测透传,#64 评论 2)。
func toSDKMessages(msgs []Message) []anthropic.MessageParam {
	out := make([]anthropic.MessageParam, 0, len(msgs))
	for _, m := range msgs {
		var blocks []anthropic.ContentBlockParamUnion
		for i, b := range m.Blocks {
			switch b.Type {
			case BlockThinking:
				// Anthropic 多轮工具调用要求带签名的 thinking 块原样回传;无签名时省略以防协议拒收
				if b.Signature != "" {
					blocks = append(blocks, anthropic.NewThinkingBlock(b.Signature, b.Text))
				}
			case BlockText:
				blocks = append(blocks, anthropic.NewTextBlock(b.Text))
			case BlockImage:
				// ID 非空的 image 是前一 tool_result 的附属图,已内嵌进该结果
				if b.ID != "" && i > 0 && m.Blocks[i-1].Type == BlockToolResult {
					continue
				}
				blocks = append(blocks, imageBlockParam(b.Image))
			case BlockToolCall:
				blocks = append(blocks, anthropic.NewToolUseBlock(b.ID, b.Input, b.Name))
			case BlockToolResult:
				tr := anthropic.ToolResultBlockParam{
					ToolUseID: b.ID,
					Content:   []anthropic.ToolResultBlockParamContentUnion{{OfText: &anthropic.TextBlockParam{Text: b.Text}}},
					IsError:   anthropic.Bool(b.IsError),
				}
				// 紧随其后、ID 相同的 image 块(read_file 读图)内嵌进本结果
				for j := i + 1; j < len(m.Blocks) && m.Blocks[j].Type == BlockImage && m.Blocks[j].ID == b.ID; j++ {
					tr.Content = append(tr.Content, anthropic.ToolResultBlockParamContentUnion{OfImage: imageSourceParam(m.Blocks[j].Image)})
				}
				blocks = append(blocks, anthropic.ContentBlockParamUnion{OfToolResult: &tr})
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

// imageSourceParam → ImageBlockParam(source=base64)。MIME 原样透传:
// 进 IR 之前 attach 已把 SVG 等协议不收的格式转成 PNG(GLM 1210,#64)。
func imageSourceParam(img *ImageData) *anthropic.ImageBlockParam {
	return &anthropic.ImageBlockParam{
		Source: anthropic.ImageBlockParamSourceUnion{OfBase64: &anthropic.Base64ImageSourceParam{
			MediaType: anthropic.Base64ImageSourceMediaType(img.MIME),
			Data:      img.Base64,
		}},
	}
}

func imageBlockParam(img *ImageData) anthropic.ContentBlockParamUnion {
	return anthropic.ContentBlockParamUnion{OfImage: imageSourceParam(img)}
}

func anthropicUsage(u anthropic.Usage) Usage {
	return Usage{
		Input: int(u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens), Output: int(u.OutputTokens),
		CacheRead: int(u.CacheReadInputTokens), CacheCreation: int(u.CacheCreationInputTokens),
		InputKnown: u.JSON.InputTokens.Valid(), OutputKnown: u.JSON.OutputTokens.Valid(),
		CacheReadKnown: u.JSON.CacheReadInputTokens.Valid(), CacheCreationKnown: u.JSON.CacheCreationInputTokens.Valid(),
	}
}

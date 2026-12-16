// Package llm 是 provider 抽象层:统一中间表示(IR)+ 窄接口。
// 形状照抄 crush/fantasy 的经验(#2 决议):窄方法面;流式与
// ProviderOptions 逃生舱留给 #9/#11 再长。
// agent 和 tools 只认这里的类型,永不 import 具体 SDK——
// 这条边界让 #9(多 provider)能无痛加 OpenAI 兼容适配器。
package llm

import (
	"context"
	"fmt"
	"iter"
)

// Block 类型:历史里住着四种内容块(文本 / 思考 / 工具调用 / 工具结果 / 图片)。
const (
	BlockText       = "text"        // 普通文本
	BlockThinking   = "thinking"    // 模型思考块(含签名,多轮工具调用原样回传以保推理链)
	BlockToolCall   = "tool_call"   // 模型发起的工具调用
	BlockToolResult = "tool_result" // 我们执行后的回传,ID 必须对应
	BlockImage      = "image"       // 图片附件(#64):载荷在 Image 字段;Text 放占位文案
)

// ImageData 是一张待送模型的图片(#64):MIME + base64 原文,不在此处解码——
// 缩放/转码由 internal/attach 在进 IR 之前做完,适配器只负责按协议摆位置。
// 尺寸与名字只服务占位文案与日志,模型不收。
type ImageData struct {
	MIME   string `json:"mime"`   // image/jpeg | image/png | image/gif | image/webp
	Base64 string `json:"base64"` // 文件字节原文的 base64
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Name   string `json:"name"` // 来源文件名,占位文案用
}

type Block struct {
	Type      string         `json:"type"`
	Text      string         `json:"text,omitempty"`      // text / thinking / tool_result 的内容
	Signature string         `json:"signature,omitempty"` // thinking 块的协议签名(Anthropic 多轮回传必需)
	ID        string         `json:"id,omitempty"`        // tool_call 的 id;tool_result 回填同一个
	Name      string         `json:"name,omitempty"`      // 工具名
	Input     map[string]any `json:"input,omitempty"`     // 工具调用参数
	IsError   bool           `json:"is_error,omitempty"`  // tool_result:错误标记
	Image     *ImageData     `json:"image,omitempty"`     // Type=image 时的载荷;其余类型为 nil
}

type Message struct {
	Role   string  `json:"role"` // "user" / "assistant"
	Blocks []Block `json:"blocks"`
}

// Usage 带 JSON 标签:session 事件流(#16)直接内嵌它,jq 可读。
//
// Input 是「总 prompt tokens」口径(#39):Anthropic = input_tokens +
// cache_read_input_tokens + cache_creation_input_tokens;OpenAI-compat =
// prompt_tokens(cached 是它的子集,只填 CacheRead,不重复加)。缓存字段
// omitempty:旧 JSONL 无这两列时正常读出零值。
// 缓存读写已包含在 Input，不能再加一次。Known 区分协议明确的零与缺失，
// 老记录未带标志时非零计数仍可用。CacheCreation 即审计的 CacheWrite。
type Usage struct {
	InputKnown         bool `json:"input_known,omitempty"`
	OutputKnown        bool `json:"output_known,omitempty"`
	CacheReadKnown     bool `json:"cache_read_known,omitempty"`
	CacheCreationKnown bool `json:"cache_creation_known,omitempty"`
	Input              int  `json:"input"`
	Output             int  `json:"output"`
	CacheRead          int  `json:"cache_read,omitempty"`
	CacheCreation      int  `json:"cache_creation,omitempty"`
}

type ToolCall struct {
	ID    string
	Name  string
	Input map[string]any
}

// ThinkingBlock 是一段完整的模型思考块(正文 + 签名),供多轮工具调用回传。
type ThinkingBlock struct {
	Text      string
	Signature string
}

// Result 是一次生成的非流式产出:文本 + 思考块 + 工具调用 + 消耗 + 停止原因。
// 流式路径(#23)把它逐事件重建:TextDelta 累成 Text、Thinking/ToolCall 追加、Usage 覆盖、Done 填 StopReason。
type Result struct {
	Text       string
	Thinking   []ThinkingBlock
	ToolCalls  []ToolCall
	Usage      Usage
	StopReason string
}

// IsMaxTokensStop 报告本次生成是否因撞到单次输出上限而被截断
// (Anthropic: "max_tokens"; OpenAI-compat: "length")。
func IsMaxTokensStop(reason string) bool {
	return reason == "max_tokens" || reason == "length"
}

// 流式事件 Kind(stream event 的判别字段,密封联合的信封):
// 每个 Kind 只填自己的字段,其余保持零值—— IR Block 的 Type 判别同款风格。
const (
	EventTextDelta     = "text_delta"     // Text:正文增量(打字机渲染单位)
	EventThinkingDelta = "thinking_delta" // Text:思考增量(REPL 只渲染占位,不展开;thinking 默认关,#18)
	EventThinking      = "thinking"       // Thinking:完整思考块(正文+签名,block stop 时定稿供多轮回传)
	EventToolCall      = "tool_call"      // Call:完整工具调用(input 已拼装解析,形状同 Generate 的 ToolCalls[])
	EventUsage         = "usage"          // Usage:累计用量;同一流内可出现多次,消费方以最后一次为准
	EventDone          = "done"           // StopReason:provider 原文(end_turn / tool_use / stop / tool_calls / ...),不归一
	EventError         = "error"          // Err:流中途失败;此后事件流终止,不再有 Done
)

// StreamEvent 是 GenerateStream 事件流的单一事件。Kind 判别 + 每种 Kind
// 只填对应字段,比 interface{} 信封少一层断言,JSON 可序列化(调试/session 流可内嵌)。
type StreamEvent struct {
	Kind       string        // Event* 常量之一
	Text       string        // text_delta / thinking_delta 的载荷
	Thinking   ThinkingBlock // thinking:完整思考块(含签名)
	Call       ToolCall      // tool_call:完整调用(id 原样回传,含中转的 call_* 风格,#4)
	Usage      Usage         // usage:累计口径 input+output(#4)
	StopReason string        // done:provider 原文,不归一
	Err        error         // error:流中途失败
}

// ToolInfo 是工具的"说明书"(tools.Tool 的传输形态)。
type ToolInfo struct {
	Name        string
	Description string
	Properties  map[string]any
	Required    []string
}

// LanguageModel 是唯一的窄接口:一次生成,进 IR 出 IR。
// opts 是 ProviderOptions 逃生舱(fantasy 模式,#18):协议私有参数不进统一形状,
// 按约定键名透传给适配器;nil = 全默认(各适配器自行决定默认值)。
// 约定键:anthropic 适配器 "thinking"(bool,默认 false=显式关)。
// 未知键忽略；显式开启适配器无法表达的推理或缓存选项时报错。
//
// GenerateStream 是 #23 的流式版本,与 Generate 同参数、同请求形状(含 opts 逃生舱);
// 请求级失败(建连/鉴权/取消)走返回值 error,流中途失败走 EventError 事件
// (iter.Seq 无法在流中途返回 error)。事件 Kind 语义见 StreamEvent。
type LanguageModel interface {
	Generate(ctx context.Context, system string, tools []ToolInfo, messages []Message, opts map[string]any) (Result, error)
	GenerateStream(ctx context.Context, system string, tools []ToolInfo, messages []Message, opts map[string]any) (iter.Seq[StreamEvent], error)
}

// 无参数工具的 properties 也必须是对象，不能发 null。
func (t ToolInfo) properties() map[string]any {
	if t.Properties == nil {
		return map[string]any{}
	}
	return t.Properties
}

func checkOptions(protocol string, opts map[string]any) error {
	keys := []string{"reasoning", "reasoning_effort"}
	if protocol == "openai-compat" {
		keys = []string{"reasoning", "thinking", "thinking_budget", "prompt_cache"}
	}
	for _, k := range keys {
		if v := opts[k]; v != nil && v != false && v != "" && v != 0 {
			return fmt.Errorf("%s: 不支持选项 %s，请关闭该选项或更换协议", protocol, k)
		}
	}
	if protocol == "openai-compat" {
		if v, exists := opts["reasoning_effort"]; exists && v != nil {
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("openai-compat: 选项 reasoning_effort 必须为字符串 (low|medium|high)，收到 %T", v)
			}
			switch s {
			case "", "low", "medium", "high":
			default:
				return fmt.Errorf("openai-compat: 非法 reasoning_effort 值 %q（仅支持 low|medium|high）", s)
			}
		}
	}
	return nil
}

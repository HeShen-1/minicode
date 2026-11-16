// Package llm 是 provider 抽象层:统一中间表示(IR)+ 窄接口。
// 形状照抄 crush/fantasy 的经验(#2 决议):窄方法面;流式与
// ProviderOptions 逃生舱留给 #9/#11 再长。
// agent 和 tools 只认这里的类型,永不 import 具体 SDK——
// 这条边界让 #9(多 provider)能无痛加 OpenAI 兼容适配器。
package llm

import "context"

// Block 类型:历史里住着三种东西(Python _render 的发现)。
const (
	BlockText       = "text"        // 普通文本
	BlockToolCall   = "tool_call"   // 模型发起的工具调用
	BlockToolResult = "tool_result" // 我们执行后的回传,ID 必须对应
)

type Block struct {
	Type    string
	Text    string         // text / tool_result 的内容
	ID      string         // tool_call 的 id;tool_result 回填同一个
	Name    string         // 工具名
	Input   map[string]any // 工具调用参数
	IsError bool           // tool_result:错误标记
}

type Message struct {
	Role   string // "user" / "assistant"
	Blocks []Block
}

type Usage struct{ Input, Output int }

type ToolCall struct {
	ID    string
	Name  string
	Input map[string]any
}

// Result 是一次生成的全部产出:文本 + 工具调用 + 消耗。
type Result struct {
	Text      string
	ToolCalls []ToolCall
	Usage     Usage
}

// ToolInfo 是工具的"说明书"(tools.Tool 的传输形态)。
type ToolInfo struct {
	Name        string
	Description string
	Properties  map[string]any
	Required    []string
}

// LanguageModel 是唯一的窄接口:一次生成,进 IR 出 IR。
type LanguageModel interface {
	Generate(ctx context.Context, system string, tools []ToolInfo, messages []Message) (Result, error)
}

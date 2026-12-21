package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// capturedChat 是假 OpenAI 兼容端点捕获的一次请求:协议形状断言的原料。
type capturedChat struct {
	Path string
	Auth string
	Raw  string // 原始请求体(字节级断言用,#64)
	Body map[string]any
}

// newFakeOpenAI 起一个 /chat/completions 假端点:抓请求、回固定响应。
func newFakeOpenAI(t *testing.T, response string) (*httptest.Server, *capturedChat) {
	t.Helper()
	cap := &capturedChat{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		cap.Path = r.URL.Path
		cap.Auth = r.Header.Get("Authorization")
		cap.Raw = string(raw)
		_ = json.Unmarshal(raw, &cap.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

// textResponse 是最小合法 chat.completion 文本响应。
const textResponse = `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"deepseek-chat",
	"choices":[{"index":0,"message":{"role":"assistant","content":"你好,河里见"},"finish_reason":"stop"}],
	"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`

// 文本全链路:system+user 文本进 → 请求形状(model/系统消息/用户消息)对;
// 响应 → IR Result(text + usage),tool_calls 为空。密钥只以环境变量名进配置,
// 值通过 Authorization: Bearer 到达端点。
func TestOpenAICompatTextRoundtrip(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	t.Setenv("TEST_OPENAI_KEY", "sk-test-value")

	m := NewOpenAICompat("deepseek-chat", srv.URL, "TEST_OPENAI_KEY")
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "打个招呼"}}}}
	res, err := m.Generate(context.Background(), "你是终端里的编程助手", nil, msgs, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	if cap.Path != "/chat/completions" {
		t.Fatalf("want OpenAI 协议路径 /chat/completions, got %q", cap.Path)
	}
	if cap.Auth != "Bearer sk-test-value" {
		t.Fatalf("want Authorization Bearer from env, got %q", cap.Auth)
	}
	if cap.Body["model"] != "deepseek-chat" {
		t.Fatalf("want model=deepseek-chat, got %v", cap.Body["model"])
	}
	if _, hasSO := cap.Body["stream_options"]; hasSO {
		t.Fatalf("非流式请求不得发送 stream_options, got %v", cap.Body["stream_options"])
	}
	msgList, _ := cap.Body["messages"].([]any)
	if len(msgList) != 2 {
		t.Fatalf("want 2 messages (system+user), got %d", len(msgList))
	}
	sys, _ := msgList[0].(map[string]any)
	if sys["role"] != "system" || sys["content"] != "你是终端里的编程助手" {
		t.Fatalf("system prompt must map to role=system message, got %v", sys)
	}
	user, _ := msgList[1].(map[string]any)
	if user["role"] != "user" || user["content"] != "打个招呼" {
		t.Fatalf("user text must map to role=user message, got %v", user)
	}

	if res.Text != "你好,河里见" {
		t.Fatalf("want choices[0].message.content 原文, got %q", res.Text)
	}
	if res.Usage.Input != 11 || res.Usage.Output != 7 {
		t.Fatalf("want usage 11/7(prompt/completion), got %+v", res.Usage)
	}
	if len(res.ToolCalls) != 0 {
		t.Fatalf("文本响应不得产生 tool_calls, got %+v", res.ToolCalls)
	}
}

// 密钥环境变量名为空(ollama 等本地后端)→ 不带 Authorization 头,不是错误。
func TestOpenAICompatNoKeySendsNoAuthHeader(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	m := NewOpenAICompat("qwen3", srv.URL, "")
	if _, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err != nil {
		t.Fatalf("no-key generate must work (ollama): %v", err)
	}
	if cap.Auth != "" {
		t.Fatalf("无密钥不得带 Authorization 头, got %q", cap.Auth)
	}
}

// base URL 尾部带斜杠(配置常见手滑)不得产生双斜杠路径。
func TestOpenAICompatTrailingSlashBaseURL(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	m := NewOpenAICompat("m", srv.URL+"/", "")
	if _, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err != nil {
		t.Fatalf("generate: %v", err)
	}
	if cap.Path != "/chat/completions" {
		t.Fatalf("want 单斜杠路径 /chat/completions, got %q", cap.Path)
	}
}

// 响应带 tool_calls → IR ToolCalls:id/name 原样,arguments JSON 字符串解析成
// Input map;content 为 null 时 Text 为空;usage 照收。这是 agent loop 驱动
// 工具执行的那半个 roundtrip。
func TestOpenAICompatParsesToolCalls(t *testing.T) {
	srv, _ := newFakeOpenAI(t, `{"id":"chatcmpl-2","object":"chat.completion","created":1,"model":"deepseek-chat",
		"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,
			"tool_calls":[{"id":"call_abc","type":"function",
				"function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]}}],
		"usage":{"prompt_tokens":30,"completion_tokens":15}}`)
	m := NewOpenAICompat("deepseek-chat", srv.URL, "")
	res, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "读 a.txt"}}}}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(res.ToolCalls) != 1 {
		t.Fatalf("want 1 tool_call, got %+v", res.ToolCalls)
	}
	tc := res.ToolCalls[0]
	if tc.ID != "call_abc" || tc.Name != "read_file" {
		t.Fatalf("want call_abc/read_file, got %q/%q", tc.ID, tc.Name)
	}
	if tc.Input["path"] != "a.txt" {
		t.Fatalf("arguments JSON 必须解析成 Input map, got %v", tc.Input)
	}
	if res.Text != "" {
		t.Fatalf("content=null 不得产生文本, got %q", res.Text)
	}
	if res.Usage.Input != 30 || res.Usage.Output != 15 {
		t.Fatalf("want usage 30/15, got %+v", res.Usage)
	}
}

// 空 arguments(无参工具调用)不得炸解析:Input 是空 map,不是 nil。
func TestOpenAICompatEmptyArguments(t *testing.T) {
	srv, _ := newFakeOpenAI(t, `{"choices":[{"message":{"role":"assistant","content":"",
		"tool_calls":[{"id":"c1","type":"function","function":{"name":"ls","arguments":""}}]}}],
		"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	m := NewOpenAICompat("m", srv.URL, "")
	res, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("empty arguments 必须可解析: %v", err)
	}
	if res.ToolCalls[0].Name != "ls" || res.ToolCalls[0].Input == nil || len(res.ToolCalls[0].Input) != 0 {
		t.Fatalf("want 空参工具调用 ls, got %+v", res.ToolCalls)
	}
}

// IR 历史里的完整 agent 轮次(assistant text+tool_call、user tool_result)
// 映射成 OpenAI 形状:assistant 一条消息(text 与 tool_calls 共存),
// tool_result 是独立 role=tool 消息,tool_call_id 对应;工具说明书进 tools[]。
func TestOpenAICompatToolHistoryRoundtrip(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	m := NewOpenAICompat("deepseek-chat", srv.URL, "")
	toolInfo := ToolInfo{
		Name:        "read_file",
		Description: "读文件",
		Properties:  map[string]any{"path": map[string]any{"type": "string"}},
		Required:    []string{"path"},
	}
	msgs := []Message{
		{Role: "user", Blocks: []Block{{Type: BlockText, Text: "列一下文件"}}},
		{Role: "assistant", Blocks: []Block{
			{Type: BlockText, Text: "我看一下"},
			{Type: BlockToolCall, ID: "call_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
		}},
		{Role: "user", Blocks: []Block{
			{Type: BlockToolResult, ID: "call_1", Text: "file contents", IsError: false},
		}},
	}
	if _, err := m.Generate(context.Background(), "sys", []ToolInfo{toolInfo}, msgs, nil); err != nil {
		t.Fatalf("generate: %v", err)
	}

	tools, _ := cap.Body["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("want tools[1](function 说明书), got %v", cap.Body["tools"])
	}
	tool0, _ := tools[0].(map[string]any)
	if tool0["type"] != "function" {
		t.Fatalf("want type=function, got %v", tool0["type"])
	}
	fn, _ := tool0["function"].(map[string]any)
	if fn["name"] != "read_file" || fn["description"] != "读文件" {
		t.Fatalf("want 说明书 name/description 透传, got %v", fn)
	}
	params, ok := fn["parameters"].(map[string]any)
	if !ok || params["type"] != "object" || !reflect.DeepEqual(params["properties"], toolInfo.Properties) || !reflect.DeepEqual(params["required"], []any{"path"}) {
		t.Fatalf("want parameters(JSON Schema)透传, got %v", fn["parameters"])
	}

	msgList, _ := cap.Body["messages"].([]any)
	if len(msgList) != 4 { // system + user + assistant + tool
		t.Fatalf("want 4 messages, got %d: %v", len(msgList), msgList)
	}
	asst, _ := msgList[2].(map[string]any)
	if asst["role"] != "assistant" || asst["content"] != "我看一下" {
		t.Fatalf("assistant text 必须在 content, got %v", asst)
	}
	calls, _ := asst["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("want 1 tool_call on the assistant message, got %v", asst["tool_calls"])
	}
	call, _ := calls[0].(map[string]any)
	if call["id"] != "call_1" || call["type"] != "function" {
		t.Fatalf("want id/type 原样, got %v", call)
	}
	cfn, _ := call["function"].(map[string]any)
	if cfn["name"] != "read_file" {
		t.Fatalf("want function.name=read_file, got %v", cfn["name"])
	}
	// arguments 是 JSON 字符串,不是对象——OpenAI 协议的关键形状
	if cfn["arguments"] != `{"path":"a.txt"}` {
		t.Fatalf("want arguments 为 JSON 字符串 {\"path\":\"a.txt\"}, got %v (%T)", cfn["arguments"], cfn["arguments"])
	}
	toolMsg, _ := msgList[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_1" || toolMsg["content"] != "file contents" {
		t.Fatalf("tool_result 必须是独立 role=tool 消息且 id 对应, got %v", toolMsg)
	}
}

// is_error 的 tool_result:OpenAI 协议没有错误标记位,内容原样回传
// (错误即模型输入,由模型从文本里读出失败)。
func TestOpenAICompatErroredToolResultPassesThrough(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	m := NewOpenAICompat("m", srv.URL, "")
	msgs := []Message{
		{Role: "assistant", Blocks: []Block{
			{Type: BlockToolCall, ID: "c9", Name: "read_file", Input: map[string]any{}},
		}},
		{Role: "user", Blocks: []Block{
			{Type: BlockToolResult, ID: "c9", Text: "错误: 文件不存在", IsError: true},
		}},
	}
	if _, err := m.Generate(context.Background(), "", nil, msgs, nil); err != nil {
		t.Fatalf("generate: %v", err)
	}
	msgList, _ := cap.Body["messages"].([]any)
	toolMsg, _ := msgList[1].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["content"] != "错误: 文件不存在" {
		t.Fatalf("错误结果必须原样作为 tool 消息内容回传, got %v", toolMsg)
	}
}

// ===== 错误路径:错误是模型输入(上游非致命),但必须带着可定位的信息 =====

// newStatusOpenAI 起一个回固定 HTTP 状态码 + body 的假端点(错误路径用)。
func newStatusOpenAI(t *testing.T, body string, status int) *OpenAICompatModel {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewOpenAICompat("m", srv.URL, "")
}

// 标准 OpenAI 错误信封:status + error.message 进错误文案。
func TestOpenAICompatErrorEnvelopeSurfaces(t *testing.T) {
	srv, _ := newFakeOpenAI(t, `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error"}}`)
	_ = srv
	m := newStatusOpenAI(t, `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error"}}`, http.StatusUnauthorized)
	_, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err == nil {
		t.Fatal("401 必须报错")
	}
	for _, want := range []string{"401", "Incorrect API key provided"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误要包含 %q, got %v", want, err)
		}
	}
}

// 非 JSON 错误体(网关 HTML、框架 404)也要报错且带 body 片段,不能 panic(#4)。
func TestOpenAICompatNonJSONErrorSurfaces(t *testing.T) {
	m := newStatusOpenAI(t, "<html>502 Bad Gateway</html>", http.StatusBadGateway)
	_, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err == nil {
		t.Fatal("502 必须报错")
	}
	for _, want := range []string{"502", "Bad Gateway"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误要包含 %q, got %v", want, err)
		}
	}
}

// 200 但 choices 为空(中转的病态响应)→ 显式报错,不是零值 Result 混进历史。
func TestOpenAICompatEmptyChoicesErrors(t *testing.T) {
	srv, _ := newFakeOpenAI(t, `{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":0}}`)
	m := NewOpenAICompat("m", srv.URL, "")
	if _, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err == nil {
		t.Fatal("空 choices 必须报错")
	}
}

// 200 但 body 不是 JSON → 显式报错。
func TestOpenAICompatMalformedJSONErrors(t *testing.T) {
	srv, _ := newFakeOpenAI(t, `not-json-at-all`)
	m := NewOpenAICompat("m", srv.URL, "")
	if _, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err == nil {
		t.Fatal("非 JSON 响应必须报错")
	}
}

// tool_call 的 arguments 不是合法 JSON → 报错(静默空参会让工具跑飞)。
func TestOpenAICompatBadToolArgumentsErrors(t *testing.T) {
	srv, _ := newFakeOpenAI(t, `{"choices":[{"message":{"role":"assistant","content":null,
		"tool_calls":[{"id":"cb","type":"function","function":{"name":"write_file","arguments":"{broken"}}]}}],
		"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	m := NewOpenAICompat("m", srv.URL, "")
	if _, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err == nil {
		t.Fatal("坏 arguments 必须报错")
	}
}

// 取消语义:context.Canceled 必须 errors.Is 可判定——agent loop 靠它区分
// 「人按了 Ctrl-C」(中断本轮,历史保留)和「模型调用失败」。
func TestOpenAICompatContextCancelIsInspectable(t *testing.T) {
	srv, _ := newFakeOpenAI(t, textResponse)
	m := NewOpenAICompat("m", srv.URL, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := m.Generate(ctx, "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("取消必须 errors.Is(err, context.Canceled), got %v", err)
	}
}

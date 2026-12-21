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

// newFakeOpenAIStream 起一个假 OpenAI 兼容 SSE 端点:抓请求,按行回 SSE。
// 每行自动补 \n\n;"data: [DONE]" 原样结束。
func newFakeOpenAIStream(t *testing.T, lines []string) (*httptest.Server, *capturedChat) {
	t.Helper()
	cap := &capturedChat{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		cap.Path = r.URL.Path
		_ = json.Unmarshal(raw, &cap.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ln := range lines {
			w.Write([]byte(ln + "\n\n"))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

// 文本流:delta.content 即到即发(TextDelta),usage chunk 即到即发(消费方以
// 最后一次 Usage 为准),[DONE] → Done{stop}。请求必须带 stream:true。
func TestOpenAIStreamText(t *testing.T) {
	srv, cap := newFakeOpenAIStream(t, []string{
		`data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"你好"}}],"finish_reason":null}`,
		`data: {"choices":[{"index":0,"delta":{"content":"世界"}}],"finish_reason":null}`,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`,
		`data: [DONE]`,
	})
	m := NewOpenAICompat("deepseek-chat", srv.URL, "")
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}
	seq, err := m.GenerateStream(context.Background(), "sys", nil, msgs, nil)
	if err != nil {
		t.Fatalf("generate stream: %v", err)
	}
	got := collectStream(t, seq)

	want := []StreamEvent{
		{Kind: EventTextDelta, Text: "你好"},
		{Kind: EventTextDelta, Text: "世界"},
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 11, Output: 7}},
		{Kind: EventDone, StopReason: "stop"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
	// 流式请求必须显式带 stream:true 与 stream_options.include_usage:true
	if cap.Body["stream"] != true {
		t.Fatalf("GenerateStream 必须发 stream:true, got %v", cap.Body["stream"])
	}
	so, _ := cap.Body["stream_options"].(map[string]any)
	if so["include_usage"] != true {
		t.Fatalf("GenerateStream 必须发 stream_options.include_usage=true, got %v", cap.Body["stream_options"])
	}
}

// toolChunk 把一个 delta.tool_calls 条目包成完整 data 行(fixture 可读性)。
func toolChunk(entry string) string {
	return "data: " + `{"choices":[{"index":0,"delta":{"tool_calls":[` + entry + `]}}],"finish_reason":null}`
}

// 流式 tool calling:delta.tool_calls 按 index 拼装(id/name 首块,id 后续空,
// arguments 分片追加);finish_reason=tool_calls 时定稿成完整 ToolCall;usage
// 与 finish 同 chunk 到达 → Usage 先于 ToolCall(即到即发口径)。
func TestOpenAIStreamToolCall(t *testing.T) {
	srv, _ := newFakeOpenAIStream(t, []string{
		toolChunk(`{"index":0,"id":"call_abc","type":"function","function":{"name":"read_file","arguments":""}}`),
		toolChunk(`{"index":0,"function":{"arguments":"{\"path\":"}}`),
		toolChunk(`{"index":0,"function":{"arguments":"\"a.txt\"}"}}`),
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":30,"completion_tokens":15}}`,
		`data: [DONE]`,
	})
	m := NewOpenAICompat("deepseek-chat", srv.URL, "")
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "读 a.txt"}}}}
	seq, err := m.GenerateStream(context.Background(), "sys", nil, msgs, nil)
	if err != nil {
		t.Fatalf("generate stream: %v", err)
	}
	got := collectStream(t, seq)

	want := []StreamEvent{
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 30, Output: 15}}, // usage 即到即发,先于同 chunk 定稿的 ToolCall
		{Kind: EventToolCall, Call: ToolCall{ID: "call_abc", Name: "read_file", Input: map[string]any{"path": "a.txt"}}},
		{Kind: EventDone, StopReason: "tool_calls"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
}

// newStatusOpenAIStream 起一个回固定状态码 + body 的假端点(流式错误路径用)。
func newStatusOpenAIStream(t *testing.T, status int, body string) *OpenAICompatModel {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewOpenAICompat("m", srv.URL, "")
}

// 请求级失败(非 200)走返回值 error,信息可定位(status + 信封 message)。
func TestOpenAIStreamRequestError(t *testing.T) {
	m := newStatusOpenAIStream(t, http.StatusUnauthorized,
		`{"error":{"message":"Incorrect API key provided","type":"invalid_request_error"}}`)
	_, err := m.GenerateStream(context.Background(), "sys", nil,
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

// 取消语义与非流式对齐:errors.Is(err, context.Canceled) 必须可判定。
func TestOpenAIStreamContextCancel(t *testing.T) {
	m := newStatusOpenAIStream(t, http.StatusOK, "data: [DONE]\n\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := m.GenerateStream(ctx, "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("取消必须 errors.Is(err, context.Canceled), got %v", err)
	}
}

// 病态 chunk(不是合法 JSON)→ EventError 事件,且之后不再有 Done
// (契约:Error 后无 Done,消费方不需要防御半截回合)。
func TestOpenAIStreamMalformedChunkErrors(t *testing.T) {
	srv, _ := newFakeOpenAIStream(t, []string{
		`data: {"choices":[{"index":0,"delta":{"content":"你"}}],"finish_reason":null}`,
		`data: not-json-at-all`,
		`data: [DONE]`,
	})
	m := NewOpenAICompat("m", srv.URL, "")
	seq, err := m.GenerateStream(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("请求本身必须成功: %v", err)
	}
	got := collectStream(t, seq)
	if len(got) != 2 {
		t.Fatalf("want [TextDelta, Error], got %+v", got)
	}
	if got[0].Kind != EventTextDelta || got[1].Kind != EventError {
		t.Fatalf("want [TextDelta, Error], got %+v", got)
	}
}

// tool_call 参数不是合法 JSON → EventError 定稿失败,与非流式 Generate 的
// 严格语义一致(静默空参会让工具跑飞)。
func TestOpenAIStreamBadToolArguments(t *testing.T) {
	srv, _ := newFakeOpenAIStream(t, []string{
		toolChunk(`{"index":0,"id":"c_bad","type":"function","function":{"name":"write_file","arguments":"{broken"}}`),
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	})
	m := NewOpenAICompat("m", srv.URL, "")
	seq, err := m.GenerateStream(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("请求本身必须成功: %v", err)
	}
	got := collectStream(t, seq)
	if len(got) != 1 || got[0].Kind != EventError {
		t.Fatalf("want [Error] 且 Error 后无 Done, got %+v", got)
	}
	if !strings.Contains(got[0].Err.Error(), "c_bad") {
		t.Fatalf("错误要带 tool_call id 以便定位, got %v", got[0].Err)
	}
}

// OpenAI 兼容推理端点（DeepSeek / GLM 等）流式思考字段：优先读 reasoning_content，
// 缺省回落 reasoning，且二者同 chunk 同时出现时不重复发射。
func TestOpenAIStreamReasoningContentAndFallback(t *testing.T) {
	srv, _ := newFakeOpenAIStream(t, []string{
		`data: {"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"先分析问题"}}],"finish_reason":null}`,
		`data: {"choices":[{"index":0,"delta":{"reasoning":"再检查边界"}}],"finish_reason":null}`,
		`data: {"choices":[{"index":0,"delta":{"reasoning_content":"优先字段","reasoning":"重复副本"}}],"finish_reason":null}`,
		`data: {"choices":[{"index":0,"delta":{"content":"最终回答"}}],"finish_reason":null}`,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":9}}`,
		`data: [DONE]`,
	})
	m := NewOpenAICompat("deepseek-reasoner", srv.URL, "")
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}
	seq, err := m.GenerateStream(context.Background(), "sys", nil, msgs, nil)
	if err != nil {
		t.Fatalf("generate stream: %v", err)
	}
	got := collectStream(t, seq)

	want := []StreamEvent{
		{Kind: EventThinkingDelta, Text: "先分析问题"},
		{Kind: EventThinkingDelta, Text: "再检查边界"},
		{Kind: EventThinkingDelta, Text: "优先字段"},
		{Kind: EventTextDelta, Text: "最终回答"},
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 12, Output: 9}},
		{Kind: EventDone, StopReason: "stop"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("推理事件序列不符:\n got %+v\nwant %+v", got, want)
	}
}

// 回归 P0-2：OpenRouter 等中转可能输出对象或数组形态的 delta.reasoning / delta.reasoning_content；
// 解码必须宽容，不得导致整个 SSE chunk 反序列化失败而丢失同 chunk 的 content 与 finish_reason。
func TestOpenAIStreamNonStringReasoningPreservesChunk(t *testing.T) {
	srv, _ := newFakeOpenAIStream(t, []string{
		`data: {"choices":[{"index":0,"delta":{"reasoning_content":[{"type":"reasoning","text":"结构化思考"}]},"finish_reason":null}]}`,
		`data: {"choices":[{"index":0,"delta":{"reasoning":{"summary":"ignored object shape"},"content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3}}`,
		`data: [DONE]`,
	})
	m := NewOpenAICompat("openrouter/model", srv.URL, "")
	seq, err := m.GenerateStream(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("generate stream: %v", err)
	}
	got := collectStream(t, seq)

	want := []StreamEvent{
		{Kind: EventThinkingDelta, Text: "结构化思考"},
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 5, Output: 3}},
		{Kind: EventTextDelta, Text: "hello"},
		{Kind: EventDone, StopReason: "stop"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("非字符串 reasoning 导致事件异常:\n got %+v\nwant %+v", got, want)
	}

	// 同 chunk 中非字符串 reasoning 与 delta.tool_calls 共存时，tool_calls 与 finish_reason 同样必须完整保留。
	srvTool, _ := newFakeOpenAIStream(t, []string{
		`data: {"choices":[{"index":0,"delta":{"reasoning":{"summary":"plan tool"},"tool_calls":[{"index":0,"id":"call_r1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	})
	mTool := NewOpenAICompat("openrouter/model", srvTool.URL, "")
	seqTool, err := mTool.GenerateStream(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "read a.go"}}}}, nil)
	if err != nil {
		t.Fatalf("generate stream tool: %v", err)
	}
	gotTool := collectStream(t, seqTool)
	wantTool := []StreamEvent{
		{Kind: EventToolCall, Call: ToolCall{ID: "call_r1", Name: "read_file", Input: map[string]any{"path": "a.go"}}},
		{Kind: EventDone, StopReason: "tool_calls"},
	}
	if !reflect.DeepEqual(gotTool, wantTool) {
		t.Fatalf("非字符串 reasoning 同 chunk tool_calls 异常:\n got %+v\nwant %+v", gotTool, wantTool)
	}
}

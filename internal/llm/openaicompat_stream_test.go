package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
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
		{Kind: EventUsage, Usage: Usage{Input: 11, Output: 7}},
		{Kind: EventDone, StopReason: "stop"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
	// 流式请求必须显式带 stream:true(后端靠它切 SSE;漏发等于永远拿不到流)
	if cap.Body["stream"] != true {
		t.Fatalf("GenerateStream 必须发 stream:true, got %v", cap.Body["stream"])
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
		{Kind: EventUsage, Usage: Usage{Input: 30, Output: 15}}, // usage 即到即发,先于同 chunk 定稿的 ToolCall
		{Kind: EventToolCall, Call: ToolCall{ID: "call_abc", Name: "read_file", Input: map[string]any{"path": "a.txt"}}},
		{Kind: EventDone, StopReason: "tool_calls"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
}


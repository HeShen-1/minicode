package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// sseEvent 是 SSE fixture 的一个事件块(event: 行 + data: 行 + 空行)。
type sseEvent struct{ name, data string }

// writeSSE 按 anthropic SSE 规范写事件流:SDK 的 ssestream 解码器靠
// event: 行区分事件类型,data JSON 里的 type 字段驱动 union 判别。
func writeSSE(w http.ResponseWriter, events []sseEvent) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.name, e.data)
	}
}

// collectStream 把事件流收进 slice(消费方照此遍历 iter.Seq)。
func collectStream(t *testing.T, seq iter.Seq[StreamEvent]) []StreamEvent {
	t.Helper()
	var got []StreamEvent
	for ev := range seq {
		got = append(got, ev)
	}
	return got
}

// 规范文本流:message_start → text_delta×2 → message_delta(累计 usage)
// → message_stop。事件序列必须是 TextDelta… → Usage → Done,usage 取
// message_delta 的累计口径(input+output,#4 成本口径),stop_reason 原文透传。
func TestAnthropicStreamText(t *testing.T) {
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		writeSSE(w, []sseEvent{
			{"message_start", `{"type":"message_start","message":{"id":"msg_s1","type":"message","role":"assistant","model":"glm-5.3-flash","content":[],"stop_reason":null,"usage":{"input_tokens":17,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"你好"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"世界"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":17,"output_tokens":28}}`},
			{"message_stop", `{"type":"message_stop"}`},
		})
	}))
	defer srv.Close()

	m := NewAnthropicWithBaseURL("glm-5.3-flash", srv.URL)
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}
	seq, err := m.GenerateStream(context.Background(), "sys", nil, msgs, nil)
	if err != nil {
		t.Fatalf("generate stream: %v", err)
	}
	got := collectStream(t, seq)

	want := []StreamEvent{
		{Kind: EventTextDelta, Text: "你好"},
		{Kind: EventTextDelta, Text: "世界"},
		{Kind: EventUsage, Usage: Usage{Input: 17, Output: 28}},
		{Kind: EventDone, StopReason: "end_turn"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
	// 流式必须显式发 stream:true(SDK NewStreaming 的行为,fixture 抓包钉住)
	if captured["stream"] != true {
		t.Fatalf("GenerateStream 必须发 stream:true, got %v", captured["stream"])
	}
}

// 流式 tool calling(#4 实测全链路可用):content_block_start(tool_use)给
// id/name,input_json_delta 逐段拼参数 JSON,content_block_stop 时解析成完整
// ToolCall;stop_reason=tool_use 原文透传。id 是中转的 call_* 风格,不做前缀校验。
func TestAnthropicStreamToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, []sseEvent{
			{"message_start", `{"type":"message_start","message":{"id":"msg_s2","type":"message","role":"assistant","model":"glm-5.3-flash","content":[],"stop_reason":null,"usage":{"input_tokens":176,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_6e7d2b0e","name":"read_file","input":{}}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"a.txt\"}"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"input_tokens":176,"output_tokens":42}}`},
			{"message_stop", `{"type":"message_stop"}`},
		})
	}))
	defer srv.Close()

	m := NewAnthropicWithBaseURL("glm-5.3-flash", srv.URL)
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "读 a.txt"}}}}
	seq, err := m.GenerateStream(context.Background(), "sys", nil, msgs, nil)
	if err != nil {
		t.Fatalf("generate stream: %v", err)
	}
	got := collectStream(t, seq)

	want := []StreamEvent{
		{Kind: EventToolCall, Call: ToolCall{ID: "call_6e7d2b0e", Name: "read_file", Input: map[string]any{"path": "a.txt"}}},
		{Kind: EventUsage, Usage: Usage{Input: 176, Output: 42}},
		{Kind: EventDone, StopReason: "tool_use"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
}

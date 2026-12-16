package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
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
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 17, Output: 28}},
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
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 176, Output: 42}},
		{Kind: EventDone, StopReason: "tool_use"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
}

// thinking 流(#18 默认关,opts 显式开;渲染只留占位不展开,#11):thinking_delta
// → ThinkingDelta 事件,signature_delta 静默丢弃,正文照常 TextDelta。
func TestAnthropicStreamThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, []sseEvent{
			{"message_start", `{"type":"message_start","message":{"id":"msg_s3","type":"message","role":"assistant","model":"glm-5.3-flash","content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"让我想想"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-abc"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"答案"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":1}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":10,"output_tokens":88}}`},
			{"message_stop", `{"type":"message_stop"}`},
		})
	}))
	defer srv.Close()

	m := NewAnthropicWithBaseURL("glm-5.3-flash", srv.URL)
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}
	seq, err := m.GenerateStream(context.Background(), "sys", nil, msgs, map[string]any{"thinking": true})
	if err != nil {
		t.Fatalf("generate stream: %v", err)
	}
	got := collectStream(t, seq)

	want := []StreamEvent{
		{Kind: EventThinkingDelta, Text: "让我想想"},
		{Kind: EventThinking, Thinking: ThinkingBlock{Text: "让我想想", Signature: "sig-abc"}},
		{Kind: EventTextDelta, Text: "答案"},
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 10, Output: 88}},
		{Kind: EventDone, StopReason: "end_turn"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
}

// usage 合并(Review #6):官方 wire 形状的 message_delta 只带 output_tokens、
// 缺 input_tokens——整体覆盖会把 message_start 的 input 清零。合并后零值字段
// 不得抹掉先前计数;后续 delta 带更高 output 时重发 Usage,消费方"最后一条
// 为准"才能拿到最终计数。
func TestAnthropicStreamUsageMergesAcrossDeltas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, []sseEvent{
			{"message_start", `{"type":"message_start","message":{"id":"msg_s6","type":"message","role":"assistant","model":"glm-5.3-flash","content":[],"stop_reason":null,"usage":{"input_tokens":17,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":28}}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":35}}`},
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
		{Kind: EventTextDelta, Text: "hi"},
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 17, Output: 28}}, // input 从 message_start 合并而来
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 17, Output: 35}}, // 更高的最终计数重发
		{Kind: EventDone, StopReason: "end_turn"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
}

// 流式下的请求级失败:非 200(NewStreaming 即刻暴露)走返回值 error,错误形状
// 双兼容(#4:业务错误走 anthropic 信封)。流中途 error 事件块 → EventError 事件。
func TestAnthropicStreamRequestError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"模型不存在"}}`))
	}))
	defer srv.Close()

	m := NewAnthropicWithBaseURL("glm-5.3-flash", srv.URL)
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}
	seq, err := m.GenerateStream(context.Background(), "sys", nil, msgs, nil)
	if err == nil {
		collectStream(t, seq) // 消费完也不该有事件
		t.Fatal("请求级失败必须走返回值 error")
	}
	if !strings.Contains(err.Error(), "模型不存在") {
		t.Fatalf("错误信息必须可定位(anthropic 信封), got %v", err)
	}
}

// 取消语义与 Generate 对齐:请求未发出即取消 → 返回值 error 且 errors.Is 可判定
// (agent loop 靠它区分「人按 Ctrl-C」和「模型调用失败」)。
func TestAnthropicStreamContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, []sseEvent{
			{"message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`},
			{"message_stop", `{"type":"message_stop"}`},
		})
	}))
	defer srv.Close()

	m := NewAnthropicWithBaseURL("glm-5.3-flash", srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := m.GenerateStream(ctx, "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("取消必须 errors.Is(err, context.Canceled), got %v", err)
	}
}

// content_block_start 自带非空 thinking 文本时，必须立刻发射 EventThinkingDelta，
// 且最终 EventThinking 不得重复拼接初始片段。
func TestAnthropicStreamThinkingInContentBlockStart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, []sseEvent{
			{"message_start", `{"type":"message_start","message":{"id":"msg_s7","type":"message","role":"assistant","model":"glm-5.3-flash","content":[],"stop_reason":null,"usage":{"input_tokens":8,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"起手推理"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"继续推导"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-1"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"结论"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":1}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":8,"output_tokens":20}}`},
			{"message_stop", `{"type":"message_stop"}`},
		})
	}))
	defer srv.Close()

	m := NewAnthropicWithBaseURL("glm-5.3-flash", srv.URL)
	seq, err := m.GenerateStream(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, map[string]any{"thinking": true})
	if err != nil {
		t.Fatalf("generate stream: %v", err)
	}
	got := collectStream(t, seq)
	want := []StreamEvent{
		{Kind: EventThinkingDelta, Text: "起手推理"},
		{Kind: EventThinkingDelta, Text: "继续推导"},
		{Kind: EventThinking, Thinking: ThinkingBlock{Text: "起手推理继续推导", Signature: "sig-1"}},
		{Kind: EventTextDelta, Text: "结论"},
		{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 8, Output: 20}},
		{Kind: EventDone, StopReason: "end_turn"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("事件序列不符:\n got %+v\nwant %+v", got, want)
	}
}

// 同时设置 ANTHROPIC_API_KEY 与 ANTHROPIC_AUTH_TOKEN 时，显式传入凭据不得触发 SDK
// 默认 environmentCredential 的 log.Println 警告污染交互终端。
func TestAnthropicDualEnvNoSDKLogPollution(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-api-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "sk-auth-token")

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	var gotAuthHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"msg_ok","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","model":"m","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer srv.Close()

	m := NewAnthropicWithBaseURL("m", srv.URL)
	if _, err := m.Generate(context.Background(), "sys", nil, []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err != nil {
		t.Fatalf("generate with default dual env: %v", err)
	}
	if gotAuthHeader != "Bearer sk-api-key" {
		t.Fatalf("expected Bearer from ANTHROPIC_API_KEY, got %q", gotAuthHeader)
	}

	gotAuthHeader = ""
	p, err := NewProvider("anthropic", "m", srv.URL, "ANTHROPIC_AUTH_TOKEN", WithRetries(0))
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	if _, err := p.Generate(context.Background(), "sys", nil, []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err != nil {
		t.Fatalf("generate with explicit ANTHROPIC_AUTH_TOKEN: %v", err)
	}
	if gotAuthHeader != "Bearer sk-auth-token" {
		t.Fatalf("expected Bearer auth header from ANTHROPIC_AUTH_TOKEN, got %q", gotAuthHeader)
	}
	if logBuf.Len() != 0 {
		t.Fatalf("SDK polluted standard log output: %q", logBuf.String())
	}
}

// 回归 P0-1：显式解析环境凭据抑制双环境变量日志告警时，不得覆盖 ANTHROPIC_CUSTOM_HEADERS
// 中为中转网关配置的自定义 Authorization 头。
func TestAnthropicCustomRelayAuthorizationPreservedWithoutLogPollution(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-env-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "sk-env-token")
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "Authorization: Custom relay-secret\nX-Relay-Tenant: tenant-42")

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	var gotAuth, gotTenant string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotTenant = r.Header.Get("X-Relay-Tenant")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"msg_relay","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","model":"m","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name string
		m    LanguageModel
	}{
		{"NewAnthropicWithBaseURL", NewAnthropicWithBaseURL("m", srv.URL)},
		{"NewProvider explicit apiKeyEnv", func() LanguageModel {
			p, err := NewProvider("anthropic", "m", srv.URL, "ANTHROPIC_AUTH_TOKEN", WithRetries(0))
			if err != nil {
				t.Fatalf("NewProvider: %v", err)
			}
			return p
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotAuth, gotTenant = "", ""
			if _, err := tc.m.Generate(context.Background(), "sys", nil,
				[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err != nil {
				t.Fatalf("generate: %v", err)
			}
			if gotAuth != "Custom relay-secret" {
				t.Fatalf("custom relay Authorization clobbered: got %q, want %q", gotAuth, "Custom relay-secret")
			}
			if gotTenant != "tenant-42" {
				t.Fatalf("custom relay header missing: got %q, want %q", gotTenant, "tenant-42")
			}
		})
	}
	if logBuf.Len() != 0 {
		t.Fatalf("SDK polluted standard log output: %q", logBuf.String())
	}
}

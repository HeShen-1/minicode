package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Prompt Caching 断点:默认给 system、最后一个 tool、最后一条 user 消息末块打 ephemeral 缓存;
// opts["prompt_cache"]=false 时全部省略。
func TestAnthropicPromptCacheBreakpoints(t *testing.T) {
	run := func(opts map[string]any) map[string]any {
		t.Helper()
		var captured map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &captured)
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"id":"msg_c","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","model":"m","usage":{"input_tokens":1,"output_tokens":1}}`))
		}))
		defer srv.Close()
		m := NewAnthropicWithBaseURL("m", srv.URL)
		tis := []ToolInfo{
			{Name: "t1", Description: "d1", Properties: map[string]any{}},
			{Name: "t2", Description: "d2", Properties: map[string]any{}},
		}
		msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}
		if _, err := m.Generate(context.Background(), "sys", tis, msgs, opts); err != nil {
			t.Fatalf("generate: %v", err)
		}
		return captured
	}

	on := run(nil)
	sysList, _ := on["system"].([]any)
	sys0, _ := sysList[0].(map[string]any)
	if cc, _ := sys0["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
		t.Fatalf("system 必须带 ephemeral cache_control, got %v", sys0)
	}
	toolsList, _ := on["tools"].([]any)
	t0, _ := toolsList[0].(map[string]any)
	t1, _ := toolsList[1].(map[string]any)
	if t0["cache_control"] != nil {
		t.Fatalf("非末尾 tool 不应打 cache_control, got %v", t0)
	}
	if cc, _ := t1["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
		t.Fatalf("末尾 tool 必须带 ephemeral cache_control, got %v", t1)
	}
	msgList, _ := on["messages"].([]any)
	u0, _ := msgList[0].(map[string]any)
	blocks, _ := u0["content"].([]any)
	b0, _ := blocks[0].(map[string]any)
	if cc, _ := b0["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
		t.Fatalf("末尾 user 块必须带 ephemeral cache_control, got %v", b0)
	}

	off := run(map[string]any{"prompt_cache": false})
	sysList, _ = off["system"].([]any)
	sys0, _ = sysList[0].(map[string]any)
	if sys0["cache_control"] != nil {
		t.Fatalf("prompt_cache=false 时不应打 cache_control, got %v", sys0)
	}
}

// ThinkingBlock 非流式解析与多轮回传:有签名的 thinking 块原样回传,无签名的跳过以防 API 拒收。
func TestAnthropicThinkingRoundtripAndStopReason(t *testing.T) {
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"msg_th","type":"message","role":"assistant",
			"content":[
				{"type":"thinking","thinking":"先分析一下","signature":"sig-123"},
				{"type":"text","text":"结论"}
			],
			"stop_reason":"max_tokens","model":"m",
			"usage":{"input_tokens":5,"output_tokens":10}}`))
	}))
	defer srv.Close()

	m := NewAnthropicWithBaseURL("m", srv.URL)
	msgs := []Message{
		{Role: "user", Blocks: []Block{{Type: BlockText, Text: "问"}}},
		{Role: "assistant", Blocks: []Block{
			{Type: BlockThinking, Text: "旧思考", Signature: "sig-old"},
			{Type: BlockThinking, Text: "无签名思考"},
			{Type: BlockText, Text: "旧答"},
		}},
		{Role: "user", Blocks: []Block{{Type: BlockText, Text: "追问"}}},
	}
	res, err := m.Generate(context.Background(), "sys", nil, msgs, map[string]any{"thinking": true})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if res.StopReason != "max_tokens" || !IsMaxTokensStop(res.StopReason) {
		t.Fatalf("want stop_reason=max_tokens, got %q", res.StopReason)
	}
	if len(res.Thinking) != 1 || res.Thinking[0].Text != "先分析一下" || res.Thinking[0].Signature != "sig-123" {
		t.Fatalf("want parsed thinking block, got %+v", res.Thinking)
	}
	// 验证请求里的 assistant 消息回传了带签名的 thinking 块、跳过了无签名块
	msgList, _ := captured["messages"].([]any)
	am, _ := msgList[1].(map[string]any)
	content, _ := am["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("want 2 blocks (signed thinking + text), got %d: %v", len(content), content)
	}
	th, _ := content[0].(map[string]any)
	if th["type"] != "thinking" || th["thinking"] != "旧思考" || th["signature"] != "sig-old" {
		t.Fatalf("thinking block roundtrip mismatch: %v", th)
	}
}

// OpenAICompat FinishReason 透传与 max_tokens 透传。
func TestOpenAICompatStopReasonAndMaxTokens(t *testing.T) {
	srv, cap := newFakeOpenAI(t, `{"id":"c1","object":"chat.completion","created":1,"model":"m",
		"choices":[{"index":0,"message":{"role":"assistant","content":"截断了"},"finish_reason":"length"}],
		"usage":{"prompt_tokens":3,"completion_tokens":4}}`)
	m := NewOpenAICompat("m", srv.URL, "")
	res, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}},
		map[string]any{"max_tokens": 2048})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if res.StopReason != "length" || !IsMaxTokensStop(res.StopReason) {
		t.Fatalf("want finish_reason=length, got %q", res.StopReason)
	}
	if cap.Body["max_tokens"] != float64(2048) {
		t.Fatalf("want max_tokens=2048 in payload, got %v", cap.Body["max_tokens"])
	}
}

func TestIsContextOverflow(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"plain error", errors.New("context_length_exceeded"), false},
		{"400 openai overflow", NewStatusError(400, []byte(`{"error":{"code":"context_length_exceeded"}}`), "HTTP 400", nil), true},
		{"400 anthropic too long", NewStatusError(400, []byte(`{"error":{"message":"prompt is too long: 210000 tokens > 200000 maximum"}}`), "HTTP 400", nil), true},
		{"400 zhipu 1261", NewStatusError(400, []byte(`{"error":{"code":"1261","message":"input too long"}}`), "HTTP 400", nil), true},
		{"413 payload too large", NewStatusError(413, []byte(`input is too long`), "HTTP 413", nil), true},
		{"400 unrelated bad request", NewStatusError(400, []byte(`{"error":{"message":"invalid model"}}`), "HTTP 400", nil), false},
		{"401 auth error", NewStatusError(401, []byte(`context_length_exceeded`), "HTTP 401", nil), false},
		{"500 server error", NewStatusError(500, []byte(`maximum context length`), "HTTP 500", nil), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsContextOverflow(tc.err); got != tc.want {
				t.Fatalf("IsContextOverflow(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

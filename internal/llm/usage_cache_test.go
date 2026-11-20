package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Usage 新字段 omitempty:旧 JSONL 无字段可读,新字段能往返(#39)。
func TestUsageJSONCacheFields(t *testing.T) {
	var old Usage
	if err := json.Unmarshal([]byte(`{"input":10,"output":5}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Input != 10 || old.Output != 5 || old.CacheRead != 0 || old.CacheCreation != 0 {
		t.Fatalf("旧 JSONL 应正常读: %+v", old)
	}
	var fresh Usage
	if err := json.Unmarshal([]byte(`{"input":30,"output":5,"cache_read":15,"cache_creation":5}`), &fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.CacheRead != 15 || fresh.CacheCreation != 5 || fresh.Input != 30 {
		t.Fatalf("新字段应读出: %+v", fresh)
	}
	b, err := json.Marshal(Usage{Input: 1, Output: 2})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "cache_") {
		t.Fatalf("零缓存字段应 omitempty: %s", b)
	}
}

// Anthropic 非流式:Input = input + cache_read + cache_creation(#39)。
func TestAnthropicNonStreamCacheUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"m","type":"message","role":"assistant",
			"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","model":"m",
			"usage":{"input_tokens":100,"output_tokens":10,
				"cache_read_input_tokens":800,"cache_creation_input_tokens":100}}`))
	}))
	defer srv.Close()
	res, err := NewAnthropicWithBaseURL("m", srv.URL).Generate(context.Background(), "s", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage.Input != 1000 || res.Usage.CacheRead != 800 || res.Usage.CacheCreation != 100 || res.Usage.Output != 10 {
		t.Fatalf("Anthropic 总 prompt 口径错: %+v", res.Usage)
	}
}

// OpenAI-compat:cached_tokens 是 prompt_tokens 子集,只填 CacheRead,不重复加。
func TestOpenAICompatCacheUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],
			"usage":{"prompt_tokens":1000,"completion_tokens":9,
				"prompt_tokens_details":{"cached_tokens":400}}}`))
	}))
	defer srv.Close()
	res, err := NewOpenAICompat("m", srv.URL, "").Generate(context.Background(), "s", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage.Input != 1000 || res.Usage.CacheRead != 400 {
		t.Fatalf("OpenAI cached 是子集,不应加进 Input: %+v", res.Usage)
	}
}

// Anthropic 流式:message_start 映射 cache;message_delta 只带 output 时不抹旧值。
func TestAnthropicStreamCacheMerge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(w, []sseEvent{
			{"message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":100,"output_tokens":1,"cache_read_input_tokens":800,"cache_creation_input_tokens":100}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			// delta 只带 output:不能把 start 的 input/cache 抹成零
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":28}}`},
			{"message_stop", `{"type":"message_stop"}`},
		})
	}))
	defer srv.Close()
	seq, err := NewAnthropicWithBaseURL("m", srv.URL).GenerateStream(context.Background(), "s", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var usage Usage
	for ev := range seq {
		if ev.Kind == EventUsage {
			usage = ev.Usage
		}
	}
	if usage.Input != 1000 || usage.CacheRead != 800 || usage.CacheCreation != 100 || usage.Output != 28 {
		t.Fatalf("流式合并丢缓存: %+v", usage)
	}
}

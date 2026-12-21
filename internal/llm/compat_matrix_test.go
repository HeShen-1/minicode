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
	"sync/atomic"
	"testing"
	"time"
)

// compatPreset 对齐 internal/config/runtime.go 的五家内置预设，
// 用本地 httptest.Server 端到端验证 NewProvider(..., WithRetries(...)) 全链路行为。
type compatPreset struct {
	name      string
	protocol  string
	model     string
	apiKeyEnv string
	wantPath  string
}

var allCompatPresets = []compatPreset{
	{name: "anthropic", protocol: "anthropic", model: "claude-sonnet-4-6", apiKeyEnv: "ANTHROPIC_API_KEY", wantPath: "/v1/messages"},
	{name: "openai", protocol: "openai-compat", model: "gpt-5", apiKeyEnv: "OPENAI_API_KEY", wantPath: "/chat/completions"},
	{name: "deepseek", protocol: "openai-compat", model: "deepseek-chat", apiKeyEnv: "DEEPSEEK_API_KEY", wantPath: "/chat/completions"},
	{name: "glm", protocol: "openai-compat", model: "glm-4.7", apiKeyEnv: "GLM_API_KEY", wantPath: "/chat/completions"},
	{name: "openrouter", protocol: "openai-compat", model: "openai/gpt-5", apiKeyEnv: "OPENROUTER_API_KEY", wantPath: "/chat/completions"},
}

func presetByName(t *testing.T, name string) compatPreset {
	t.Helper()
	for _, p := range allCompatPresets {
		if p.name == name {
			return p
		}
	}
	t.Fatalf("unknown preset %q", name)
	return compatPreset{}
}

// newPresetModel 通过生产工厂 NewProvider(..., WithRetries(...)) 构造模型，
// 并把退避调到毫秒级以保持离线测试快速且确定。
func newPresetModel(t *testing.T, p compatPreset, baseURL string, retries int) LanguageModel {
	t.Helper()
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv(p.apiKeyEnv, "sk-matrix-"+p.name)
	m, err := NewProvider(p.protocol, p.model, baseURL, p.apiKeyEnv, WithRetries(retries))
	if err != nil {
		t.Fatalf("NewProvider(%s): %v", p.name, err)
	}
	if r, ok := m.(*retried); ok {
		r.policy.baseDelay = time.Millisecond
		r.policy.maxDelay = 2 * time.Millisecond
	}
	return m
}

func assertNoDoneAfterError(t *testing.T, events []StreamEvent) {
	t.Helper()
	seenErr := false
	for i, ev := range events {
		if seenErr {
			t.Fatalf("EventError 之后仍出现事件[%d]: %+v (全部: %+v)", i, ev, events)
		}
		if ev.Kind == EventError {
			seenErr = true
		}
	}
	if !seenErr {
		t.Fatalf("预期包含 EventError, got %+v", events)
	}
}

// ===== 1. 五家预设工具调用矩阵（流式 + 非流式 + 多工具 + 结果回传） =====

func TestCompatMatrixToolCalling(t *testing.T) {
	tools := []ToolInfo{
		{Name: "read_file", Description: "read a file", Properties: map[string]any{"path": map[string]any{"type": "string"}}, Required: []string{"path"}},
		{Name: "grep", Description: "search text", Properties: map[string]any{"pattern": map[string]any{"type": "string"}}, Required: []string{"pattern"}},
	}
	wantCalls := []ToolCall{
		{ID: "call_read_1", Name: "read_file", Input: map[string]any{"path": "main.go"}},
		{ID: "call_grep_2", Name: "grep", Input: map[string]any{"pattern": "TODO"}},
	}

	for _, p := range allCompatPresets {
		t.Run(p.name, func(t *testing.T) {
			var reqCount atomic.Int32
			var captured []map[string]any
			var paths []string
			var auths []string

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var body map[string]any
				_ = json.Unmarshal(raw, &body)
				captured = append(captured, body)
				paths = append(paths, r.URL.Path)
				auths = append(auths, r.Header.Get("Authorization")+r.Header.Get("x-api-key"))

				turn := reqCount.Add(1)
				stream, _ := body["stream"].(bool)
				if p.protocol == "anthropic" {
					serveAnthropicToolFixture(w, stream, turn == 1)
					return
				}
				serveCompatToolFixture(w, p.name, stream, turn == 1)
			}))
			t.Cleanup(srv.Close)

			m := newPresetModel(t, p, srv.URL, 1)
			msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "检查 main.go 和 TODO"}}}}

			// 流式第 1 轮：多工具 + 分片 JSON 参数（GLM 带中间 finish_reason:""；OpenRouter 带注释心跳）。
			seq, err := m.GenerateStream(context.Background(), "sys", tools, msgs, nil)
			if err != nil {
				t.Fatalf("GenerateStream turn 1: %v", err)
			}
			var gotCalls []ToolCall
			var doneReason string
			for ev := range seq {
				switch ev.Kind {
				case EventError:
					t.Fatalf("unexpected stream error: %v", ev.Err)
				case EventToolCall:
					gotCalls = append(gotCalls, ev.Call)
				case EventDone:
					doneReason = ev.StopReason
				}
			}
			if !reflect.DeepEqual(gotCalls, wantCalls) {
				t.Fatalf("streaming tool calls mismatch:\n got %+v\nwant %+v", gotCalls, wantCalls)
			}
			wantStop := "tool_calls"
			if p.protocol == "anthropic" {
				wantStop = "tool_use"
			}
			if doneReason != wantStop {
				t.Fatalf("stop_reason = %q, want %q", doneReason, wantStop)
			}

			// 流式第 2 轮：回传 tool_result 获取流式最终回答，验证协议线缆上的工具结果配对。
			round2Msgs := append(msgs,
				Message{Role: "assistant", Blocks: []Block{
					{Type: BlockToolCall, ID: wantCalls[0].ID, Name: wantCalls[0].Name, Input: wantCalls[0].Input},
					{Type: BlockToolCall, ID: wantCalls[1].ID, Name: wantCalls[1].Name, Input: wantCalls[1].Input},
				}},
				Message{Role: "user", Blocks: []Block{
					{Type: BlockToolResult, ID: wantCalls[0].ID, Text: "package main"},
					{Type: BlockToolResult, ID: wantCalls[1].ID, Text: "main.go:3: // TODO"},
				}},
			)
			seq2, err := m.GenerateStream(context.Background(), "sys", tools, round2Msgs, nil)
			if err != nil {
				t.Fatalf("GenerateStream turn 2: %v", err)
			}
			var streamAns strings.Builder
			for ev := range seq2 {
				switch ev.Kind {
				case EventError:
					t.Fatalf("unexpected turn 2 stream error: %v", ev.Err)
				case EventTextDelta:
					streamAns.WriteString(ev.Text)
				}
			}
			if streamAns.String() != "已完成检查" {
				t.Fatalf("turn 2 stream text = %q, want %q", streamAns.String(), "已完成检查")
			}

			// 非流式第 3/4 轮：多工具 + tool_result 回传，且不发送 stream_options。
			reqCount.Store(0)
			resNS, err := m.Generate(context.Background(), "sys", tools, msgs, nil)
			if err != nil {
				t.Fatalf("Generate non-stream tools: %v", err)
			}
			if !reflect.DeepEqual(resNS.ToolCalls, wantCalls) {
				t.Fatalf("non-stream tool calls mismatch:\n got %+v\nwant %+v", resNS.ToolCalls, wantCalls)
			}
			resNS2, err := m.Generate(context.Background(), "sys", tools, round2Msgs, nil)
			if err != nil {
				t.Fatalf("Generate non-stream turn 2: %v", err)
			}
			if resNS2.Text != "已完成检查" {
				t.Fatalf("non-stream turn 2 text = %q, want %q", resNS2.Text, "已完成检查")
			}

			// 校验路由路径、鉴权头、turn-2 tool_result 线缆配对与 stream_options 契约。
			for i, path := range paths {
				if path != p.wantPath {
					t.Errorf("req %d path = %q, want %q", i, path, p.wantPath)
				}
				if !strings.Contains(auths[i], "sk-matrix-"+p.name) {
					t.Errorf("req %d missing preset credential in header, got %q", i, auths[i])
				}
			}
			wantToolResults := map[string]string{
				"call_read_1": "package main",
				"call_grep_2": "main.go:3: // TODO",
			}
			for _, idx := range []int{1, 3} {
				gotResults := extractTurnToolResults(t, p.protocol, captured[idx])
				if !reflect.DeepEqual(gotResults, wantToolResults) {
					t.Fatalf("req %d tool_result call_id→body mismatch:\n got %+v\nwant %+v", idx, gotResults, wantToolResults)
				}
			}
			if p.protocol == "openai-compat" {
				so, _ := captured[0]["stream_options"].(map[string]any)
				if so["include_usage"] != true {
					t.Fatalf("streaming request must set stream_options.include_usage=true, got %v", captured[0]["stream_options"])
				}
				if _, exists := captured[2]["stream_options"]; exists {
					t.Fatalf("non-streaming request must omit stream_options, got %v", captured[2]["stream_options"])
				}
			}
		})
	}
}

func extractTurnToolResults(t *testing.T, protocol string, payload map[string]any) map[string]string {
	t.Helper()
	msgs, _ := payload["messages"].([]any)
	got := map[string]string{}
	for _, rawMsg := range msgs {
		msg, _ := rawMsg.(map[string]any)
		if protocol == "anthropic" {
			blocks, _ := msg["content"].([]any)
			for _, rawBlock := range blocks {
				b, _ := rawBlock.(map[string]any)
				if b["type"] != "tool_result" {
					continue
				}
				id, _ := b["tool_use_id"].(string)
				switch c := b["content"].(type) {
				case string:
					got[id] = c
				case []any:
					var sb strings.Builder
					for _, part := range c {
						pm, _ := part.(map[string]any)
						if txt, _ := pm["text"].(string); txt != "" {
							sb.WriteString(txt)
						}
					}
					got[id] = sb.String()
				}
			}
			continue
		}
		if msg["role"] == "tool" {
			id, _ := msg["tool_call_id"].(string)
			content, _ := msg["content"].(string)
			got[id] = content
		}
	}
	return got
}

func serveAnthropicToolFixture(w http.ResponseWriter, stream, firstTurn bool) {
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		if firstTurn {
			io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6","stop_reason":"tool_use","content":[`+
				`{"type":"tool_use","id":"call_read_1","name":"read_file","input":{"path":"main.go"}},`+
				`{"type":"tool_use","id":"call_grep_2","name":"grep","input":{"pattern":"TODO"}}`+
				`],"usage":{"input_tokens":20,"output_tokens":12}}`)
			return
		}
		io.WriteString(w, `{"id":"msg_2","type":"message","role":"assistant","model":"claude-sonnet-4-6","stop_reason":"end_turn","content":[{"type":"text","text":"已完成检查"}],"usage":{"input_tokens":30,"output_tokens":8}}`)
		return
	}
	if !firstTurn {
		writeSSE(w, []sseEvent{
			{"message_start", `{"type":"message_start","message":{"id":"msg_s2","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":30,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"已完成检查"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":8}}`},
			{"message_stop", `{"type":"message_stop"}`},
		})
		return
	}
	writeSSE(w, []sseEvent{
		{"message_start", `{"type":"message_start","message":{"id":"msg_s1","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":20,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_read_1","name":"read_file","input":{}}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"main.go\"}"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_grep_2","name":"grep","input":{}}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"pattern\":\"TODO\"}"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":1}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":15}}`},
		{"message_stop", `{"type":"message_stop"}`},
	})
}

func serveCompatToolFixture(w http.ResponseWriter, preset string, stream, firstTurn bool) {
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		if firstTurn {
			io.WriteString(w, `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[`+
				`{"id":"call_read_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"main.go\"}"}},`+
				`{"id":"call_grep_2","type":"function","function":{"name":"grep","arguments":"{\"pattern\":\"TODO\"}"}}`+
				`]}}],"usage":{"prompt_tokens":20,"completion_tokens":12}}`)
			return
		}
		io.WriteString(w, `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"已完成检查"}}],"usage":{"prompt_tokens":30,"completion_tokens":8}}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if !firstTurn {
		io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"已完成检查"},"finish_reason":"stop"}]}`+"\n\n")
		io.WriteString(w, `data: {"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":8}}`+"\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
		return
	}
	midFinish := "null"
	if preset == "glm" {
		// P0-1 回归：GLM 中间 chunk 常见 finish_reason:""（甚至带空白）不得提前冲刷半截参数。
		midFinish = `""`
	}
	lines := []string{}
	if preset == "openrouter" {
		lines = append(lines, `: OPENROUTER PROCESSING`)
	}
	lines = append(lines,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_read_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]},"finish_reason":`+midFinish+`}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"main.go\"}"}}]},"finish_reason":`+midFinish+`}]}`,
	)
	if preset == "glm" {
		lines = append(lines,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_grep_2","type":"function","function":{"name":"grep","arguments":"{\"pattern\":"}}]},"finish_reason":"   "}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"TODO\"}"}}]},"finish_reason":""}]}`,
		)
	} else {
		lines = append(lines,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_grep_2","type":"function","function":{"name":"grep","arguments":"{\"pattern\":\"TODO\"}"}}]},"finish_reason":null}]}`,
		)
	}
	if preset == "openrouter" {
		lines = append(lines, `: OPENROUTER PROCESSING`)
	}
	lines = append(lines,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":15}}`,
		`data: [DONE]`,
	)
	for _, ln := range lines {
		io.WriteString(w, ln+"\n\n")
	}
}

// ===== 2. OpenAI-compat 流式 tool_calls 边界场景 =====

func TestCompatMatrixStreamingToolCallEdgeCases(t *testing.T) {
	t.Run("reused_index_distinct_ids", func(t *testing.T) {
		srv, _ := newFakeOpenAIStream(t, []string{
			// 省略/复用 index:0，连续发送两个不同 id 的调用，且随后各自带无 id 的参数分片。
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]},"finish_reason":""}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.go\"}"}}]},"finish_reason":""}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_2","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]},"finish_reason":""}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"b.go\"}"}}]},"finish_reason":null}]}`,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		})
		m := newPresetModel(t, presetByName(t, "glm"), srv.URL, 0)
		seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		want := []StreamEvent{
			{Kind: EventToolCall, Call: ToolCall{ID: "call_1", Name: "read_file", Input: map[string]any{"path": "a.go"}}},
			{Kind: EventToolCall, Call: ToolCall{ID: "call_2", Name: "read_file", Input: map[string]any{"path": "b.go"}}},
			{Kind: EventDone, StopReason: "tool_calls"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v\nwant %+v", got, want)
		}
	})

	t.Run("chunked_and_echoed_function_name", func(t *testing.T) {
		srv, _ := newFakeOpenAIStream(t, []string{
			// idx 0 分片发送函数名；idx 1 重复回显完整函数名。
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"read","arguments":"{\"path\":"}}]}}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"_file","arguments":"\"x.go\"}"}}]}}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"c2","function":{"name":"grep","arguments":"{\"pattern\":"}}]}}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"name":"grep","arguments":"\"foo\"}"}}]}}]}`,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		})
		m := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 0)
		seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		want := []StreamEvent{
			{Kind: EventToolCall, Call: ToolCall{ID: "c1", Name: "read_file", Input: map[string]any{"path": "x.go"}}},
			{Kind: EventToolCall, Call: ToolCall{ID: "c2", Name: "grep", Input: map[string]any{"pattern": "foo"}}},
			{Kind: EventDone, StopReason: "tool_calls"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v\nwant %+v", got, want)
		}
	})

	t.Run("single_error_stops_stream_without_done", func(t *testing.T) {
		srv, _ := newFakeOpenAIStream(t, []string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c_bad","function":{"name":"write_file","arguments":"{broken"}}]},"finish_reason":"tool_calls"}]}`,
			// 错误之后的尾部 chunk 和 [DONE] 必须全部忽略，绝不二次发 EventError 或 EventDone。
			`data: {"choices":[{"index":0,"delta":{"content":"should not emit"},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
		})
		m := newPresetModel(t, presetByName(t, "openai"), srv.URL, 0)
		seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		assertNoDoneAfterError(t, got)
		if len(got) != 1 || !strings.Contains(got[0].Err.Error(), "c_bad") {
			t.Fatalf("want single EventError for c_bad, got %+v", got)
		}
	})

	// P1-1 回归：非字符串 finish_reason（0 / {} / false / []）不得提前冲刷半截工具参数。
	t.Run("non_string_finish_reason_ignored", func(t *testing.T) {
		srv, _ := newFakeOpenAIStream(t, []string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c_ns","function":{"name":"read_file","arguments":"{\"path\":"}}]},"finish_reason":0}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"ok"}}]},"finish_reason":{}}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":".go\"}"}}]},"finish_reason":false}]}`,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":[]}]}`,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		})
		m := newPresetModel(t, presetByName(t, "glm"), srv.URL, 0)
		seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		want := []StreamEvent{
			{Kind: EventToolCall, Call: ToolCall{ID: "c_ns", Name: "read_file", Input: map[string]any{"path": "ok.go"}}},
			{Kind: EventDone, StopReason: "tool_calls"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("non-string finish_reason broke stream:\n got %+v\nwant %+v", got, want)
		}
	})

	// P1-2 回归：消费方在 [DONE] 后 acc.finish() 产出的首个事件处 break 不得触发 iter.Seq panic。
	t.Run("consumer_break_after_done_no_panic", func(t *testing.T) {
		srv, _ := newFakeOpenAIStream(t, []string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c_brk","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]},"finish_reason":null}]}`,
			`data: [DONE]`,
		})
		m := newPresetModel(t, presetByName(t, "openai"), srv.URL, 0)
		seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for ev := range seq {
			seen++
			if ev.Kind != EventToolCall || ev.Call.ID != "c_brk" {
				t.Fatalf("unexpected first finish event: %+v", ev)
			}
			break
		}
		if seen != 1 {
			t.Fatalf("seen = %d, want 1", seen)
		}
	})
}

// ===== 3. 五家预设推理 / 思考字段矩阵（流式 + 非流式） =====

func TestCompatMatrixReasoningAndThinking(t *testing.T) {
	t.Run("anthropic_thinking_and_signature", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), `"stream":true`) {
				writeSSE(w, []sseEvent{
					{"message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}`},
					{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`},
					{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"逐步推导"}}`},
					{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-anthropic"}}`},
					{"content_block_stop", `{"type":"content_block_stop","index":0}`},
					{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`},
					{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"最终答案"}}`},
					{"content_block_stop", `{"type":"content_block_stop","index":1}`},
					{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9}}`},
					{"message_stop", `{"type":"message_stop"}`},
				})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"m2","type":"message","role":"assistant","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"非流式思考","signature":"sig-ns"},{"type":"text","text":"最终答案"}],"usage":{"input_tokens":10,"output_tokens":9}}`)
		}))
		t.Cleanup(srv.Close)

		m := newPresetModel(t, presetByName(t, "anthropic"), srv.URL, 0)
		seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, map[string]any{"thinking": true})
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		want := []StreamEvent{
			{Kind: EventThinkingDelta, Text: "逐步推导"},
			{Kind: EventThinking, Thinking: ThinkingBlock{Text: "逐步推导", Signature: "sig-anthropic"}},
			{Kind: EventTextDelta, Text: "最终答案"},
			{Kind: EventUsage, Usage: Usage{InputKnown: true, OutputKnown: true, Input: 10, Output: 9}},
			{Kind: EventDone, StopReason: "end_turn"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v\nwant %+v", got, want)
		}

		res, err := m.Generate(context.Background(), "sys", nil, hi, map[string]any{"thinking": true})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Thinking) != 1 || res.Thinking[0].Text != "非流式思考" || res.Thinking[0].Signature != "sig-ns" || res.Text != "最终答案" {
			t.Fatalf("non-stream thinking mismatch: %+v", res)
		}
	})

	for _, tc := range []struct {
		preset        string
		streamLines   []string
		nonStreamBody string
		wantStream    string
		wantNonStream string
	}{
		{
			preset: "deepseek",
			streamLines: []string{
				`data: {"choices":[{"index":0,"delta":{"reasoning_content":"深度分析"},"finish_reason":null}]}`,
				`data: {"choices":[{"index":0,"delta":{"content":"结论"},"finish_reason":"stop"}]}`,
				`data: [DONE]`,
			},
			nonStreamBody: `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","reasoning_content":"非流式深度分析","content":"结论"}}],"usage":{"prompt_tokens":5,"completion_tokens":4}}`,
			wantStream:    "深度分析",
			wantNonStream: "非流式深度分析",
		},
		{
			preset: "glm",
			streamLines: []string{
				`data: {"choices":[{"index":0,"delta":{"reasoning_content":"智谱推理"},"finish_reason":""}]}`,
				`data: {"choices":[{"index":0,"delta":{"content":"结论"},"finish_reason":"stop"}]}`,
				`data: [DONE]`,
			},
			nonStreamBody: `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","reasoning_content":"非流式智谱推理","reasoning":"重复忽略","content":"结论"}}],"usage":{"prompt_tokens":5,"completion_tokens":4}}`,
			wantStream:    "智谱推理",
			wantNonStream: "非流式智谱推理",
		},
		{
			preset: "openrouter",
			streamLines: []string{
				`: OPENROUTER PROCESSING`,
				`data: {"choices":[{"index":0,"delta":{"reasoning":"路由思考"},"finish_reason":null}]}`,
				`: OPENROUTER PROCESSING`,
				`data: {"choices":[{"index":0,"delta":{"content":"结论"},"finish_reason":"stop"}]}`,
				`data: [DONE]`,
			},
			nonStreamBody: `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","reasoning":[{"type":"reasoning","text":"非流式路由思考"}],"content":"结论"}}],"usage":{"prompt_tokens":5,"completion_tokens":4}}`,
			wantStream:    "路由思考",
			wantNonStream: "非流式路由思考",
		},
	} {
		t.Run(tc.preset, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(string(raw), `"stream":true`) {
					w.Header().Set("Content-Type", "text/event-stream")
					for _, ln := range tc.streamLines {
						io.WriteString(w, ln+"\n\n")
					}
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tc.nonStreamBody)
			}))
			t.Cleanup(srv.Close)

			m := newPresetModel(t, presetByName(t, tc.preset), srv.URL, 0)
			seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := collectStream(t, seq)
			want := []StreamEvent{
				{Kind: EventThinkingDelta, Text: tc.wantStream},
				{Kind: EventTextDelta, Text: "结论"},
				{Kind: EventDone, StopReason: "stop"},
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("stream mismatch:\n got %+v\nwant %+v", got, want)
			}

			res, err := m.Generate(context.Background(), "sys", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Thinking) != 1 || res.Thinking[0].Text != tc.wantNonStream || res.Text != "结论" {
				t.Fatalf("non-stream thinking mismatch: %+v", res)
			}
		})
	}

	t.Run("openai_reasoning_effort_wire", func(t *testing.T) {
		var gotEffort string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			gotEffort, _ = body["reasoning_effort"].(string)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
		}))
		t.Cleanup(srv.Close)

		m := newPresetModel(t, presetByName(t, "openai"), srv.URL, 0)
		res, err := m.Generate(context.Background(), "sys", nil, hi, map[string]any{"reasoning_effort": "medium"})
		if err != nil {
			t.Fatal(err)
		}
		if gotEffort != "medium" || res.Text != "ok" || len(res.Thinking) != 0 {
			t.Fatalf("effort=%q res=%+v", gotEffort, res)
		}
	})

	// P2-2 回归：空 text parts 数组不得拼出 "\n" 并遮蔽回落字段 reasoning。
	t.Run("empty_parts_do_not_shadow_reasoning_fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), `"stream":true`) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"reasoning_content":[{"type":"text","text":""},{"type":"text","text":""}],"reasoning":"回落推理"},"finish_reason":null}]}`+"\n\n")
				io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":[{"type":"text","text":""},{"type":"text","text":"正文"}]},"finish_reason":"stop"}]}`+"\n\n")
				io.WriteString(w, "data: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","reasoning_content":[{"type":"text","text":""},{"type":"text","text":""}],"reasoning":"非流式回落推理","content":[{"type":"text","text":""},{"type":"text","text":"正文"}]}}],"usage":{"prompt_tokens":2,"completion_tokens":3}}`)
		}))
		t.Cleanup(srv.Close)

		m := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 0)
		seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		want := []StreamEvent{
			{Kind: EventThinkingDelta, Text: "回落推理"},
			{Kind: EventTextDelta, Text: "正文"},
			{Kind: EventDone, StopReason: "stop"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("empty parts stream mismatch:\n got %+v\nwant %+v", got, want)
		}

		res, err := m.Generate(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Thinking) != 1 || res.Thinking[0].Text != "非流式回落推理" || res.Text != "正文" {
			t.Fatalf("empty parts non-stream mismatch: %+v", res)
		}
	})
}

// ===== 4. 五家预设用量与缓存 Token 矩阵 =====

func TestCompatMatrixUsageAndCacheTokens(t *testing.T) {
	cases := []struct {
		name      string
		preset    string
		usageJSON string
		want      Usage
	}{
		{
			name:      "openai_cached_tokens",
			preset:    "openai",
			usageJSON: `{"prompt_tokens":1000,"completion_tokens":50,"prompt_tokens_details":{"cached_tokens":400}}`,
			want:      Usage{InputKnown: true, OutputKnown: true, CacheReadKnown: true, Input: 1000, Output: 50, CacheRead: 400},
		},
		{
			name:      "openai_explicit_zero_cached",
			preset:    "openai",
			usageJSON: `{"prompt_tokens":100,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":0}}`,
			want:      Usage{InputKnown: true, OutputKnown: true, CacheReadKnown: true, Input: 100, Output: 10, CacheRead: 0},
		},
		{
			name:      "deepseek_prompt_cache_hit_tokens",
			preset:    "deepseek",
			usageJSON: `{"prompt_tokens":900,"completion_tokens":40,"prompt_cache_hit_tokens":320,"prompt_cache_miss_tokens":580}`,
			want:      Usage{InputKnown: true, OutputKnown: true, CacheReadKnown: true, Input: 900, Output: 40, CacheRead: 320},
		},
		{
			name:      "deepseek_explicit_zero_cache_hit",
			preset:    "deepseek",
			usageJSON: `{"prompt_tokens":200,"completion_tokens":15,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":200}`,
			want:      Usage{InputKnown: true, OutputKnown: true, CacheReadKnown: true, Input: 200, Output: 15, CacheRead: 0},
		},
		{
			name:      "glm_unknown_cache",
			preset:    "glm",
			usageJSON: `{"prompt_tokens":150,"completion_tokens":25}`,
			want:      Usage{InputKnown: true, OutputKnown: true, CacheReadKnown: false, Input: 150, Output: 25},
		},
		{
			name:      "openrouter_cached_tokens_priority_over_top_level",
			preset:    "openrouter",
			usageJSON: `{"prompt_tokens":500,"completion_tokens":30,"prompt_cache_hit_tokens":100,"prompt_tokens_details":{"cached_tokens":250}}`,
			want:      Usage{InputKnown: true, OutputKnown: true, CacheReadKnown: true, Input: 500, Output: 30, CacheRead: 250},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sawStreamOptions bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(string(raw), `"stream":true`) {
					var body map[string]any
					_ = json.Unmarshal(raw, &body)
					so, _ := body["stream_options"].(map[string]any)
					sawStreamOptions = so["include_usage"] == true
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
					io.WriteString(w, `data: {"choices":[],"usage":`+tc.usageJSON+`}`+"\n\n")
					io.WriteString(w, "data: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":`+tc.usageJSON+`}`)
			}))
			t.Cleanup(srv.Close)

			m := newPresetModel(t, presetByName(t, tc.preset), srv.URL, 0)
			res, err := m.Generate(context.Background(), "sys", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.Usage != tc.want {
				t.Fatalf("non-stream usage = %+v, want %+v", res.Usage, tc.want)
			}

			seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			var gotUsage Usage
			for ev := range seq {
				if ev.Kind == EventUsage {
					gotUsage = ev.Usage
				}
			}
			if !sawStreamOptions {
				t.Fatal("streaming request did not include stream_options.include_usage=true")
			}
			if gotUsage != tc.want {
				t.Fatalf("stream usage = %+v, want %+v", gotUsage, tc.want)
			}
		})
	}

	t.Run("anthropic_cache_read_and_creation", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeSSE(w, []sseEvent{
				{"message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","content":[],"usage":{"input_tokens":50,"output_tokens":1,"cache_read_input_tokens":600,"cache_creation_input_tokens":150}}}`},
				{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
				{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
				{"content_block_stop", `{"type":"content_block_stop","index":0}`},
				{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":20}}`},
				{"message_stop", `{"type":"message_stop"}`},
			})
		}))
		t.Cleanup(srv.Close)

		m := newPresetModel(t, presetByName(t, "anthropic"), srv.URL, 0)
		seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		var got Usage
		for ev := range seq {
			if ev.Kind == EventUsage {
				got = ev.Usage
			}
		}
		want := Usage{
			InputKnown: true, OutputKnown: true, CacheReadKnown: true, CacheCreationKnown: true,
			Input: 800, Output: 20, CacheRead: 600, CacheCreation: 150,
		}
		if got != want {
			t.Fatalf("anthropic usage = %+v, want %+v", got, want)
		}
	})
}

// ===== 5. 五家预设错误分类、重试与超窗矩阵 =====

func TestCompatMatrixErrorClassificationAndRetry(t *testing.T) {
	t.Run("rate_limit_429_retry_and_retry_after_cap", func(t *testing.T) {
		// Anthropic 429 带 retry-after-ms 遵守等待提示并成功恢复。
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if hits.Add(1) == 1 {
				w.Header().Set("retry-after-ms", "15")
				w.WriteHeader(http.StatusTooManyRequests)
				io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
				return
			}
			io.WriteString(w, anthropicOK)
		}))
		t.Cleanup(srv.Close)

		var notices []RetryNotice
		ctx := WithRetryNotify(context.Background(), func(n RetryNotice) { notices = append(notices, n) })
		m := newPresetModel(t, presetByName(t, "anthropic"), srv.URL, 2)
		res, err := m.Generate(ctx, "sys", nil, hi, nil)
		if err != nil || res.Text != "ok" || hits.Load() != 2 {
			t.Fatalf("anthropic 429 retry failed: res=%+v err=%v hits=%d", res, err, hits.Load())
		}
		if len(notices) != 1 || notices[0].Delay < 15*time.Millisecond {
			t.Fatalf("retry-after-ms not honored: notices=%+v", notices)
		}

		// 其余四家 OpenAI-compat 预设的瞬时 429 均能自动重试恢复。
		for _, name := range []string{"openai", "deepseek", "glm", "openrouter"} {
			t.Run(name+"_429_transient", func(t *testing.T) {
				srv429, c := flakyServer(t, 1, http.StatusTooManyRequests, `{"error":{"type":"rate_limit_error","message":"too many requests"}}`, chatOK)
				pm := newPresetModel(t, presetByName(t, name), srv429.URL, 2)
				res, err := pm.Generate(context.Background(), "sys", nil, hi, nil)
				if err != nil || res.Text != "ok" || c.Load() != 2 {
					t.Fatalf("%s 429 retry failed: res=%+v err=%v hits=%d", name, res, err, c.Load())
				}
			})
		}

		// Retry-After 超过 60s 上限 → 立即停止不等待。
		var capHits atomic.Int32
		srvCap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capHits.Add(1)
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"message":"rate limit reset in 2m"}}`)
		}))
		t.Cleanup(srvCap.Close)
		_, err = newPresetModel(t, presetByName(t, "openai"), srvCap.URL, 3).Generate(context.Background(), "sys", nil, hi, nil)
		if err == nil || !strings.Contains(err.Error(), "不再重试") || capHits.Load() != 1 {
			t.Fatalf("long Retry-After must stop immediately: err=%v hits=%d", err, capHits.Load())
		}
	})

	t.Run("quota_429_non_retryable", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			preset string
			status int
			body   string
		}{
			{"openai_insufficient_quota", "openai", 429, `{"error":{"code":"insufficient_quota","message":"You exceeded your current quota"}}`},
			{"openai_billing", "openai", 429, `{"error":{"message":"Your account billing limit was reached"}}`},
			{"glm_1308_http429", "glm", 429, `{"error":{"code":"1308","message":"该模型调用额度已达上限"}}`},
			{"glm_1308_http200_json", "glm", 200, `{"error":{"code":"1308","message":"该模型调用额度已达上限"}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv, hits := flakyServer(t, 5, tc.status, tc.body, chatOK)
				_, err := newPresetModel(t, presetByName(t, tc.preset), srv.URL, 3).Generate(context.Background(), "sys", nil, hi, nil)
				if err == nil || hits.Load() != 1 {
					t.Fatalf("%s must fail fast without retry: err=%v hits=%d", tc.name, err, hits.Load())
				}
			})
		}
	})

	t.Run("transient_5xx_and_anthropic_overloaded", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			preset   string
			statuses []int
			body     string
		}{
			{"openai_500_502", "openai", []int{500, 502}, `{"error":{"type":"server_error","message":"upstream"}}`},
			{"deepseek_503", "deepseek", []int{503}, `{"error":{"message":"service unavailable"}}`},
			{"anthropic_529", "anthropic", []int{529}, glmOverloaded},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					n := int(hits.Add(1))
					if n <= len(tc.statuses) {
						w.WriteHeader(tc.statuses[n-1])
						io.WriteString(w, tc.body)
						return
					}
					if tc.preset == "anthropic" {
						io.WriteString(w, anthropicOK)
					} else {
						io.WriteString(w, chatOK)
					}
				}))
				t.Cleanup(srv.Close)

				res, err := newPresetModel(t, presetByName(t, tc.preset), srv.URL, 3).Generate(context.Background(), "sys", nil, hi, nil)
				if err != nil || res.Text != "ok" || int(hits.Load()) != len(tc.statuses)+1 {
					t.Fatalf("%s failed: res=%+v err=%v hits=%d", tc.name, res, err, hits.Load())
				}
			})
		}

		// Anthropic HTTP 200 SSE overloaded_error 在首段输出前自动重试。
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				writeSSE(w, []sseEvent{{"error", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}})
				return
			}
			writeSSE(w, []sseEvent{
				{"message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","content":[],"usage":{"input_tokens":3,"output_tokens":1}}}`},
				{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
				{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"recovered"}}`},
				{"content_block_stop", `{"type":"content_block_stop","index":0}`},
				{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`},
				{"message_stop", `{"type":"message_stop"}`},
			})
		}))
		t.Cleanup(srv.Close)
		seq, err := newPresetModel(t, presetByName(t, "anthropic"), srv.URL, 2).GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		if hits.Load() != 2 || len(got) != 3 || got[0].Text != "recovered" || got[2].Kind != EventDone {
			t.Fatalf("anthropic SSE overloaded retry failed: hits=%d got=%+v", hits.Load(), got)
		}
	})

	t.Run("http200_sse_midstream_errors", func(t *testing.T) {
		// P0-2：OpenRouter 首段输出前的 HTTP 200 SSE 429/502 自动重试恢复。
		for _, tc := range []struct {
			name string
			code int
			body string
		}{
			{"openrouter_pre_delta_429", 429, `{"error":{"code":429,"message":"Provider rate limited"}}`},
			{"openrouter_pre_delta_502", 502, `{"error":{"code":502,"message":"Bad gateway from upstream"}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					if hits.Add(1) == 1 {
						io.WriteString(w, ": OPENROUTER PROCESSING\n\n")
						io.WriteString(w, "data: "+tc.body+"\n\n")
						io.WriteString(w, "data: [DONE]\n\n")
						return
					}
					io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"recovered"},"finish_reason":"stop"}]}`+"\n\n")
					io.WriteString(w, "data: [DONE]\n\n")
				}))
				t.Cleanup(srv.Close)

				seq, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2).GenerateStream(context.Background(), "sys", nil, hi, nil)
				if err != nil {
					t.Fatal(err)
				}
				got := collectStream(t, seq)
				if hits.Load() != 2 || len(got) != 2 || got[0].Text != "recovered" || got[1].Kind != EventDone {
					t.Fatalf("code %d pre-delta retry failed: hits=%d got=%+v", tc.code, hits.Load(), got)
				}
			})
		}

		// OpenRouter HTTP 200 SSE 402 与 GLM HTTP 200 SSE 1308 额度耗尽：不重试且无 EventDone。
		for _, tc := range []struct {
			name   string
			preset string
			body   string
			status int
		}{
			{"openrouter_sse_402_credits", "openrouter", `{"error":{"code":402,"message":"Insufficient credits"}}`, 402},
			{"glm_sse_1308_quota", "glm", `{"error":{"code":"1308","message":"该模型调用额度已达上限"}}`, 429},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var h atomic.Int32
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					h.Add(1)
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, "data: "+tc.body+"\n\n")
					io.WriteString(w, "data: [DONE]\n\n")
				}))
				t.Cleanup(s.Close)
				seq, err := newPresetModel(t, presetByName(t, tc.preset), s.URL, 3).GenerateStream(context.Background(), "sys", nil, hi, nil)
				if err != nil {
					t.Fatal(err)
				}
				evs := collectStream(t, seq)
				assertNoDoneAfterError(t, evs)
				var se *StatusError
				if h.Load() != 1 || len(evs) != 1 || !errors.As(evs[0].Err, &se) || se.Status != tc.status {
					t.Fatalf("%s: hits=%d evs=%+v", tc.name, h.Load(), evs)
				}
			})
		}

		// OpenRouter 已有输出后的 HTTP 200 SSE 502 不得重放，且 Error 后绝无 Done。
		var postHits atomic.Int32
		srvPost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			postHits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"半截输出"},"finish_reason":null}]}`+"\n\n")
			io.WriteString(w, `data: {"error":{"code":502,"message":"Upstream stream broke"}}`+"\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
		}))
		t.Cleanup(srvPost.Close)
		seq, err := newPresetModel(t, presetByName(t, "openrouter"), srvPost.URL, 3).GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		assertNoDoneAfterError(t, got)
		var se *StatusError
		if postHits.Load() != 1 || len(got) != 2 || got[0].Text != "半截输出" || !errors.As(got[1].Err, &se) || se.Status != 502 {
			t.Fatalf("post-delta mid-stream error wrong: hits=%d got=%+v", postHits.Load(), got)
		}

		// HTTP 200 SSE 纯字符串错误与原始 JSON 回退：报错且不重试、无 Done。
		for _, payload := range []string{`{"error":"upstream timeout"}`, `{"error":["unexpected",42]}`} {
			var h atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "data: "+payload+"\n\n")
				io.WriteString(w, "data: [DONE]\n\n")
			}))
			t.Cleanup(s.Close)
			seq, err := newPresetModel(t, presetByName(t, "openrouter"), s.URL, 2).GenerateStream(context.Background(), "sys", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			evs := collectStream(t, seq)
			assertNoDoneAfterError(t, evs)
			if h.Load() != 1 || len(evs) != 1 {
				t.Fatalf("payload %s: hits=%d evs=%+v", payload, h.Load(), evs)
			}
		}

		// GLM HTTP 200 JSON 429 在非流式与流式请求上均可重试恢复。
		var glmHits atomic.Int32
		srvGLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if glmHits.Add(1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"error":{"code":429,"message":"rate limited on http 200"}}`)
				return
			}
			if strings.Contains(string(raw), `"stream":true`) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
				io.WriteString(w, "data: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, chatOK)
		}))
		t.Cleanup(srvGLM.Close)
		gm := newPresetModel(t, presetByName(t, "glm"), srvGLM.URL, 2)
		if res, err := gm.Generate(context.Background(), "sys", nil, hi, nil); err != nil || res.Text != "ok" || glmHits.Load() != 2 {
			t.Fatalf("glm HTTP 200 429 Generate retry failed: res=%+v err=%v hits=%d", res, err, glmHits.Load())
		}
		glmHits.Store(0)
		s2, err := gm.GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatalf("glm HTTP 200 JSON 429 GenerateStream retry failed: %v", err)
		}
		evs := collectStream(t, s2)
		if glmHits.Load() != 2 || len(evs) != 2 || evs[0].Text != "ok" || evs[1].Kind != EventDone {
			t.Fatalf("glm HTTP 200 JSON 429 stream retry wrong: hits=%d evs=%+v", glmHits.Load(), evs)
		}
	})

	t.Run("context_overflow_all_five_presets", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			preset string
			status int
			sse    bool
			body   string
		}{
			{"anthropic_400", "anthropic", 400, false, `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`},
			{"openai_400", "openai", 400, false, `{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"This model's maximum context length is 128000 tokens"}}`},
			{"deepseek_400", "deepseek", 400, false, `{"error":{"type":"invalid_request_error","message":"This model's maximum context length is 65536 tokens"}}`},
			{"glm_400_1261", "glm", 400, false, `{"error":{"code":"1261","message":"Input length exceeds limit"}}`},
			{"glm_200_json_1261", "glm", 200, false, `{"error":{"code":"1261","message":"Input length exceeds limit"}}`},
			{"glm_200_sse_1261", "glm", 200, true, `{"error":{"code":"1261","message":"Input length exceeds limit"}}`},
			{"openrouter_400", "openrouter", 400, false, `{"error":{"code":400,"message":"This endpoint's maximum context length is 128000 tokens"}}`},
			{"openrouter_200_sse_400", "openrouter", 200, true, `{"error":{"code":400,"message":"This endpoint's maximum context length is 128000 tokens"}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					if tc.sse {
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, "data: "+tc.body+"\n\n")
						io.WriteString(w, "data: [DONE]\n\n")
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					io.WriteString(w, tc.body)
				}))
				t.Cleanup(srv.Close)

				m := newPresetModel(t, presetByName(t, tc.preset), srv.URL, 2)
				var gotErr error
				if tc.sse {
					seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
					if err != nil {
						t.Fatal(err)
					}
					evs := collectStream(t, seq)
					assertNoDoneAfterError(t, evs)
					gotErr = evs[0].Err
				} else {
					_, gotErr = m.Generate(context.Background(), "sys", nil, hi, nil)
				}
				if gotErr == nil || !IsContextOverflow(gotErr) || hits.Load() != 1 {
					t.Fatalf("%s: err=%v overflow=%v hits=%d", tc.name, gotErr, IsContextOverflow(gotErr), hits.Load())
				}
			})
		}
	})

	t.Run("auth_and_billing_immediate_stop", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			preset string
			status int
			body   string
		}{
			{"anthropic_401", "anthropic", 401, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`},
			{"anthropic_403", "anthropic", 403, `{"type":"error","error":{"type":"permission_error","message":"forbidden"}}`},
			{"openai_401", "openai", 401, `{"error":{"message":"Incorrect API key"}}`},
			{"deepseek_402", "deepseek", 402, `{"error":{"message":"Insufficient Balance"}}`},
			{"glm_401", "glm", 401, `{"error":{"code":"1002","message":"invalid api key"}}`},
			{"openrouter_402", "openrouter", 402, `{"error":{"code":402,"message":"Insufficient credits"}}`},
			{"openrouter_403", "openrouter", 403, `{"error":{"code":403,"message":"forbidden"}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv, hits := flakyServer(t, 5, tc.status, tc.body, chatOK)
				_, err := newPresetModel(t, presetByName(t, tc.preset), srv.URL, 3).Generate(context.Background(), "sys", nil, hi, nil)
				if err == nil || hits.Load() != 1 || IsContextOverflow(err) {
					t.Fatalf("%s must fail fast and not classify as overflow: err=%v hits=%d", tc.name, err, hits.Load())
				}
			})
		}
	})
}

// ===== 6. 评审回归矩阵（P0-1 / P0-2 / P1-3 / P1-5） =====

func TestCompatMatrixHTTP200NonSSEAndMalformedJSONErrors(t *testing.T) {
	t.Run("text_plain_bare_json_429_retries", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				io.WriteString(w, `{"error":{"code":429,"message":"proxy busy"}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"recovered"},"finish_reason":"stop"}]}`+"\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
		}))
		t.Cleanup(srv.Close)

		seq, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2).GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		if hits.Load() != 2 || len(got) != 2 || got[0].Text != "recovered" || got[1].Kind != EventDone {
			t.Fatalf("text/plain bare JSON 429 did not retry cleanly: hits=%d got=%+v", hits.Load(), got)
		}
	})

	t.Run("text_plain_bare_json_1261_with_usage", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, `{"usage":{"prompt_tokens":321,"completion_tokens":0},"error":{"code":"1261","message":"too long"}}`)
		}))
		t.Cleanup(srv.Close)

		seq, err := newPresetModel(t, presetByName(t, "glm"), srv.URL, 2).GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		assertNoDoneAfterError(t, got)
		if len(got) != 2 || got[0].Kind != EventUsage || got[0].Usage.Input != 321 || !IsContextOverflow(got[1].Err) {
			t.Fatalf("text/plain 1261+usage wrong: %+v", got)
		}
	})

	t.Run("text_plain_non_sse_error_never_silent_done", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "upstream proxy error without sse prefix")
		}))
		t.Cleanup(srv.Close)

		seq, err := newPresetModel(t, presetByName(t, "openai"), srv.URL, 0).GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		assertNoDoneAfterError(t, got)
		if len(got) != 1 || !strings.Contains(got[0].Err.Error(), "upstream proxy error") {
			t.Fatalf("non-SSE text/plain must emit EventError, got %+v", got)
		}
	})

	t.Run("mixed_bare_json_429_followed_by_done_retries", func(t *testing.T) {
		// P0-1：裸 JSON 429 后紧跟 data: [DONE] 不得被吞成空 EventDone，必须在首段输出前重试恢复。
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			if hits.Add(1) == 1 {
				io.WriteString(w, "{\"error\":{\"code\":429,\"message\":\"mixed bare 429\"}}\n\ndata: [DONE]\n\n")
				return
			}
			io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"recovered"},"finish_reason":"stop"}]}`+"\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
		}))
		t.Cleanup(srv.Close)

		seq, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2).GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		if hits.Load() != 2 || len(got) != 2 || got[0].Text != "recovered" || got[1].Kind != EventDone {
			t.Fatalf("bare JSON 429 followed by [DONE] failed: hits=%d got=%+v", hits.Load(), got)
		}
	})

	t.Run("mixed_text_sse_followed_by_bare_json_502_errors", func(t *testing.T) {
		// P0-1：已有文本 SSE chunk 后混入单行/多行裸 JSON 502 不得被忽略并返回干净 EventDone。
		for _, tc := range []struct {
			name string
			tail string
		}{
			{"single_line", `{"error":{"code":502,"message":"midstream bare 502"}}` + "\n"},
			{"multi_line", "{\n  \"error\": {\n    \"code\": 502,\n    \"message\": \"midstream pretty 502\"\n  }\n}\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"半截正文"},"finish_reason":null}]}`+"\n\n")
					io.WriteString(w, tc.tail)
				}))
				t.Cleanup(srv.Close)

				seq, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2).GenerateStream(context.Background(), "sys", nil, hi, nil)
				if err != nil {
					t.Fatal(err)
				}
				got := collectStream(t, seq)
				assertNoDoneAfterError(t, got)
				var se *StatusError
				if hits.Load() != 1 || len(got) != 2 || got[0].Text != "半截正文" || !errors.As(got[1].Err, &se) || se.Status != 502 {
					t.Fatalf("%s mixed text+bare 502 wrong: hits=%d got=%+v", tc.name, hits.Load(), got)
				}
			})
		}
	})

	t.Run("mixed_non_sse_garbage_before_done_errors", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "gateway error line\ndata: [DONE]\n\n")
		}))
		t.Cleanup(srv.Close)

		seq, err := newPresetModel(t, presetByName(t, "openai"), srv.URL, 0).GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		assertNoDoneAfterError(t, got)
		if len(got) != 1 || !strings.Contains(got[0].Err.Error(), "gateway error line") {
			t.Fatalf("non-SSE garbage before [DONE] must emit EventError, got %+v", got)
		}
	})

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"malformed_application_json", `{"error":{"code":429`, "合法 JSON"},
		{"non_error_application_json", `{"choices":[{"message":{"content":"oops"}}]}`, "非 SSE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)

			_, err := newPresetModel(t, presetByName(t, "openai"), srv.URL, 0).GenerateStream(context.Background(), "sys", nil, hi, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: err=%v, want substring %q", tc.name, err, tc.want)
			}
		})
	}
}

func TestCompatMatrixRateLimitVsOverflowAndLargeErrorBody(t *testing.T) {
	// P0-2a：rate_limit_error + "Too many tokens per minute" 必须归类为 429 可重试限流，而非 400 超窗。
	t.Run("rate_limit_tpm_not_misclassified_as_overflow", func(t *testing.T) {
		const tpmBody = `{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"Too many tokens per minute"}}`
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			if hits.Add(1) == 1 {
				io.WriteString(w, "data: "+tpmBody+"\n\n")
				io.WriteString(w, "data: [DONE]\n\n")
				return
			}
			io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
		}))
		t.Cleanup(srv.Close)

		seq, err := newPresetModel(t, presetByName(t, "openai"), srv.URL, 2).GenerateStream(context.Background(), "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		if hits.Load() != 2 || len(got) != 2 || got[0].Text != "ok" || got[1].Kind != EventDone {
			t.Fatalf("TPM rate limit must retry as 429: hits=%d got=%+v", hits.Load(), got)
		}

		// 即便上游返回 HTTP 400/422 带 TPM 或 rate_limit_exceeded + "Too many tokens"（无 per minute），
		// 也不得误判为上下文超窗。
		for _, tc := range []struct {
			name   string
			status int
			body   string
		}{
			{"400_tpm", 400, `{"error":{"message":"Too many tokens per minute"}}`},
			{"422_tpm", 422, `{"error":{"message":"Too many tokens per minute"}}`},
			{"400_rate_limit_exceeded_too_many_tokens", 400, `{"error":{"code":"rate_limit_exceeded","message":"Too many tokens"}}`},
			{"400_rate_limit_error_too_many_tokens", 400, `{"error":{"type":"rate_limit_error","message":"Too many tokens"}}`},
		} {
			srv, hits := flakyServer(t, 2, tc.status, tc.body, chatOK)
			_, err := newPresetModel(t, presetByName(t, "openai"), srv.URL, 1).Generate(context.Background(), "sys", nil, hi, nil)
			if err == nil || hits.Load() != 1 || IsContextOverflow(err) {
				t.Fatalf("%s must not classify as context overflow: err=%v hits=%d", tc.name, err, hits.Load())
			}
		}

		// Unicode 转义的 rate_limit_exceeded + "Too many tokens" 在 HTTP 200 下仍归类为 429 并重试。
		var escHits atomic.Int32
		srvEsc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if escHits.Add(1) == 1 {
				io.WriteString(w, `{"error":{"code":"\u0072ate_limit_exceeded","message":"Too many tokens"}}`)
				return
			}
			io.WriteString(w, chatOK)
		}))
		t.Cleanup(srvEsc.Close)
		resEsc, err := newPresetModel(t, presetByName(t, "openai"), srvEsc.URL, 2).Generate(context.Background(), "sys", nil, hi, nil)
		if err != nil || resEsc.Text != "ok" || escHits.Load() != 2 {
			t.Fatalf("unicode-escaped rate_limit_exceeded must retry as 429: res=%+v err=%v hits=%d", resEsc, err, escHits.Load())
		}
	})

	// P0-2b：空白填充（" 1308 " / " 1261 "）与 JSON Unicode 转义（"\u0031308" / "\u0031261"）
	// 以及位于 >8 KiB 尾部的错误码均须归一化识别，绝不误重试或漏超窗。
	t.Run("signals_past_8kb_and_normalized_json_codes", func(t *testing.T) {
		pad := strings.Repeat("x", 9000)

		for _, codeLit := range []string{`"1308"`, `" 1308 "`, `"\u0031308"`} {
			quotaBody := `{"detail":"` + pad + `","error":{"code":` + codeLit + `,"message":"quota exhausted"}}`
			for _, status := range []int{429, 200} {
				srv, hits := flakyServer(t, 5, status, quotaBody, chatOK)
				_, err := newPresetModel(t, presetByName(t, "glm"), srv.URL, 3).Generate(context.Background(), "sys", nil, hi, nil)
				var se *StatusError
				if !errors.As(err, &se) || hits.Load() != 1 || len(se.Body) > 8192 || !se.QuotaExhausted {
					t.Fatalf("code=%s status=%d >8KiB 1308 failed: err=%v hits=%d bodyLen=%d", codeLit, status, err, hits.Load(), len(se.Body))
				}
			}
		}

		for _, codeLit := range []string{`"1261"`, `" 1261 "`, `"\u0031261"`} {
			overflowBody := `{"detail":"` + pad + `","error":{"code":` + codeLit + `,"message":"context too long"}}`
			for _, status := range []int{400, 200} {
				srv, hits := flakyServer(t, 5, status, overflowBody, chatOK)
				_, err := newPresetModel(t, presetByName(t, "glm"), srv.URL, 3).Generate(context.Background(), "sys", nil, hi, nil)
				var se *StatusError
				if !errors.As(err, &se) || hits.Load() != 1 || len(se.Body) > 8192 || !IsContextOverflow(err) {
					t.Fatalf("code=%s status=%d >8KiB 1261 failed: err=%v hits=%d bodyLen=%d overflow=%v", codeLit, status, err, hits.Load(), len(se.Body), IsContextOverflow(err))
				}
			}
		}
	})
}

func TestCompatMatrixHTTP200EnvelopeHeaders(t *testing.T) {
	// P1-3：HTTP 200 JSON / SSE 错误信封保留 x-should-retry 与 retry-after-ms / Retry-After 头。
	t.Run("x_should_retry_false_blocks_http200_json_and_sse", func(t *testing.T) {
		for _, sse := range []bool{false, true} {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("x-should-retry", "false")
				if sse {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, `data: {"error":{"code":429,"message":"do not retry"}}`+"\n\n")
					io.WriteString(w, "data: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"error":{"code":429,"message":"do not retry"}}`)
			}))
			t.Cleanup(srv.Close)

			m := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 3)
			if sse {
				seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
				if err != nil {
					t.Fatal(err)
				}
				got := collectStream(t, seq)
				assertNoDoneAfterError(t, got)
			} else {
				if _, err := m.Generate(context.Background(), "sys", nil, hi, nil); err == nil {
					t.Fatal("expected error")
				}
			}
			if hits.Load() != 1 {
				t.Fatalf("sse=%v x-should-retry:false must stop after 1 attempt, got %d", sse, hits.Load())
			}
		}
	})

	t.Run("retry_after_ms_and_cap_honored_on_http200", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			if hits.Add(1) == 1 {
				w.Header().Set("retry-after-ms", "15")
				io.WriteString(w, `data: {"error":{"code":429,"message":"wait 15ms"}}`+"\n\n")
				io.WriteString(w, "data: [DONE]\n\n")
				return
			}
			io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
		}))
		t.Cleanup(srv.Close)

		var notices []RetryNotice
		ctx := WithRetryNotify(context.Background(), func(n RetryNotice) { notices = append(notices, n) })
		seq, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2).GenerateStream(ctx, "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		if hits.Load() != 2 || len(notices) != 1 || notices[0].Delay < 15*time.Millisecond || got[0].Text != "ok" {
			t.Fatalf("SSE retry-after-ms not honored: hits=%d notices=%+v got=%+v", hits.Load(), notices, got)
		}

		var capHits atomic.Int32
		srvCap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capHits.Add(1)
			w.Header().Set("Retry-After", "120")
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"error":{"code":502,"message":"long maintenance"}}`)
		}))
		t.Cleanup(srvCap.Close)
		_, err = newPresetModel(t, presetByName(t, "glm"), srvCap.URL, 3).Generate(context.Background(), "sys", nil, hi, nil)
		if err == nil || !strings.Contains(err.Error(), "不再重试") || capHits.Load() != 1 {
			t.Fatalf("HTTP 200 long Retry-After must stop immediately: err=%v hits=%d", err, capHits.Load())
		}
	})
}

func TestCompatMatrixSameFrameUsageOnError(t *testing.T) {
	// P1-5：非流式、SSE 与 application/json 错误帧携带同帧 usage 时均保留用量。
	t.Run("non_stream_json_error_preserves_usage", func(t *testing.T) {
		srv, _ := newFakeOpenAI(t, `{"usage":{"prompt_tokens":44,"completion_tokens":2},"error":{"code":402,"message":"no credits"}}`)
		res, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 0).Generate(context.Background(), "sys", nil, hi, nil)
		if err == nil || res.Usage.Input != 44 || res.Usage.Output != 2 || !res.Usage.InputKnown {
			t.Fatalf("non-stream same-frame usage lost: res=%+v err=%v", res, err)
		}
	})

	t.Run("sse_and_app_json_error_emit_usage_before_error", func(t *testing.T) {
		for _, contentType := range []string{"text/event-stream", "application/json"} {
			t.Run(contentType, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", contentType)
					body := `{"usage":{"prompt_tokens":55,"completion_tokens":3},"error":{"code":402,"message":"no credits"}}`
					if contentType == "text/event-stream" {
						io.WriteString(w, "data: "+body+"\n\n")
						io.WriteString(w, "data: [DONE]\n\n")
					} else {
						io.WriteString(w, body)
					}
				}))
				t.Cleanup(srv.Close)

				seq, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2).GenerateStream(context.Background(), "sys", nil, hi, nil)
				if err != nil {
					t.Fatal(err)
				}
				got := collectStream(t, seq)
				assertNoDoneAfterError(t, got)
				if len(got) != 2 || got[0].Kind != EventUsage || got[0].Usage.Input != 55 || got[0].Usage.Output != 3 {
					t.Fatalf("same-frame usage before error wrong: %+v", got)
				}
			})
		}
	})

	t.Run("app_json_429_with_usage_retries_and_accounts_both_attempts", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"usage":{"prompt_tokens":19,"completion_tokens":0},"error":{"code":429,"message":"busy"}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
			io.WriteString(w, `data: {"choices":[],"usage":{"prompt_tokens":21,"completion_tokens":5}}`+"\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
		}))
		t.Cleanup(srv.Close)

		var records []UsageRecord
		ctx := WithUsageObserver(context.Background(), func(r UsageRecord) { records = append(records, r) })
		m := Accounted(newPresetModel(t, presetByName(t, "glm"), srv.URL, 2), "main")
		seq, err := m.GenerateStream(ctx, "sys", nil, hi, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := collectStream(t, seq)
		if hits.Load() != 2 || len(got) != 3 || got[0].Text != "ok" || got[1].Usage.Input != 21 || got[2].Kind != EventDone {
			t.Fatalf("retry events wrong: hits=%d got=%+v", hits.Load(), got)
		}
		if len(records) != 2 || records[0].CallKind != "main" || records[0].Outcome != "failed" || records[0].Usage.Input != 19 ||
			records[1].CallKind != "retry" || records[1].Outcome != "ok" || records[1].Usage.Input != 21 {
			t.Fatalf("accounted records wrong: %+v", records)
		}
	})
}

// P1 回归：外层无关 metadata（如 {"metadata":{"rate_limit":null}}）绝不得掩盖 error.message 的上下文超窗判定，
// 且外层 metadata.billing 也不得把瞬时 429 误判为额度耗尽。
func TestCompatMatrixOuterMetadataDoesNotMaskOverflowOrRetry(t *testing.T) {
	payloads := []struct {
		name string
		body string
	}{
		{"strict_overflow", `{"metadata":{"rate_limit":null},"error":{"message":"maximum context length exceeded"}}`},
		{"too_many_tokens", `{"metadata":{"rate_limit":null},"error":{"message":"Too many tokens"}}`},
		{"error_type_context_length_exceeded", `{"error":{"type":"context_length_exceeded","message":"bad request"}}`},
	}

	for _, pl := range payloads {
		t.Run(pl.name, func(t *testing.T) {
			for _, tc := range []struct {
				name        string
				status      int
				contentType string
				stream      bool
				sse         bool
			}{
				{"http400_non_stream", 400, "application/json", false, false},
				{"http200_non_stream_json", 200, "application/json", false, false},
				{"http200_stream_json", 200, "application/json", true, false},
				{"http200_sse", 200, "text/event-stream", true, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					var hits atomic.Int32
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						hits.Add(1)
						w.Header().Set("Content-Type", tc.contentType)
						w.WriteHeader(tc.status)
						if tc.sse {
							io.WriteString(w, "data: "+pl.body+"\n\n")
							io.WriteString(w, "data: [DONE]\n\n")
							return
						}
						io.WriteString(w, pl.body)
					}))
					t.Cleanup(srv.Close)

					m := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2)
					var gotErr error
					if tc.stream {
						seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
						if err != nil {
							gotErr = err
						} else {
							evs := collectStream(t, seq)
							assertNoDoneAfterError(t, evs)
							gotErr = evs[0].Err
						}
					} else {
						_, gotErr = m.Generate(context.Background(), "sys", nil, hi, nil)
					}
					if gotErr == nil || !IsContextOverflow(gotErr) || hits.Load() != 1 {
						t.Fatalf("%s/%s: err=%v overflow=%v hits=%d", pl.name, tc.name, gotErr, IsContextOverflow(gotErr), hits.Load())
					}
				})
			}
		})
	}

	// 外层 metadata.billing:null 不得阻断真正的瞬时 429 重试。
	t.Run("outer_metadata_billing_does_not_block_429_retry", func(t *testing.T) {
		srv, hits := flakyServer(t, 1, 429, `{"metadata":{"billing":null},"error":{"code":429,"message":"rate limited"}}`, chatOK)
		res, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2).Generate(context.Background(), "sys", nil, hi, nil)
		if err != nil || res.Text != "ok" || hits.Load() != 2 {
			t.Fatalf("outer metadata billing blocked 429 retry: res=%+v err=%v hits=%d", res, err, hits.Load())
		}
	})
}

// P2 回归：大型多行缩进非 SSE JSON 错误（>600 行 / ~65 KiB，含字符串内花括号与转义引号）
// 以 O(N) 线性缓冲并在对象闭合时仅解析一次，无 O(N^2) 分配膨胀。
func TestCompatMatrixLargeMultiLineNonSSEJSONLinearParse(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("{\n")
	sb.WriteString("  \"meta\": [\n")
	for i := range 600 {
		if i > 0 {
			sb.WriteString(",\n")
		}
		sb.WriteString(`    "line padding with {braces} and \"quotes\" \\ ` + strings.Repeat("a", 64) + `"`)
	}
	sb.WriteString("\n  ],\n")
	sb.WriteString("  \"usage\": {\"prompt_tokens\": 77, \"completion_tokens\": 0},\n")
	sb.WriteString("  \"error\": {\n")
	sb.WriteString("    \"code\": \"1261\",\n")
	sb.WriteString("    \"message\": \"large multiline overflow\"\n")
	sb.WriteString("  }\n")
	sb.WriteString("}\n")
	body := sb.String()
	if len(body) < 60*1024 {
		t.Fatalf("expected >60 KiB fixture, got %d bytes", len(body))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	m := newPresetModel(t, presetByName(t, "glm"), srv.URL, 2)
	seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := collectStream(t, seq)
	assertNoDoneAfterError(t, got)
	if len(got) != 2 || got[0].Kind != EventUsage || got[0].Usage.Input != 77 || !IsContextOverflow(got[1].Err) {
		t.Fatalf("large multi-line non-SSE JSON error wrong: %+v", got)
	}
	var se *StatusError
	if !errors.As(got[1].Err, &se) || len(se.Body) > 8192 {
		t.Fatalf("StatusError.Body must stay bounded <=8192, got %d", len(se.Body))
	}
}

// P0 回归：非 SSE 缓冲在精确上限（1048575 / 1048576 字节）正常解析，
// 超过上限（1048577 字节，无论位于 EOF、[DONE] 前还是文本 chunk 之后）立即发射 EventError 且绝不发 EventDone。
func TestCompatMatrixNonSSEBufferCapBoundary(t *testing.T) {
	buildExactJSON := func(target int) string {
		prefix := `{"pad":"`
		suffix := `","error":{"code":"1261","message":"at cap"}}`
		padLen := target - len(prefix) - len(suffix)
		if padLen < 0 {
			t.Fatalf("target %d too small", target)
		}
		out := prefix + strings.Repeat("p", padLen) + suffix
		if len(out) != target {
			t.Fatalf("len=%d, want %d", len(out), target)
		}
		return out
	}

	for _, size := range []int{maxNonSSEBytes - 1, maxNonSSEBytes} {
		t.Run("within_cap", func(t *testing.T) {
			payload := buildExactJSON(size)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				io.WriteString(w, payload+"\n")
			}))
			t.Cleanup(srv.Close)

			seq, err := newPresetModel(t, presetByName(t, "glm"), srv.URL, 0).GenerateStream(context.Background(), "sys", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := collectStream(t, seq)
			assertNoDoneAfterError(t, got)
			if len(got) != 1 || !IsContextOverflow(got[0].Err) {
				t.Fatalf("size=%d must parse as 1261 overflow, got %+v", size, got)
			}
		})
	}

	overCap := buildExactJSON(maxNonSSEBytes + 1)
	for _, tc := range []struct {
		name       string
		body       string
		wantPrefix bool
	}{
		{"over_cap_eof", overCap + "\n", false},
		{"over_cap_before_done", overCap + "\n\ndata: [DONE]\n\n", false},
		{"over_cap_after_text", "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"prefix\"},\"finish_reason\":null}]}\n\n" + overCap + "\n\ndata: [DONE]\n\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)

			seq, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 0).GenerateStream(context.Background(), "sys", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := collectStream(t, seq)
			assertNoDoneAfterError(t, got)
			if tc.wantPrefix {
				if len(got) != 2 || got[0].Text != "prefix" || !strings.Contains(got[1].Err.Error(), "超过上限") {
					t.Fatalf("%s: got %+v", tc.name, got)
				}
			} else if len(got) != 1 || !strings.Contains(got[0].Err.Error(), "超过上限") {
				t.Fatalf("%s: got %+v", tc.name, got)
			}
		})
	}
}

// P1 回归：完整信封分类具备权威性（Classified=true），8193 字节截断后绝不回退重扫破损 JSON；
// 仅含 metadata 的 error 对象也绝不把展示回退文案渗入额度或超窗分类。
func TestCompatMatrixAuthoritativeLargeAndMetadataOnlyErrors(t *testing.T) {
	exactLenJSON := func(prefix, suffix string, target int) string {
		pad := target - len(prefix) - len(suffix)
		if pad < 0 {
			t.Fatalf("target %d too small for prefix+suffix", target)
		}
		out := prefix + strings.Repeat("z", pad) + suffix
		if len(out) != target {
			t.Fatalf("got len %d, want %d", len(out), target)
		}
		return out
	}

	// (a) 8193 字节瞬时 429 含外层 metadata.billing:null，截断后成破损 JSON 仍必须正常重试。
	large429 := exactLenJSON(`{"metadata":{"billing":null},"pad":"`, `","error":{"code":429,"message":"rate limited"}}`, 8193)
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		stream      bool
		sse         bool
	}{
		{"http429_non_stream", 429, "application/json", false, false},
		{"http200_non_stream_json", 200, "application/json", false, false},
		{"http200_stream_json", 200, "application/json", true, false},
		{"http200_sse", 200, "text/event-stream", true, true},
	} {
		t.Run("large_8193_429_"+tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					w.Header().Set("Content-Type", tc.contentType)
					w.WriteHeader(tc.status)
					if tc.sse {
						io.WriteString(w, "data: "+large429+"\n\n")
						io.WriteString(w, "data: [DONE]\n\n")
						return
					}
					io.WriteString(w, large429)
					return
				}
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
					io.WriteString(w, "data: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, chatOK)
			}))
			t.Cleanup(srv.Close)

			m := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2)
			if tc.stream {
				seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
				got := collectStream(t, seq)
				if hits.Load() != 2 || len(got) != 2 || got[0].Text != "ok" || got[1].Kind != EventDone {
					t.Fatalf("%s must retry: hits=%d got=%+v", tc.name, hits.Load(), got)
				}
			} else {
				res, err := m.Generate(context.Background(), "sys", nil, hi, nil)
				if err != nil || res.Text != "ok" || hits.Load() != 2 {
					t.Fatalf("%s must retry: res=%+v err=%v hits=%d", tc.name, res, err, hits.Load())
				}
			}
		})
	}

	// (b) 8193 字节普通 400 含外层 metadata.note:"maximum context length"，绝不得误判为超窗。
	large400 := exactLenJSON(`{"metadata":{"note":"maximum context length"},"pad":"`, `","error":{"code":400,"message":"invalid param"}}`, 8193)
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		stream      bool
		sse         bool
	}{
		{"http400_non_stream", 400, "application/json", false, false},
		{"http200_non_stream_json", 200, "application/json", false, false},
		{"http200_stream_json", 200, "application/json", true, false},
		{"http200_sse", 200, "text/event-stream", true, true},
	} {
		t.Run("large_8193_400_"+tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				if tc.sse {
					io.WriteString(w, "data: "+large400+"\n\n")
					io.WriteString(w, "data: [DONE]\n\n")
					return
				}
				io.WriteString(w, large400)
			}))
			t.Cleanup(srv.Close)

			m := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2)
			var gotErr error
			if tc.stream {
				seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
				if err != nil {
					gotErr = err
				} else {
					evs := collectStream(t, seq)
					assertNoDoneAfterError(t, evs)
					gotErr = evs[0].Err
				}
			} else {
				_, gotErr = m.Generate(context.Background(), "sys", nil, hi, nil)
			}
			var se *StatusError
			if gotErr == nil || !errors.As(gotErr, &se) || !se.Classified || len(se.Body) > 8192 || IsContextOverflow(gotErr) || hits.Load() != 1 {
				t.Fatalf("%s must not be overflow: err=%v overflow=%v hits=%d", tc.name, gotErr, IsContextOverflow(gotErr), hits.Load())
			}
		})
	}

	// (c) 仅含 metadata 的 error 对象：既不算额度耗尽也不算上下文超窗。
	const metaOnlyErr = `{"error":{"metadata":{"billing":null,"note":"maximum context length"}}}`
	t.Run("metadata_only_error_400_not_overflow", func(t *testing.T) {
		srv, hits := flakyServer(t, 2, 400, metaOnlyErr, chatOK)
		_, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2).Generate(context.Background(), "sys", nil, hi, nil)
		if err == nil || hits.Load() != 1 || IsContextOverflow(err) {
			t.Fatalf("metadata-only 400 must not be overflow: err=%v hits=%d", err, hits.Load())
		}
	})
	t.Run("metadata_only_error_429_retries_as_transient", func(t *testing.T) {
		srv, hits := flakyServer(t, 1, 429, metaOnlyErr, chatOK)
		res, err := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2).Generate(context.Background(), "sys", nil, hi, nil)
		if err != nil || res.Text != "ok" || hits.Load() != 2 {
			t.Fatalf("metadata-only 429 must retry: res=%+v err=%v hits=%d", res, err, hits.Load())
		}
	})
	for _, tc := range []struct {
		name        string
		contentType string
		stream      bool
		sse         bool
	}{
		{"http200_non_stream_json", "application/json", false, false},
		{"http200_stream_json", "application/json", true, false},
		{"http200_sse", "text/event-stream", true, true},
	} {
		t.Run("metadata_only_error_"+tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", tc.contentType)
				if tc.sse {
					io.WriteString(w, "data: "+metaOnlyErr+"\n\n")
					io.WriteString(w, "data: [DONE]\n\n")
					return
				}
				io.WriteString(w, metaOnlyErr)
			}))
			t.Cleanup(srv.Close)

			m := newPresetModel(t, presetByName(t, "openrouter"), srv.URL, 2)
			var gotErr error
			if tc.stream {
				seq, err := m.GenerateStream(context.Background(), "sys", nil, hi, nil)
				if err != nil {
					gotErr = err
				} else {
					evs := collectStream(t, seq)
					assertNoDoneAfterError(t, evs)
					gotErr = evs[0].Err
				}
			} else {
				_, gotErr = m.Generate(context.Background(), "sys", nil, hi, nil)
			}
			if gotErr == nil || hits.Load() != 1 || IsContextOverflow(gotErr) {
				t.Fatalf("%s must fail fast and not classify as overflow: err=%v hits=%d", tc.name, gotErr, hits.Load())
			}
		})
	}
}

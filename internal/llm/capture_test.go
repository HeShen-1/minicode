package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func localProtocol(t *testing.T, protocol string, handler http.HandlerFunc) (LanguageModel, string) {
	t.Helper()
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "test-secret")
	t.Setenv("ANTHROPIC_API_KEY", "")
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	m, err := NewProvider(protocol, "model", srv.URL+"/private-path", "ANTHROPIC_AUTH_TOKEN", WithRetries(0))
	if err != nil {
		t.Fatal(err)
	}
	return m, srv.URL
}

// M1-1：比较服务器收到的原始字节，防止捕获 SDK 序列化前的近似请求。
func TestSerializedRequestObserverToolRoundTrip(t *testing.T) {
	for _, protocol := range []string{"anthropic", "openai-compat"} {
		t.Run(protocol, func(t *testing.T) {
			anthropic := protocol == "anthropic"
			bodies := make(chan []byte, 2)
			m, origin := localProtocol(t, protocol, func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				bodies <- raw
				if !bytes.Contains(raw, []byte(`"stream":true`)) {
					w.Header().Set("Content-Type", "application/json")
					if anthropic {
						io.WriteString(w, `{"type":"message","content":[],"usage":{"input_tokens":0}}`)
					} else {
						io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":0}}`)
					}
					return
				}
				if anthropic {
					writeSSE(w, []sseEvent{
						{"message_start", `{"type":"message_start","message":{"type":"message","role":"assistant","usage":{"input_tokens":3,"cache_read_input_tokens":6,"cache_creation_input_tokens":1}}}`},
						{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_1","name":"read","input":{}}}`},
						{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\"}"}}`},
						{"content_block_stop", `{"type":"content_block_stop","index":0}`},
						{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":0}}`},
						{"message_stop", `{"type":"message_stop"}`},
					})
				} else {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"read","arguments":"{\"path\":\"a\"}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":0,"prompt_tokens_details":{"cached_tokens":6}}}

data: [DONE]

`)
				}
			})
			var captured []RequestCapture
			ctx := WithRequestObserver(context.Background(), func(c RequestCapture) {
				captured = append(captured, c)
			})
			sys := "你好 <sys>"
			tools := []ToolInfo{{Name: "read", Properties: map[string]any{"path": map[string]any{"type": "string"}}, Required: []string{"path"}}, {Name: "list"}}
			msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockImage, Image: &ImageData{MIME: "image/png", Base64: "YWJj"}}}}}
			opts := map[string]any{"max_tokens": 1234, "api_key": "ignore-me"}
			seq, err := m.GenerateStream(ctx, sys, tools, msgs, opts)
			if err != nil {
				t.Fatal(err)
			}
			var call ToolCall
			var usage Usage
			var done bool
			for e := range seq {
				switch e.Kind {
				case EventError:
					t.Fatal(e.Err)
				case EventToolCall:
					call = e.Call
				case EventUsage:
					usage = e.Usage
				case EventDone:
					done = true
				}
			}
			if !done || call.ID != "call_1" || call.Name != "read" || call.Input["path"] != "a" {
				t.Fatalf("tool=%+v done=%v", call, done)
			}
			if usage.Input != 10 || !usage.InputKnown || usage.Output != 0 || !usage.OutputKnown ||
				usage.CacheRead != 6 || !usage.CacheReadKnown || usage.CacheCreationKnown != anthropic {
				t.Fatalf("tool=%+v usage=%+v done=%v", call, usage, done)
			}
			msgs = append(msgs, Message{Role: "assistant", Blocks: []Block{{Type: BlockToolCall, ID: call.ID, Name: call.Name, Input: call.Input}}}, Message{Role: "user", Blocks: []Block{{Type: BlockToolResult, ID: call.ID, Text: "answer"}}})
			res, err := m.Generate(ctx, sys, tools, msgs, opts)
			if err != nil || !res.Usage.InputKnown || res.Usage.Input != 0 || res.Usage.OutputKnown || res.Usage.CacheReadKnown || res.Usage.CacheCreationKnown {
				t.Fatalf("usage=%+v error=%v", res.Usage, err)
			}
			if len(captured) != 2 {
				t.Fatalf("captured %d requests", len(captured))
			}
			for i, c := range captured {
				raw := <-bodies
				var wire map[string]json.RawMessage
				if err := json.Unmarshal(raw, &wire); err != nil {
					t.Fatal(err)
				}
				meta, _ := json.Marshal(c)
				if c.CaptureMode != "sent" || !bytes.Equal(c.Payload, raw) || c.RedactedEndpoint != origin || c.Model != "model" {
					t.Fatalf("wire body, endpoint or model mismatch, request %d", i)
				}
				if c.SystemPromptBytes != len(sys) || c.SystemPromptDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(sys))) ||
					c.ToolSchemaDigest != fmt.Sprintf("%x", sha256.Sum256(wire["tools"])) || !reflect.DeepEqual(c.ToolSchemaNames, []string{"read", "list"}) {
					t.Fatalf("system or tools mismatch, request %d", i)
				}
				if c.EffectiveOptions["stream"] != (i == 0) || c.EffectiveOptions["max_tokens"] != 1234 {
					t.Fatalf("effective options mismatch, request %d", i)
				}
				gotSO, hasSO := c.EffectiveOptions["stream_options"].(map[string]any)
				if !anthropic && i == 0 {
					if !hasSO || gotSO["include_usage"] != true {
						t.Fatalf("openai-compat stream capture missing stream_options.include_usage=true: %v", c.EffectiveOptions)
					}
				} else if hasSO {
					t.Fatalf("unexpected stream_options on req %d (anthropic=%v): %v", i, anthropic, c.EffectiveOptions)
				}
				if bytes.Contains(meta, []byte("YWJj")) || bytes.Contains(meta, []byte("test-secret")) ||
					bytes.Contains(meta, []byte("ignore-me")) || bytes.Contains(raw, []byte("test-secret")) {
					t.Fatal("private data in capture metadata or credentials in payload")
				}
				var defs []map[string]any
				if err := json.Unmarshal(wire["tools"], &defs); err != nil {
					t.Fatal(err)
				}
				for j, tool := range defs {
					schema := tool["input_schema"]
					if !anthropic {
						schema = tool["function"].(map[string]any)["parameters"]
					}
					p := schema.(map[string]any)
					if p["type"] != "object" || !reflect.DeepEqual(p["properties"], tools[j].properties()) || (j == 0 && !reflect.DeepEqual(p["required"], []any{"path"})) || (j == 1 && p["required"] != nil) {
						t.Fatalf("bad schema: %v", schema)
					}
				}
				if anthropic && (c.EffectiveOptions["prompt_cache"] != true || c.EffectiveOptions["thinking"].(map[string]any)["type"] != "disabled" || defs[1]["cache_control"] == nil) {
					t.Fatal("missing cache or thinking options")
				}
				if !bytes.Contains(raw, []byte("YWJj")) || !bytes.Contains(raw, []byte("image/png")) {
					t.Fatal("missing image")
				}
				if i == 1 {
					roles := []string{"system", "user", "assistant", "tool"}
					id := `"tool_call_id":"call_1"`
					if anthropic {
						roles = []string{"user", "assistant", "user"}
						id = `"tool_use_id":"call_1"`
					}
					if !reflect.DeepEqual(c.MessageOrder, roles) || !bytes.Contains(raw, []byte(id)) || !bytes.Contains(raw, []byte("answer")) {
						t.Fatalf("wrong tool return: %v", c.MessageOrder)
					}
				}
			}
		})
	}
}

func TestProtocolMidStreamCancel(t *testing.T) {
	for _, protocol := range []string{"anthropic", "openai-compat"} {
		t.Run(protocol, func(t *testing.T) {
			m, _ := localProtocol(t, protocol, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				if protocol == "anthropic" {
					writeSSE(w, []sseEvent{{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"first"}}`}})
				} else {
					io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
				}
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			seq, err := m.GenerateStream(ctx, "sys", nil, []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			var events []StreamEvent
			for e := range seq {
				events = append(events, e)
				if e.Text == "first" {
					cancel()
				}
			}
			if len(events) != 2 || events[0].Kind != EventTextDelta || events[1].Kind != EventError || !errors.Is(events[1].Err, context.Canceled) {
				t.Fatalf("events=%+v", events)
			}
		})
	}
}

func TestProtocolOverflowAndUnsupportedOptions(t *testing.T) {
	for _, protocol := range []string{"anthropic", "openai-compat"} {
		t.Run(protocol, func(t *testing.T) {
			for _, status := range []int{400, 401, 413, 422, 500} {
				m, _ := localProtocol(t, protocol, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long"}}`)
				})
				ctx := context.Background()
				_, err := m.Generate(ctx, "sys", nil, nil, nil)
				if err == nil || IsContextOverflow(err) != (status == 400 || status == 413 || status == 422) {
					t.Fatalf("status=%d err=%v", status, err)
				}
				key := "reasoning_effort"
				if protocol == "openai-compat" {
					key = "thinking"
				}
				_, err = m.GenerateStream(ctx, "sys", nil, nil, map[string]any{key: true})
				if err == nil || !strings.Contains(err.Error(), key) {
					t.Fatalf("unsupported %s: %v", key, err)
				}
			}
		})
	}
}

func TestRequestObserverChainsAndHashesAllSystemBlocks(t *testing.T) {
	var got []RequestCapture
	ctx := WithRequestObserver(context.Background(), func(c RequestCapture) { got = append(got, c) })
	ctx = WithRequestObserver(ctx, func(c RequestCapture) { got = append(got, c) })
	ctx = WithRequestObserver(ctx, nil)
	raw := `{"model":"m","system":[{"text":"first "},{"text":"第二段","cache_control":{"type":"ephemeral"}}]}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.invalid/path", strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	observeRequest(req)
	const want = "first 第二段"
	if len(got) != 2 || !reflect.DeepEqual(got[0], got[1]) || got[0].SystemPromptBytes != len(want) ||
		got[0].SystemPromptDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) || got[0].EffectiveOptions["prompt_cache"] != true {
		t.Fatalf("captures=%+v", got)
	}
}

func TestOpenAIRequestConstructionDoesNotReportSent(t *testing.T) {
	calls := 0
	ctx := WithRequestObserver(context.Background(), func(RequestCapture) { calls++ })
	m := NewOpenAICompat("model", "https://example.invalid", "")
	if _, err := m.newChatHTTPPost(ctx, "sys", nil, hi, nil, true); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("sent captures during construction=%d", calls)
	}
}

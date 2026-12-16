package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestOpenAICompatReasoningEffortWireAndCapture(t *testing.T) {
	for _, tc := range []struct {
		name     string
		opts     map[string]any
		wantWire string // 空表示不得发送 reasoning_effort 字段
	}{
		{"high", map[string]any{"reasoning_effort": "high"}, "high"},
		{"medium", map[string]any{"reasoning_effort": "medium"}, "medium"},
		{"low", map[string]any{"reasoning_effort": "low"}, "low"},
		{"unset", nil, ""},
		{"empty", map[string]any{"reasoning_effort": ""}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var bodies [][]byte
			m, _ := localProtocol(t, "openai-compat", func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				bodies = append(bodies, raw)
				if strings.Contains(string(raw), `"stream":true`) {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
			})

			var captures []RequestCapture
			ctx := WithRequestObserver(context.Background(), func(c RequestCapture) {
				captures = append(captures, c)
			})
			msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}

			if _, err := m.Generate(ctx, "sys", nil, msgs, tc.opts); err != nil {
				t.Fatalf("Generate: %v", err)
			}
			seq, err := m.GenerateStream(ctx, "sys", nil, msgs, tc.opts)
			if err != nil {
				t.Fatalf("GenerateStream: %v", err)
			}
			for ev := range seq {
				if ev.Kind == EventError {
					t.Fatalf("stream error: %v", ev.Err)
				}
			}

			if len(bodies) != 2 || len(captures) != 2 {
				t.Fatalf("bodies=%d captures=%d, want 2", len(bodies), len(captures))
			}
			for i := range 2 {
				var payload map[string]any
				if err := json.Unmarshal(bodies[i], &payload); err != nil {
					t.Fatal(err)
				}
				val, present := payload["reasoning_effort"]
				capVal, capPresent := captures[i].EffectiveOptions["reasoning_effort"]
				if tc.wantWire == "" {
					if present || capPresent {
						t.Fatalf("req %d unexpectedly included reasoning_effort: payload=%v capture=%v", i, val, capVal)
					}
					continue
				}
				if !present || val != tc.wantWire {
					t.Fatalf("req %d payload reasoning_effort = (%v, %v), want %q", i, val, present, tc.wantWire)
				}
				if !capPresent || capVal != tc.wantWire {
					t.Fatalf("req %d capture EffectiveOptions[reasoning_effort] = (%v, %v), want %q", i, capVal, capPresent, tc.wantWire)
				}
			}
		})
	}
}

func TestOpenAICompatRejectsInvalidReasoningEffortAndUnsupportedOpts(t *testing.T) {
	m := NewOpenAICompat("gpt-5", "http://127.0.0.1:1", "")
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}

	cases := []struct {
		name string
		opts map[string]any
		key  string
	}{
		{"bool true", map[string]any{"reasoning_effort": true}, "reasoning_effort"},
		{"bool false", map[string]any{"reasoning_effort": false}, "reasoning_effort"},
		{"int", map[string]any{"reasoning_effort": 2}, "reasoning_effort"},
		{"invalid string", map[string]any{"reasoning_effort": "invalid"}, "reasoning_effort"},
		{"xhigh raw", map[string]any{"reasoning_effort": "xhigh"}, "reasoning_effort"},
		{"uppercase", map[string]any{"reasoning_effort": "HIGH"}, "reasoning_effort"},
		{"thinking", map[string]any{"thinking": true}, "thinking"},
		{"thinking_budget", map[string]any{"thinking_budget": 1024}, "thinking_budget"},
		{"prompt_cache", map[string]any{"prompt_cache": true}, "prompt_cache"},
		{"reasoning", map[string]any{"reasoning": true}, "reasoning"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := m.Generate(context.Background(), "sys", nil, msgs, tc.opts); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("Generate(%s) err = %v, want error naming %q", tc.name, err, tc.key)
			}
			if _, err := m.GenerateStream(context.Background(), "sys", nil, msgs, tc.opts); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("GenerateStream(%s) err = %v, want error naming %q", tc.name, err, tc.key)
			}
		})
	}
}

func TestAnthropicThinkingEffortWireCaptureAndRejection(t *testing.T) {
	var rawBody []byte
	m, _ := localProtocol(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"type":"message","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`)
	})

	var captured RequestCapture
	ctx := WithRequestObserver(context.Background(), func(c RequestCapture) {
		captured = c
	})
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}
	opts := map[string]any{"thinking": true, "thinking_budget": 3072}
	if _, err := m.Generate(ctx, "sys", nil, msgs, opts); err != nil {
		t.Fatalf("anthropic Generate with thinking: %v", err)
	}

	var payload struct {
		Thinking map[string]any `json:"thinking"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Thinking["type"] != "enabled" || payload.Thinking["budget_tokens"] != float64(3072) {
		t.Fatalf("wire thinking = %v, want enabled with budget_tokens=3072", payload.Thinking)
	}
	gotThinking, _ := captured.EffectiveOptions["thinking"].(map[string]any)
	if gotThinking["type"] != "enabled" || gotThinking["budget_tokens"] != float64(3072) {
		t.Fatalf("capture thinking = %v, want enabled with budget_tokens=3072", captured.EffectiveOptions["thinking"])
	}
	if _, hasRE := captured.EffectiveOptions["reasoning_effort"]; hasRE {
		t.Fatalf("anthropic capture must not have reasoning_effort: %v", captured.EffectiveOptions)
	}

	if _, err := m.Generate(ctx, "sys", nil, msgs, map[string]any{"reasoning_effort": "high"}); err == nil || !strings.Contains(err.Error(), "reasoning_effort") {
		t.Fatalf("anthropic must reject reasoning_effort, got %v", err)
	}
}

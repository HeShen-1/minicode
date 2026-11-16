package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// thinkingPayload 抓请求体里的 thinking 段(GLM 中转默认开 thinking,#4 实测:
// 吃光 max_tokens、延迟近半;Go 版必须默认显式关,opts 可显式开)。
type thinkingPayload struct {
	Thinking *struct {
		Type         string `json:"type"`
		BudgetTokens int    `json:"budget_tokens"`
	} `json:"thinking"`
	Model string `json:"model"`
}

// generateCaptureThinking 起一个假 anthropic 端点,带指定 opts 调一次 Generate,
// 返回捕获到的请求体 thinking 段与解析后的 IR Result。
func generateCaptureThinking(t *testing.T, opts map[string]any) (thinkingPayload, Result) {
	t.Helper()
	var captured thinkingPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"msg_t","type":"message","role":"assistant",
			"content":[{"type":"text","text":"ok"}],
			"stop_reason":"end_turn","model":"glm-5.3-flash",
			"usage":{"input_tokens":1,"output_tokens":2}}`))
	}))
	defer srv.Close()

	m := NewAnthropicWithBaseURL("glm-5.3-flash", srv.URL)
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}
	res, err := m.Generate(context.Background(), "sys", nil, msgs, opts)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	return captured, res
}

// 默认(nil opts)必须显式发 thinking=disabled:不显式关,GLM 中转默认开,
// 小 max_tokens 会被思考块吃光(#4)。
func TestAnthropicThinkingDefaultsOff(t *testing.T) {
	captured, _ := generateCaptureThinking(t, nil)
	if captured.Thinking == nil {
		t.Fatal("nil opts 必须显式发 thinking 段(默认关),请求里却完全没有")
	}
	if captured.Thinking.Type != "disabled" {
		t.Fatalf("want thinking.type=disabled, got %q", captured.Thinking.Type)
	}
}

// opts 显式开 thinking:type=enabled + 默认预算;thinking_budget 可覆盖预算。
func TestAnthropicThinkingOptsTurnOn(t *testing.T) {
	captured, _ := generateCaptureThinking(t, map[string]any{"thinking": true})
	if captured.Thinking == nil || captured.Thinking.Type != "enabled" {
		t.Fatalf("opts thinking=true 必须发 enabled, got %+v", captured.Thinking)
	}
	if captured.Thinking.BudgetTokens != 2048 {
		t.Fatalf("want 默认预算 2048, got %d", captured.Thinking.BudgetTokens)
	}

	captured, _ = generateCaptureThinking(t, map[string]any{"thinking": true, "thinking_budget": 3000})
	if captured.Thinking == nil || captured.Thinking.Type != "enabled" || captured.Thinking.BudgetTokens != 3000 {
		t.Fatalf("thinking_budget=3000 必须生效, got %+v", captured.Thinking)
	}
}

// opts 未知键必须被忽略,不影响默认行为(逃生舱不许误伤)。
func TestAnthropicUnknownOptsIgnored(t *testing.T) {
	captured, res := generateCaptureThinking(t, map[string]any{"cache_control": true, "bogus": 1})
	if captured.Thinking == nil || captured.Thinking.Type != "disabled" {
		t.Fatalf("未知 opts 键不得改变 thinking 默认, got %+v", captured.Thinking)
	}
	if res.Text != "ok" || res.Usage.Input != 1 || res.Usage.Output != 2 {
		t.Fatalf("未知 opts 键不得改变解析: %+v", res)
	}
}

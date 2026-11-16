package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// capturedChat 是假 OpenAI 兼容端点捕获的一次请求:协议形状断言的原料。
type capturedChat struct {
	Path string
	Auth string
	Body map[string]any
}

// newFakeOpenAI 起一个 /chat/completions 假端点:抓请求、回固定响应。
func newFakeOpenAI(t *testing.T, response string) (*httptest.Server, *capturedChat) {
	t.Helper()
	cap := &capturedChat{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		cap.Path = r.URL.Path
		cap.Auth = r.Header.Get("Authorization")
		_ = json.Unmarshal(raw, &cap.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

// textResponse 是最小合法 chat.completion 文本响应。
const textResponse = `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"deepseek-chat",
	"choices":[{"index":0,"message":{"role":"assistant","content":"你好,河里见"},"finish_reason":"stop"}],
	"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`

// 文本全链路:system+user 文本进 → 请求形状(model/系统消息/用户消息)对;
// 响应 → IR Result(text + usage),tool_calls 为空。密钥只以环境变量名进配置,
// 值通过 Authorization: Bearer 到达端点。
func TestOpenAICompatTextRoundtrip(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	t.Setenv("TEST_OPENAI_KEY", "sk-test-value")

	m := NewOpenAICompat("deepseek-chat", srv.URL, "TEST_OPENAI_KEY")
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "打个招呼"}}}}
	res, err := m.Generate(context.Background(), "你是终端里的编程助手", nil, msgs, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	if cap.Path != "/chat/completions" {
		t.Fatalf("want OpenAI 协议路径 /chat/completions, got %q", cap.Path)
	}
	if cap.Auth != "Bearer sk-test-value" {
		t.Fatalf("want Authorization Bearer from env, got %q", cap.Auth)
	}
	if cap.Body["model"] != "deepseek-chat" {
		t.Fatalf("want model=deepseek-chat, got %v", cap.Body["model"])
	}
	msgList, _ := cap.Body["messages"].([]any)
	if len(msgList) != 2 {
		t.Fatalf("want 2 messages (system+user), got %d", len(msgList))
	}
	sys, _ := msgList[0].(map[string]any)
	if sys["role"] != "system" || sys["content"] != "你是终端里的编程助手" {
		t.Fatalf("system prompt must map to role=system message, got %v", sys)
	}
	user, _ := msgList[1].(map[string]any)
	if user["role"] != "user" || user["content"] != "打个招呼" {
		t.Fatalf("user text must map to role=user message, got %v", user)
	}

	if res.Text != "你好,河里见" {
		t.Fatalf("want choices[0].message.content 原文, got %q", res.Text)
	}
	if res.Usage.Input != 11 || res.Usage.Output != 7 {
		t.Fatalf("want usage 11/7(prompt/completion), got %+v", res.Usage)
	}
	if len(res.ToolCalls) != 0 {
		t.Fatalf("文本响应不得产生 tool_calls, got %+v", res.ToolCalls)
	}
}

// 密钥环境变量名为空(ollama 等本地后端)→ 不带 Authorization 头,不是错误。
func TestOpenAICompatNoKeySendsNoAuthHeader(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	m := NewOpenAICompat("qwen3", srv.URL, "")
	if _, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err != nil {
		t.Fatalf("no-key generate must work (ollama): %v", err)
	}
	if cap.Auth != "" {
		t.Fatalf("无密钥不得带 Authorization 头, got %q", cap.Auth)
	}
}

// base URL 尾部带斜杠(配置常见手滑)不得产生双斜杠路径。
func TestOpenAICompatTrailingSlashBaseURL(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	m := NewOpenAICompat("m", srv.URL+"/", "")
	if _, err := m.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil); err != nil {
		t.Fatalf("generate: %v", err)
	}
	if cap.Path != "/chat/completions" {
		t.Fatalf("want 单斜杠路径 /chat/completions, got %q", cap.Path)
	}
}

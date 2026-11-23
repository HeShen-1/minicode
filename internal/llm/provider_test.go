package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
)

// writeToml 在隔离目录写配置(与 config 包测试同款 helper)。
func writeTomlLlm(t *testing.T, content string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	p := filepath.Join(dir, ".minicode.toml")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// httptest 起一个假 anthropic 端点:抓请求、回最小合法响应。
// 证明 #15 验收「写 toml 指定 default_provider 后,请求打到对应 provider」:
// provider 名由 toml 决定,base_url_env 的值真的成为请求目标。
func TestNewProviderRoutesTomlSelectionToItsBaseURL(t *testing.T) {
	var gotPath, gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(raw, &body)
		gotModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"msg_t","type":"message","role":"assistant",
			"content":[{"type":"text","text":"routed-ok"}],
			"stop_reason":"end_turn","model":"model-b",
			"usage":{"input_tokens":1,"output_tokens":2}}`))
	}))
	defer srv.Close()

	writeTomlLlm(t, `
default_provider = "b"

[provider.b]
protocol = "anthropic"
base_url_env = "TEST_BASE_URL"
model = "model-b"
`)
	t.Setenv("TEST_BASE_URL", srv.URL)
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "test-token")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	model, err := NewProvider(cfg.Protocol, cfg.Model, cfg.BaseURL, cfg.APIKeyEnv)
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	res, err := model.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if res.Text != "routed-ok" {
		t.Fatalf("want 假端点的响应原文, got %q", res.Text)
	}
	if gotPath != "/v1/messages" {
		t.Fatalf("want anthropic 协议路径 /v1/messages, got %q", gotPath)
	}
	if gotModel != "model-b" {
		t.Fatalf("want toml 里写的 model-b, got %q", gotModel)
	}
}

// 协议校验:未知 protocol 显式报错(适配器由 protocol 决定,名字不是);
// openai-compat 自 cycle 6 起是合法协议,不再是报错案例。
func TestNewProviderUnknownProtocolErrors(t *testing.T) {
	if _, err := NewProvider("carrier-pigeon", "m", "", ""); err == nil {
		t.Fatal("未知 protocol 必须报错")
	}
	if _, err := NewProvider("", "m", "", ""); err == nil {
		t.Fatal("空 protocol 必须报错")
	}
}

// openai-compat 经工厂构造:baseURL 必填(不硬编码任何端点),
// 返回的是 OpenAICompatModel;apiKeyEnv 指向空环境变量 → 显式报错。
func TestNewProviderOpenAICompatValidation(t *testing.T) {
	if _, err := NewProvider("openai-compat", "m", "", ""); err == nil {
		t.Fatal("openai-compat 无 baseURL 必须报错(端点只能来自配置)")
	}
	t.Setenv("MISSING_COMPAT_KEY", "")
	if _, err := NewProvider("openai-compat", "m", "https://api.deepseek.com", "MISSING_COMPAT_KEY"); err == nil {
		t.Fatal("apiKeyEnv 指向空环境变量必须报错")
	}

	m, err := NewProvider("openai-compat", "m", "https://api.deepseek.com", "", WithRetries(0))
	if err != nil {
		t.Fatalf("合法构造不应报错: %v", err)
	}
	if _, ok := m.(*OpenAICompatModel); !ok {
		t.Fatalf("want *OpenAICompatModel, got %T", m)
	}
}

// #63:工厂缺省套上重试装饰器(两协议只有这一处策略);WithRetries(0) 关闭,
// 返回裸适配器;负数点名报错。
func TestNewProviderRetryWiring(t *testing.T) {
	m, err := NewProvider("anthropic", "glm-5.3-flash", "", "")
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if r, ok := m.(*retried); !ok || r.policy.Max != DefaultRetries {
		t.Fatalf("default must wrap with %d retries, got %T %+v", DefaultRetries, m, m)
	}
	m, err = NewProvider("anthropic", "glm-5.3-flash", "", "", WithRetries(20))
	if r, ok := m.(*retried); err != nil || !ok || r.policy.Max != 20 {
		t.Fatalf("WithRetries(20) must win, got %T %+v err=%v", m, m, err)
	}
	if _, err := NewProvider("anthropic", "m", "", "", WithRetries(-1)); err == nil || !strings.Contains(err.Error(), "重试次数") {
		t.Fatalf("negative retries must be rejected, got %v", err)
	}
}

// 配置缺省与 llm 缺省是同一个数:两处各写一份常量,用测试钉住。
func TestDefaultRetriesMatchConfig(t *testing.T) {
	if DefaultRetries != config.DefaultAPIRetries {
		t.Fatalf("llm.DefaultRetries=%d, config.DefaultAPIRetries=%d", DefaultRetries, config.DefaultAPIRetries)
	}
}

// #18 验收:toml 一改 default_provider 即切后端——openai-compat provider
// 经完整配置路径(config.Load → NewProvider)把请求打到 base_url_env 指向的
// 端点 /chat/completions,密钥以 Bearer 头到达,响应文本流回 IR。
func TestNewProviderRoutesTomlOpenAICompatToItsBaseURL(t *testing.T) {
	var gotPath, gotAuth, gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(raw, &body)
		gotModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"compat-routed-ok"}}],
			"usage":{"prompt_tokens":3,"completion_tokens":4}}`))
	}))
	defer srv.Close()

	writeTomlLlm(t, `
default_provider = "deepseek"

[provider.deepseek]
protocol = "openai-compat"
base_url_env = "TEST_COMPAT_BASE_URL"
api_key_env = "TEST_COMPAT_API_KEY"
model = "deepseek-chat"
`)
	t.Setenv("TEST_COMPAT_BASE_URL", srv.URL)
	t.Setenv("TEST_COMPAT_API_KEY", "sk-compat-test")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	model, err := NewProvider(cfg.Protocol, cfg.Model, cfg.BaseURL, cfg.APIKeyEnv)
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	res, err := model.Generate(context.Background(), "sys", nil,
		[]Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if res.Text != "compat-routed-ok" {
		t.Fatalf("want 假端点的响应原文, got %q", res.Text)
	}
	if gotPath != "/chat/completions" {
		t.Fatalf("want openai 协议路径 /chat/completions, got %q", gotPath)
	}
	if gotAuth != "Bearer sk-compat-test" {
		t.Fatalf("want Bearer 密钥来自 api_key_env, got %q", gotAuth)
	}
	if gotModel != "deepseek-chat" {
		t.Fatalf("want toml 里写的 deepseek-chat, got %q", gotModel)
	}
}

// anthropic 协议 + 空 baseURL = SDK 默认端点(读 ANTHROPIC_BASE_URL);
// 关闭重试时工厂返回裸适配器。
func TestNewProviderAnthropicNoBaseURLIsLegacyConstruction(t *testing.T) {
	m, err := NewProvider("anthropic", "glm-5.3-flash", "", "", WithRetries(0))
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if _, ok := m.(*AnthropicModel); !ok {
		t.Fatalf("want *AnthropicModel, got %T", m)
	}
}

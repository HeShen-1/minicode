package llm_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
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
	model, err := llm.NewProvider(cfg.Protocol, cfg.Model, cfg.BaseURL, cfg.APIKeyEnv)
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	res, err := model.Generate(context.Background(), "sys", nil,
		[]llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "hi"}}}}, nil)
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
	if _, err := llm.NewProvider("carrier-pigeon", "m", "", ""); err == nil {
		t.Fatal("未知 protocol 必须报错")
	}
	if _, err := llm.NewProvider("", "m", "", ""); err == nil {
		t.Fatal("空 protocol 必须报错")
	}
}

// openai-compat 经工厂构造:baseURL 必填(不硬编码任何端点),
// 返回的是 OpenAICompatModel;apiKeyEnv 指向空环境变量 → 显式报错。
func TestNewProviderOpenAICompatValidation(t *testing.T) {
	if _, err := llm.NewProvider("openai-compat", "m", "", ""); err == nil {
		t.Fatal("openai-compat 无 baseURL 必须报错(端点只能来自配置)")
	}
	t.Setenv("MISSING_COMPAT_KEY", "")
	if _, err := llm.NewProvider("openai-compat", "m", "https://api.deepseek.com", "MISSING_COMPAT_KEY"); err == nil {
		t.Fatal("apiKeyEnv 指向空环境变量必须报错")
	}

	m, err := llm.NewProvider("openai-compat", "m", "https://api.deepseek.com", "", llm.WithRetries(0))
	if err != nil {
		t.Fatalf("合法构造不应报错: %v", err)
	}
	if _, ok := m.(*llm.OpenAICompatModel); !ok {
		t.Fatalf("want *llm.OpenAICompatModel, got %T", m)
	}
}

// 配置缺省与 llm 缺省是同一个数:两处各写一份常量,用测试钉住。
func TestDefaultRetriesMatchConfig(t *testing.T) {
	if llm.DefaultRetries != config.DefaultAPIRetries {
		t.Fatalf("llm.DefaultRetries=%d, config.DefaultAPIRetries=%d", llm.DefaultRetries, config.DefaultAPIRetries)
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
	model, err := llm.NewProvider(cfg.Protocol, cfg.Model, cfg.BaseURL, cfg.APIKeyEnv)
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	res, err := model.Generate(context.Background(), "sys", nil,
		[]llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "hi"}}}}, nil)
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
	m, err := llm.NewProvider("anthropic", "glm-5.3-flash", "", "", llm.WithRetries(0))
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if _, ok := m.(*llm.AnthropicModel); !ok {
		t.Fatalf("want *llm.AnthropicModel, got %T", m)
	}
}

// P2-3：核对 config.BuiltinPresets() 的 5 家非自定义内置预设与兼容矩阵文档、协议工厂一致，
// 且全部预设经 NewProvider(..., WithRetries(1)) 可直接构造。
func TestBuiltinPresetsConstructAndMatchMatrix(t *testing.T) {
	want := map[string]struct {
		protocol, baseURL, apiKeyEnv, model string
	}{
		"anthropic":  {"anthropic", "https://api.anthropic.com", "ANTHROPIC_API_KEY", "claude-sonnet-4-6"},
		"openai":     {"openai-compat", "https://api.openai.com/v1", "OPENAI_API_KEY", "gpt-5"},
		"deepseek":   {"openai-compat", "https://api.deepseek.com", "DEEPSEEK_API_KEY", "deepseek-chat"},
		"glm":        {"openai-compat", "https://open.bigmodel.cn/api/paas/v4", "GLM_API_KEY", "glm-4.7"},
		"openrouter": {"openai-compat", "https://openrouter.ai/api/v1", "OPENROUTER_API_KEY", "openai/gpt-5"},
	}
	seen := 0
	for _, p := range config.BuiltinPresets() {
		if p.Custom {
			continue
		}
		exp, ok := want[p.Name]
		if !ok {
			t.Fatalf("unexpected builtin preset %q", p.Name)
		}
		seen++
		if p.Protocol != exp.protocol || p.BaseURL != exp.baseURL || p.APIKeyEnv != exp.apiKeyEnv || p.Model != exp.model {
			t.Fatalf("preset %s = %+v, want %+v", p.Name, p, exp)
		}
		t.Setenv(p.APIKeyEnv, "sk-preset-"+p.Name)
		if _, err := llm.NewProvider(p.Protocol, p.Model, p.BaseURL, p.APIKeyEnv, llm.WithRetries(1)); err != nil {
			t.Fatalf("NewProvider(%s): %v", p.Name, err)
		}
	}
	if seen != len(want) {
		t.Fatalf("verified %d builtin presets, want %d", seen, len(want))
	}
}

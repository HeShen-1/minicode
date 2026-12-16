package config

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

type presetTestTransport func(*http.Request) (*http.Response, error)

func (f presetTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestSetupPresetRuntimeRoundTrips(t *testing.T) {
	cases := []struct {
		name, protocol, baseURL, keyEnv, model, origin, path string
	}{
		{"anthropic", "anthropic", "https://api.anthropic.com", "ANTHROPIC_API_KEY", "claude-sonnet-4-6", "https://api.anthropic.com", "/v1/messages"},
		{"openai", "openai-compat", "https://api.openai.com/v1", "OPENAI_API_KEY", "gpt-5", "https://api.openai.com", "/v1/chat/completions"},
		{"deepseek", "openai-compat", "https://api.deepseek.com", "DEEPSEEK_API_KEY", "deepseek-chat", "https://api.deepseek.com", "/chat/completions"},
		{"glm", "openai-compat", "https://open.bigmodel.cn/api/paas/v4", "GLM_API_KEY", "glm-4.7", "https://open.bigmodel.cn", "/api/paas/v4/chat/completions"},
		{"openrouter", "openai-compat", "https://openrouter.ai/api/v1", "OPENROUTER_API_KEY", "openai/gpt-5", "https://openrouter.ai", "/api/v1/chat/completions"},
	}
	var order []string
	for _, p := range BuiltinPresets() {
		order = append(order, p.Name)
	}
	if want := []string{"anthropic", "openai", "deepseek", "glm", "openrouter", "custom-openai", "custom-anthropic"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("preset order = %v, want %v", order, want)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, global, _ := runtimeFixture(t)
			t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
			t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "")
			t.Setenv(tc.keyEnv, "")
			p, found := FindPreset(tc.name)
			if !found {
				t.Fatal("missing preset")
			}
			in := SetupInput{p.Name, p.Protocol, p.BaseURL, p.APIKeyEnv, p.Model, "zh"}
			if err := WriteGlobalConfig(global, in); err != nil {
				t.Fatalf("writing setup before exporting a key: %v", err)
			}
			if _, err := LoadRuntime(base, RuntimeOverrides{}); err == nil || !strings.Contains(err.Error(), tc.keyEnv) {
				t.Fatalf("expected runtime to require %s, got %v", tc.keyEnv, err)
			}
			const fakeKey = "fake-test-credential"
			t.Setenv(tc.keyEnv, fakeKey)
			cfg, err := LoadRuntime(base, RuntimeOverrides{})
			if err != nil {
				t.Fatal(err)
			}
			want := Selection{Name: tc.name, Protocol: tc.protocol, BaseURL: tc.baseURL, APIKeyEnv: tc.keyEnv, Model: tc.model}
			if cfg.Selection != want || cfg.Language != "zh" {
				t.Fatalf("selection = %+v, language = %q", cfg.Selection, cfg.Language)
			}
			doc, err := os.ReadFile(global)
			if err != nil || bytes.Contains(doc, []byte(fakeKey)) {
				t.Fatalf("expected a readable config without the credential, read error = %v", err)
			}

			// 拦截两种适配器的 HTTP 请求，核对真实预设的路径与鉴权，保持测试离线。
			original := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = original })
			http.DefaultTransport = presetTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Scheme+"://"+req.URL.Host != tc.origin || req.URL.Path != tc.path {
					t.Fatalf("request URL = %s", req.URL)
				}
				if req.Header.Get("Authorization") != "Bearer "+fakeKey &&
					!(tc.protocol == "anthropic" && req.Header.Get("X-Api-Key") == fakeKey) {
					t.Fatal("key was not resolved from the configured environment")
				}
				body := `{"choices":[{"message":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
				if tc.protocol == "anthropic" {
					body = `{"type":"message","role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"read","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1}}`
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			})
			m, err := llm.NewProvider(cfg.Selection.Protocol, cfg.Selection.Model, cfg.Selection.BaseURL, cfg.Selection.APIKeyEnv, llm.WithRetries(0))
			if err != nil {
				t.Fatal(err)
			}
			var captures []llm.RequestCapture
			ctx := llm.WithRequestObserver(context.Background(), func(c llm.RequestCapture) { captures = append(captures, c) })
			msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "Read a file"}}}}
			res, err := m.Generate(ctx, "", []llm.ToolInfo{{Name: "read"}}, msgs, nil)
			if err != nil || len(res.ToolCalls) != 1 || res.ToolCalls[0].Name != "read" {
				t.Fatalf("tool response = %+v, err = %v", res.ToolCalls, err)
			}
			if len(captures) != 1 || captures[0].RedactedEndpoint != tc.origin || captures[0].Model != tc.model ||
				bytes.Contains(captures[0].Payload, []byte(fakeKey)) {
				t.Fatal("capture must include the redacted endpoint and model without the credential")
			}
		})
	}
}

func TestValidateSetupInput(t *testing.T) {
	valid := SetupInput{"my-provider_2", "openai-compat", "http://localhost:11434/v1", "_CUSTOM_API_KEY", "model", "en"}
	cases := []struct {
		field, value string
	}{
		{"provider", ""}, {"provider", "../bad"}, {"provider", "bad.alias"},
		{"protocol", "openai"},
		{"base_url", "ftp://example.com"}, {"base_url", "https:///path"}, {"base_url", "https://user:pass@example.com"},
		{"base_url", "https://example.com?x=y"}, {"base_url", "https://example.com?"}, {"base_url", "https://example.com#"},
		{"base_url", "https://example.com#fragment"},
		{"model", " "}, {"model", "[1M]"},
		{"api_key_env", "sk-ant-test-secret"}, {"api_key_env", "sk-test-secret"}, {"api_key_env", "Bearer test-secret"},
		{"api_key_env", "token:secret"}, {"api_key_env", "contains spaces"}, {"api_key_env", "2INVALID"},
		{"api_key_env", "sk_live_secret"}, {"language", "fr"},
	}
	for _, tc := range cases {
		t.Run(tc.field+"/"+tc.value, func(t *testing.T) {
			in := valid
			switch tc.field {
			case "provider":
				in.ProviderName = tc.value
			case "protocol":
				in.Protocol = tc.value
			case "base_url":
				in.BaseURL = tc.value
			case "model":
				in.Model = tc.value
			case "api_key_env":
				in.APIKeyEnv = tc.value
			case "language":
				in.Language = tc.value
			}
			err := ValidateSetupInput(in)
			var invalid *SetupInputError
			if !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Fatalf("validation error = %v, want field %s", err, tc.field)
			}
			if tc.field == "api_key_env" && (!strings.Contains(err.Error(), "never plaintext secrets") || strings.Contains(err.Error(), tc.value)) {
				t.Fatalf("unsafe diagnostic: %v", err)
			}
		})
	}
	if err := ValidateSetupInput(valid); err != nil {
		t.Fatal(err)
	}
}

func TestWriteGlobalConfigAtomicReplacement(t *testing.T) {
	base, _, _ := runtimeFixture(t)
	dir := filepath.Join(t.TempDir(), "minicode")
	path := filepath.Join(dir, "config.toml")
	t.Setenv("MINICODE_CONFIG", path)
	in := SetupInput{"custom-local", "openai-compat", "http://127.0.0.1:11434/v1", "", "model", "en"}
	if err := WriteGlobalConfig(path, in); err != nil {
		t.Fatal(err)
	}
	for p, mode := range map[string]os.FileMode{path: 0o600, dir: 0o700} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != mode {
			t.Fatalf("permissions for %s = %o, want %o", p, info.Mode().Perm(), mode)
		}
	}
	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil || cfg.Selection.APIKeyEnv != "" || cfg.Selection.Model != "model" {
		t.Fatalf("anonymous custom config: selection = %+v, err = %v", cfg.Selection, err)
	}
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	in.APIKeyEnv = "sk-pasted-secret"
	if err := WriteGlobalConfig(path, in); err == nil {
		t.Fatal("accepted a plaintext key")
	}
	current, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(current, old) {
		t.Fatalf("invalid input changed the existing file, read error = %v", err)
	}
	in.APIKeyEnv = ""
	in.Model = "new-model"
	if err := WriteGlobalConfig(path, in); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil || os.SameFile(before, after) {
		t.Fatalf("expected the complete file to replace the previous inode, stat error = %v", err)
	}
	cfg, err = LoadRuntime(base, RuntimeOverrides{})
	if err != nil || cfg.Selection.Model != "new-model" {
		t.Fatalf("replacement model = %q, err = %v", cfg.Selection.Model, err)
	}
	if err := WriteGlobalConfig(dir, in); err == nil {
		t.Fatal("renamed a config file over a directory")
	}
	entries, err := os.ReadDir(filepath.Dir(dir))
	if err != nil || len(entries) != 1 || entries[0].Name() != "minicode" {
		t.Fatalf("failed rename left a temporary file: %v, err = %v", entries, err)
	}
}

func TestNeedsFirstRunSetup(t *testing.T) {
	keys := []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY",
		"DEEPSEEK_API_KEY", "GLM_API_KEY", "OPENROUTER_API_KEY",
	}
	for _, key := range keys {
		t.Setenv(key, "")
	}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("MINICODE_CONFIG", "")
	configRoot, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if p, err := GlobalConfigPath(); err != nil || p != filepath.Join(configRoot, "minicode", "config.toml") {
		t.Fatalf("default config path = %q, err = %v", p, err)
	}

	path := filepath.Join(dir, "override.toml")
	t.Setenv("MINICODE_CONFIG", path)
	if got, err := GlobalConfigPath(); err != nil || got != path {
		t.Fatalf("override = %q, err = %v", got, err)
	}
	assertNeeded := func(t *testing.T, want bool) {
		t.Helper()
		if got, err := NeedsFirstRunSetup(); err != nil || got != want {
			t.Fatalf("NeedsFirstRunSetup() = %v, %v, want %v", got, err, want)
		}
	}
	assertNeeded(t, true)
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "test-present")
			assertNeeded(t, false)
		})
	}
	writeConfigFixture(t, path, "")
	assertNeeded(t, false)

	t.Setenv("MINICODE_CONFIG", filepath.Join(path, "config.toml"))
	if needed, err := NeedsFirstRunSetup(); needed || err == nil {
		t.Fatalf("invalid config path: needed = %v, err = %v", needed, err)
	}
}

func clearSetupEnv(t *testing.T) {
	t.Helper()
	for _, k := range append([]string{"ANTHROPIC_BASE_URL", "ANTHROPIC_MODEL"}, setupKnownEnvVars...) {
		t.Setenv(k, "")
	}
}

func TestDetectExistingSetupGlobalTrustedAndEnv(t *testing.T) {
	clearSetupEnv(t)
	base, global, store := runtimeFixture(t)
	writeConfigFixture(t, global, `
language = "zh"
default_provider = "openai"

[provider.openai]
model = "gpt-5-mini"

[provider.custom-lab]
protocol = "openai-compat"
base_url = "http://localhost:8080/v1"
api_key_env = "LAB_API_KEY"
model = "lab-v1"
`)
	projectCfg := filepath.Join(base, configFileName)
	writeConfigFixture(t, projectCfg, `
default_provider = "glm"

[provider.glm]
model = "glm-5.4"
`)
	const secretVal = "super-secret-value-never-leak"
	t.Setenv("LAB_API_KEY", secretVal)
	t.Setenv("ANTHROPIC_BASE_URL", "https://proxy.example.com")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", secretVal)
	t.Setenv("ANTHROPIC_MODEL", "claude-sonnet-4-6[1M]")

	// 未受信任的项目绝不能导入任何供应商或端点。
	untrusted := DetectExistingSetup(base)
	if !untrusted.GlobalConfigExists || untrusted.Language != "zh" || untrusted.DefaultProvider != "openai" {
		t.Fatalf("untrusted detection header = %+v", untrusted)
	}
	for _, p := range untrusted.Providers {
		if p.Name == "glm" || p.Source == "project" {
			t.Fatalf("untrusted project leaked provider into setup detection: %+v", p)
		}
		if strings.Contains(p.Name+p.BaseURL+p.APIKeyEnv+p.Model, secretVal) {
			t.Fatalf("secret leaked in detected provider: %+v", p)
		}
	}

	// 受信任后自动发现项目配置的 glm-5.4，并保留全局和环境变量候选项。
	if err := store.Set(base, true); err != nil {
		t.Fatal(err)
	}
	got := DetectExistingSetup(base)
	byName := make(map[string]DetectedProvider, len(got.Providers))
	for _, p := range got.Providers {
		byName[p.Name] = p
		if strings.Contains(p.Name+p.BaseURL+p.APIKeyEnv+p.Model, secretVal) {
			t.Fatalf("secret leaked in detected provider: %+v", p)
		}
	}
	for _, envVar := range got.EnvVarsSet {
		if strings.Contains(envVar, secretVal) {
			t.Fatalf("secret leaked in EnvVarsSet: %q", envVar)
		}
	}
	if got.Providers[0].Name != "openai" {
		t.Fatalf("expected default_provider openai first, got %+v", got.Providers)
	}
	if p := byName["glm"]; p.Source != "project" || p.Model != "glm-5.4" || p.BaseURL != "https://open.bigmodel.cn/api/paas/v4" || p.APIKeyEnv != "GLM_API_KEY" || p.EnvSet {
		t.Fatalf("unexpected project glm detection: %+v", p)
	}
	if p := byName["custom-lab"]; p.Source != "global" || !p.EnvSet || p.APIKeyEnv != "LAB_API_KEY" {
		t.Fatalf("unexpected global custom-lab detection: %+v", p)
	}
	if p := byName["anthropic"]; p.Source != "env" || !p.EnvSet || p.BaseURL != "https://proxy.example.com" || p.APIKeyEnv != "ANTHROPIC_AUTH_TOKEN" || p.Model != "claude-sonnet-4-6" {
		t.Fatalf("unexpected env anthropic detection: %+v", p)
	}
}

func TestDetectExistingSetupEnvFallbackWhenAnthropicExists(t *testing.T) {
	clearSetupEnv(t)
	base, global, _ := runtimeFixture(t)
	writeConfigFixture(t, global, `
default_provider = "anthropic"

[provider.anthropic]
protocol = "anthropic"
base_url = "https://api.anthropic.com"
api_key_env = "ANTHROPIC_API_KEY"
model = "claude-sonnet-4-6"
`)
	t.Setenv("ANTHROPIC_BASE_URL", "https://gateway.internal")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "token-present")
	t.Setenv("DEEPSEEK_API_KEY", "ds-present")

	got := DetectExistingSetup(base)
	byName := make(map[string]DetectedProvider, len(got.Providers))
	for _, p := range got.Providers {
		byName[p.Name] = p
	}
	if p := byName["env"]; p.Source != "env" || p.BaseURL != "https://gateway.internal" || p.APIKeyEnv != "ANTHROPIC_AUTH_TOKEN" || !p.EnvSet {
		t.Fatalf("expected env fallback candidate when anthropic differs, got %+v", p)
	}
	if p := byName["deepseek"]; p.Source != "env" || !p.EnvSet || p.APIKeyEnv != "DEEPSEEK_API_KEY" {
		t.Fatalf("expected env-ready deepseek candidate, got %+v", p)
	}
}

func TestWriteGlobalConfigMergePreservesOtherSections(t *testing.T) {
	clearSetupEnv(t)
	base, global, _ := runtimeFixture(t)
	writeConfigFixture(t, global, `
language = "en"
default_provider = "openai"
model = "stale-top-level-model"
private_capture = true

[permissions]
mode = "work"
allow_commands = ["go test"]
deny_commands = ["rm -rf /"]
protect_paths = [".env"]

[web_fetch]
enabled = true
allow_hosts = ["docs.example.com"]
max_bytes = 65536
timeout_ms = 12000

[attachments]
max_edge = 1600
max_bytes = 1048576

[agent]
max_turns = 18

[mcp.docs]
command = "echo"
args = ["hello"]

[provider.openai]
protocol = "openai-compat"
base_url = "https://api.openai.com/v1"
api_key_env = "OPENAI_API_KEY"
model = "gpt-5"

[provider.glm]
protocol = "openai-compat"
base_url_env = "OLD_GLM_URL"
api_key_env = "GLM_API_KEY"
model = "glm-4.7"
`)
	in := SetupInput{
		ProviderName: "glm",
		Protocol:     "openai-compat",
		BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
		APIKeyEnv:    "GLM_API_KEY",
		Model:        "glm-5.4",
		Language:     "zh",
	}
	if err := WriteGlobalConfig(global, in); err != nil {
		t.Fatalf("merge write failed: %v", err)
	}
	t.Setenv("GLM_API_KEY", "test-key")
	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime after merge failed: %v", err)
	}
	if cfg.Language != "zh" || !cfg.Capture || cfg.Mode != "work" || cfg.Agent.MaxTurns != 18 {
		t.Fatalf("lost top-level/permissions/agent settings: lang=%q capture=%v mode=%q turns=%d", cfg.Language, cfg.Capture, cfg.Mode, cfg.Agent.MaxTurns)
	}
	if !cfg.WebFetch.Enabled || !reflect.DeepEqual(cfg.WebFetch.AllowHosts, []string{"docs.example.com"}) || cfg.WebFetch.MaxBytes != 65536 {
		t.Fatalf("lost web_fetch settings: %+v", cfg.WebFetch)
	}
	if cfg.Attachments.MaxEdge != 1600 || cfg.Attachments.MaxBytes != 1048576 {
		t.Fatalf("lost attachments settings: %+v", cfg.Attachments)
	}
	if _, ok := cfg.MCP.Servers["docs"]; !ok {
		t.Fatalf("lost mcp settings: %+v", cfg.MCP.Servers)
	}
	if cfg.Selection.Name != "glm" || cfg.Selection.Model != "glm-5.4" || cfg.Selection.BaseURL != "https://open.bigmodel.cn/api/paas/v4" {
		t.Fatalf("updated provider selection = %+v", cfg.Selection)
	}
	// 确认原有其他供应商 openai 仍在配置中且可切换使用。
	t.Setenv("OPENAI_API_KEY", "test-openai")
	other, err := LoadRuntime(base, RuntimeOverrides{Model: "openai"})
	if err != nil || other.Selection.Name != "openai" || other.Selection.Model != "gpt-5" {
		t.Fatalf("lost other provider openai: selection = %+v, err = %v", other.Selection, err)
	}
}

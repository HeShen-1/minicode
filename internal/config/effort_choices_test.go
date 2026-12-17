package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseEffort(t *testing.T) {
	valid := []struct {
		raw  string
		want string
	}{
		{"", "off"},
		{"   \t\n ", "off"},
		{"off", "off"},
		{"OFF", "off"},
		{"Low", "low"},
		{" medium ", "medium"},
		{"HIGH", "high"},
		{"XHigh", "xhigh"},
		{"MaX", "max"},
	}
	for _, tc := range valid {
		got, err := ParseEffort(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("ParseEffort(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
	}

	for _, bad := range []string{"ultra", "none", "on", "true", "1", "high!"} {
		got, err := ParseEffort(bad)
		if err == nil || got != "" || !strings.Contains(err.Error(), "effort") || !strings.Contains(err.Error(), bad) {
			t.Errorf("ParseEffort(%q) = (%q, %v), want explicit error naming effort and value", bad, got, err)
		}
	}
}

func TestEffortOptsForProtocol(t *testing.T) {
	for _, protocol := range []string{"anthropic", "openai-compat", "unknown"} {
		for _, off := range []string{"", "  ", "off", "OFF", "invalid"} {
			if got := EffortOptsForProtocol(protocol, off); got != nil {
				t.Errorf("EffortOptsForProtocol(%q, %q) = %v, want nil", protocol, off, got)
			}
		}
	}

	anthropicWant := map[string]int{
		"low":    1024,
		"medium": 2048,
		"high":   3072,
		"xhigh":  6144,
		"max":    12288,
	}
	for lvl, budget := range anthropicWant {
		got := EffortOptsForProtocol("anthropic", strings.ToUpper(lvl))
		want := map[string]any{"thinking": true, "thinking_budget": budget}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("anthropic(%s) = %v, want %v", lvl, got, want)
		}
		if _, hasMaxTokens := got["max_tokens"]; hasMaxTokens {
			t.Errorf("anthropic(%s) must not set max_tokens: %v", lvl, got)
		}
	}

	openaiWant := map[string]string{
		"low":    "low",
		"medium": "medium",
		"high":   "high",
		"xhigh":  "high",
		"max":    "high",
	}
	for lvl, expected := range openaiWant {
		got := EffortOptsForProtocol("openai-compat", lvl)
		want := map[string]any{"reasoning_effort": expected}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("openai-compat(%s) = %v, want %v", lvl, got, want)
		}
		if _, hasMaxTokens := got["max_tokens"]; hasMaxTokens {
			t.Errorf("openai-compat(%s) must not set max_tokens: %v", lvl, got)
		}
	}

	if got := EffortOptsForProtocol("unknown", "high"); got != nil {
		t.Errorf("unknown protocol = %v, want nil", got)
	}
}

func TestRuntimeEffortValidationAndTrust(t *testing.T) {
	base, global, store := runtimeFixture(t)
	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Effort != "off" {
		t.Fatalf("default Effort = %q, want off", cfg.Effort)
	}

	writeConfigFixture(t, global, "effort = \"HIGH\"\n")
	writeConfigFixture(t, filepath.Join(base, configFileName), "effort = \"max\"\n")

	cfg, err = LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Effort != "high" {
		t.Fatalf("untrusted project overrode Effort: got %q, want high", cfg.Effort)
	}
	if !strings.Contains(strings.Join(cfg.Warnings, "\n"), "untrusted project: ignored effort") {
		t.Fatalf("missing untrusted effort warning: %v", cfg.Warnings)
	}

	if err := store.Set(base, true); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Effort != "max" {
		t.Fatalf("trusted project Effort = %q, want max", cfg.Effort)
	}

	for _, tc := range []struct {
		name  string
		inPjt bool
		body  string
	}{
		{"global invalid", false, "effort = \"turbo\"\n"},
		{"project invalid", true, "effort = \"bogus\"\n"},
		{"non-string", false, "effort = 2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, g, _ := runtimeFixture(t)
			target := g
			if tc.inPjt {
				target = filepath.Join(b, configFileName)
			}
			writeConfigFixture(t, target, tc.body)
			if _, err := LoadRuntime(b, RuntimeOverrides{}); err == nil || !strings.Contains(err.Error(), "effort") {
				t.Fatalf("LoadRuntime(%s) err = %v, want error naming effort", tc.name, err)
			}
		})
	}
}

func TestRuntimeProviderChoicesOrderingAndMetadata(t *testing.T) {
	base, global, store := runtimeFixture(t)
	for _, env := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "DEEPSEEK_API_KEY", "GLM_API_KEY", "OPENROUTER_API_KEY", "ANTHROPIC_BASE_URL", "CUSTOM_EMPTY_KEY"} {
		t.Setenv(env, "")
	}
	t.Setenv("OPENAI_API_KEY", "sk-openai-ready")
	t.Setenv("CUSTOM_READY_KEY", "sk-custom-ready")
	t.Setenv("VALID_PROXY_URL", "https://proxy.example.com/v1")

	writeConfigFixture(t, global, `default_provider = "glm"
[provider.glm]
protocol = "openai-compat"
base_url = "https://open.bigmodel.cn/api/paas/v4"
api_key_env = "CUSTOM_READY_KEY"
model = "glm-5[1M]"

[provider.zeta]
protocol = "openai-compat"
base_url_env = "VALID_PROXY_URL"
api_key_env = "CUSTOM_READY_KEY"
model = "zeta-1[2M]"

[provider.alpha]
protocol = "openai-compat"
base_url = "http://127.0.0.1:11434/v1"
api_key_env = "CUSTOM_EMPTY_KEY"
model = "alpha-local"
`)
	// 未受信任项目的 provider 既不能覆盖配置，也不能混入候选清单。
	writeConfigFixture(t, filepath.Join(base, configFileName), `[provider.proj_only]
protocol = "openai-compat"
base_url = "http://127.0.0.1:9999/v1"
model = "proj-model"
`)

	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}

	gotAliases := make([]string, len(cfg.ProviderChoices))
	byAlias := make(map[string]ProviderChoice, len(cfg.ProviderChoices))
	for i, c := range cfg.ProviderChoices {
		gotAliases[i] = c.Alias
		byAlias[c.Alias] = c
		if strings.Contains(c.BaseURL, "supersecret") || strings.Contains(c.BaseURL, "leak") ||
			strings.Contains(c.APIKeyEnv, "sk-") {
			t.Fatalf("choice %q leaked secret material: %+v", c.Alias, c)
		}
	}

	// Active(glm) → Configured(alpha, zeta) → Builtin KeyReady(openai) → Builtin !KeyReady(anthropic, deepseek, openrouter)
	// 已显式配置 provider 且未显式配置/激活 default 时，不再重复展示内置 default。
	wantOrder := []string{"glm", "alpha", "zeta", "openai", "anthropic", "deepseek", "openrouter"}
	if !reflect.DeepEqual(gotAliases, wantOrder) {
		t.Fatalf("ProviderChoices order = %v, want %v", gotAliases, wantOrder)
	}

	glm := byAlias["glm"]
	if !glm.Active || !glm.Configured || !glm.KeyReady || glm.Model != "glm-5" || glm.Protocol != "openai-compat" || glm.APIKeyEnv != "CUSTOM_READY_KEY" {
		t.Fatalf("unexpected active glm choice: %+v", glm)
	}
	alpha := byAlias["alpha"]
	if alpha.Active || !alpha.Configured || alpha.KeyReady || alpha.Model != "alpha-local" {
		t.Fatalf("unexpected alpha choice: %+v", alpha)
	}
	zeta := byAlias["zeta"]
	if zeta.Active || !zeta.Configured || !zeta.KeyReady || zeta.Model != "zeta-1" || zeta.BaseURL != "https://proxy.example.com/v1" {
		t.Fatalf("unexpected zeta choice: %+v", zeta)
	}
	if _, hasDefault := byAlias["default"]; hasDefault {
		t.Fatalf("unconfigured inactive default must be omitted when providers are configured: %+v", byAlias["default"])
	}
	oai := byAlias["openai"]
	if oai.Active || oai.Configured || !oai.KeyReady || oai.APIKeyEnv != "OPENAI_API_KEY" {
		t.Fatalf("unexpected openai choice: %+v", oai)
	}
	if _, leaked := byAlias["proj_only"]; leaked {
		t.Fatalf("untrusted project provider leaked into ProviderChoices: %+v", byAlias["proj_only"])
	}

	// 信任项目后，项目 provider 进入 Configured 分组（按别名排在 alpha 与 zeta 之间）。
	if err := store.Set(base, true); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	trustedAliases := make([]string, len(cfg.ProviderChoices))
	var projChoice ProviderChoice
	for i, c := range cfg.ProviderChoices {
		trustedAliases[i] = c.Alias
		if c.Alias == "proj_only" {
			projChoice = c
		}
	}
	wantTrustedOrder := []string{"glm", "alpha", "proj_only", "zeta", "openai", "anthropic", "deepseek", "openrouter"}
	if !reflect.DeepEqual(trustedAliases, wantTrustedOrder) {
		t.Fatalf("trusted ProviderChoices order = %v, want %v", trustedAliases, wantTrustedOrder)
	}
	if projChoice.Active || !projChoice.Configured || !projChoice.KeyReady || projChoice.Model != "proj-model" {
		t.Fatalf("unexpected trusted proj_only choice: %+v", projChoice)
	}
}

func TestRuntimeProviderChoicesRejectsInvalidInactiveEndpoints(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	t.Setenv("ACTIVE_KEY", "sk-active")
	t.Setenv("LEAKED_SECRET_URL", "sk-fake-secret")
	t.Setenv("CRED_URL", "https://user:pass@example.com/v1")
	t.Setenv("QUERY_URL", "https://proxy.example.com/v1?token=secret#frag")
	t.Setenv("TRAILING_HASH_URL", "https://proxy.example.com/v1#")
	t.Setenv("TRAILING_QUERY_URL", "https://proxy.example.com/v1?")
	t.Setenv("ANTHROPIC_BASE_URL", "sk-anthropic-secret-misplaced")

	writeConfigFixture(t, global, `default_provider = "active_oai"
[provider.active_oai]
protocol = "openai-compat"
base_url = "https://api.example.com/v1"
api_key_env = "ACTIVE_KEY"
model = "gpt-5"

[provider.bad_secret]
protocol = "openai-compat"
base_url_env = "LEAKED_SECRET_URL"
model = "m1"

[provider.bad_cred]
protocol = "openai-compat"
base_url_env = "CRED_URL"
model = "m2"

[provider.bad_query]
protocol = "openai-compat"
base_url_env = "QUERY_URL"
model = "m3"

[provider.bad_trailing_hash]
protocol = "openai-compat"
base_url_env = "TRAILING_HASH_URL"
model = "m4"

[provider.bad_trailing_query]
protocol = "openai-compat"
base_url_env = "TRAILING_QUERY_URL"
model = "m5"

[provider.bad_anthropic_env]
protocol = "anthropic"
model = "m6"
`)

	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	byAlias := make(map[string]ProviderChoice, len(cfg.ProviderChoices))
	for _, c := range cfg.ProviderChoices {
		byAlias[c.Alias] = c
	}
	for _, alias := range []string{"bad_secret", "bad_cred", "bad_query", "bad_trailing_hash", "bad_trailing_query", "bad_anthropic_env"} {
		ch, ok := byAlias[alias]
		if !ok {
			t.Fatalf("expected inactive provider %q in ProviderChoices", alias)
		}
		if got := ch.BaseURL; got != "" {
			t.Errorf("inactive provider %q leaked invalid BaseURL = %q, want empty", alias, got)
		}
	}
	if got := byAlias["active_oai"].BaseURL; got != "https://api.example.com/v1" {
		t.Errorf("active provider BaseURL = %q, want https://api.example.com/v1", got)
	}
}

// TestProviderChoicesAnthropicDefaultCredsKeyReady 回归 P0-2：
// 自定义 protocol="anthropic" 且未设 api_key_env 时，KeyReady 必须检查 ANTHROPIC_API_KEY / ANTHROPIC_AUTH_TOKEN，
// 两者均为空时绝不误标为 KeyReady=true。
func TestProviderChoicesAnthropicDefaultCredsKeyReady(t *testing.T) {
	cases := []struct {
		name      string
		apiKey    string
		authToken string
		wantReady bool
	}{
		{name: "both_missing", wantReady: false},
		{name: "api_key_set", apiKey: "sk-ant-test", wantReady: true},
		{name: "auth_token_set", authToken: "tok-ant-test", wantReady: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, global, _ := runtimeFixture(t)
			t.Setenv("READY_OAI_KEY", "sk-oai-ready")
			t.Setenv("ANTHROPIC_API_KEY", tc.apiKey)
			t.Setenv("ANTHROPIC_AUTH_TOKEN", tc.authToken)

			writeConfigFixture(t, global, `
default_provider = "oai"

[provider.oai]
protocol = "openai-compat"
base_url = "https://api.example.com/v1"
api_key_env = "READY_OAI_KEY"
model = "oai-1"

[provider.my_anth]
protocol = "anthropic"
base_url = "https://anthropic-proxy.example.com"
model = "claude-custom"
`)
			cfg, err := LoadRuntime(base, RuntimeOverrides{})
			if err != nil {
				t.Fatal(err)
			}
			var found bool
			for _, c := range cfg.ProviderChoices {
				if c.Alias == "my_anth" {
					found = true
					if c.KeyReady != tc.wantReady {
						t.Fatalf("my_anth KeyReady = %v, want %v (choice=%+v)", c.KeyReady, tc.wantReady, c)
					}
				}
			}
			if !found {
				t.Fatalf("my_anth missing from ProviderChoices: %+v", cfg.ProviderChoices)
			}
		})
	}
}

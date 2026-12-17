package config

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestProviderModelsOrderingAndDedup(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	t.Setenv("GLM_API_KEY", "sk-glm-test")
	t.Setenv("MINI_AGENT_MODEL", "")
	t.Setenv("ANTHROPIC_MODEL", "")

	writeConfigFixture(t, global, `default_provider = "glm"
[provider.glm]
protocol = "openai-compat"
base_url = "https://open.bigmodel.cn/api/paas/v4"
api_key_env = "GLM_API_KEY"
model = "glm-4.6[1M]"
models = ["  ", "glm-4.7[1M]", "glm-4.6", "glm-custom[2M]", "glm-4.7", ""]
`)

	cfg, err := LoadRuntime(base, RuntimeOverrides{Provider: "glm", Model: "glm-live[1M]"})
	if err != nil {
		t.Fatalf("LoadRuntime: %v", err)
	}
	active, ok := cfg.ActiveProviderChoice()
	if !ok {
		t.Fatal("ActiveProviderChoice() = false, want true")
	}
	if active.Alias != "glm" || active.Model != "glm-live" || !active.Active {
		t.Fatalf("unexpected active choice: %+v", active)
	}
	// 优先级：活跃模型 → 配置 model → 配置 models（去重/去后缀/过滤空串）→ 端点内置目录补充
	want := []string{"glm-live", "glm-4.6", "glm-4.7", "glm-custom", "glm-5.4", "glm-5.3-flash", "glm-4.5-air"}
	if !reflect.DeepEqual(active.Models, want) {
		t.Fatalf("active.Models = %v, want %v", active.Models, want)
	}

	// 验证 ActiveProviderChoice 返回深拷贝，外部修改不影响 cfg.ProviderChoices。
	active.Models[0] = "mutated"
	again, ok := cfg.ActiveProviderChoice()
	if !ok || again.Models[0] != "glm-live" {
		t.Fatalf("ActiveProviderChoice returned aliased Models slice: %v", again.Models)
	}
	if _, ok := (RuntimeConfig{}).ActiveProviderChoice(); ok {
		t.Fatal("empty RuntimeConfig.ActiveProviderChoice() must return false")
	}
	if _, ok := (RuntimeConfig{Selection: Selection{Name: "missing"}}).ActiveProviderChoice(); ok {
		t.Fatal("unmatched Selection.Name ActiveProviderChoice() must return false")
	}
}

func TestBuiltinModelCatalogEndpointAndAliasInference(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	t.Setenv("OPENAI_API_KEY", "sk-oai-test")
	t.Setenv("DEEPSEEK_API_KEY", "sk-ds-test")
	t.Setenv("OPENROUTER_API_KEY", "sk-or-test")
	t.Setenv("MINI_AGENT_MODEL", "fallback-env-model")

	// 1) anthropic 别名挂载智谱 open.bigmodel.cn/api/anthropic → 推断 GLM 模型目录（不含 Claude）。
	writeConfigFixture(t, global, `default_provider = "anthropic"
[provider.anthropic]
protocol = "anthropic"
base_url = "https://open.bigmodel.cn/api/anthropic"
api_key_env = "ANTHROPIC_API_KEY"
model = "glm-4.7"

[provider.official_claude]
protocol = "anthropic"
base_url = "https://api.anthropic.com"
api_key_env = "ANTHROPIC_API_KEY"
model = "claude-opus-4-6"

[provider.custom_relay]
protocol = "openai-compat"
base_url = "https://relay.example.com/v1"
model = "relay-a"
models = ["relay-b", "relay-a"]

[provider.empty_relay]
protocol = "openai-compat"
base_url = "https://empty-relay.example.com/v1"

[provider.spoof_host]
protocol = "openai-compat"
base_url = "https://evil-bigmodel.cn.example.com/v1"
model = "spoof-1"
`)

	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime: %v", err)
	}
	byAlias := make(map[string]ProviderChoice, len(cfg.ProviderChoices))
	for _, c := range cfg.ProviderChoices {
		byAlias[c.Alias] = c
	}

	wantZhipuAnthropic := []string{"glm-4.7", "glm-5.4", "glm-5.3-flash", "glm-4.6", "glm-4.5-air"}
	if got := byAlias["anthropic"].Models; !reflect.DeepEqual(got, wantZhipuAnthropic) {
		t.Fatalf("anthropic(bigmodel.cn).Models = %v, want %v", got, wantZhipuAnthropic)
	}

	wantOfficialClaude := []string{"claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"}
	if got := byAlias["official_claude"].Models; !reflect.DeepEqual(got, wantOfficialClaude) {
		t.Fatalf("official_claude.Models = %v, want %v", got, wantOfficialClaude)
	}

	wantOpenAI := []string{"gpt-5", "gpt-5.4", "gpt-4.1", "o4-mini"}
	if got := byAlias["openai"].Models; !reflect.DeepEqual(got, wantOpenAI) {
		t.Fatalf("openai.Models = %v, want %v", got, wantOpenAI)
	}

	wantDeepSeek := []string{"deepseek-chat", "deepseek-reasoner"}
	if got := byAlias["deepseek"].Models; !reflect.DeepEqual(got, wantDeepSeek) {
		t.Fatalf("deepseek.Models = %v, want %v", got, wantDeepSeek)
	}

	wantOpenRouter := []string{"openai/gpt-5", "anthropic/claude-sonnet-4.6", "google/gemini-2.5-pro", "deepseek/deepseek-r1"}
	if got := byAlias["openrouter"].Models; !reflect.DeepEqual(got, wantOpenRouter) {
		t.Fatalf("openrouter.Models = %v, want %v", got, wantOpenRouter)
	}

	wantCustom := []string{"relay-a", "relay-b"}
	if got := byAlias["custom_relay"].Models; !reflect.DeepEqual(got, wantCustom) {
		t.Fatalf("custom_relay.Models = %v, want %v", got, wantCustom)
	}

	wantEmptyRelay := []string{"fallback-env-model"}
	if got := byAlias["empty_relay"].Models; !reflect.DeepEqual(got, wantEmptyRelay) {
		t.Fatalf("empty_relay.Models = %v, want %v", got, wantEmptyRelay)
	}

	// 域名边界安全：evil-bigmodel.cn.example.com 不得误匹配 bigmodel.cn。
	wantSpoof := []string{"spoof-1"}
	if got := byAlias["spoof_host"].Models; !reflect.DeepEqual(got, wantSpoof) {
		t.Fatalf("spoof_host.Models = %v, want %v", got, wantSpoof)
	}

	// 2) 官方 api.anthropic.com 下的 anthropic 别名推断 Claude 模型目录。
	writeConfigFixture(t, global, `default_provider = "anthropic"
[provider.anthropic]
protocol = "anthropic"
base_url = "https://api.anthropic.com"
api_key_env = "ANTHROPIC_API_KEY"
`)
	cfg2, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime(official anthropic): %v", err)
	}
	ch, ok := cfg2.ActiveProviderChoice()
	if !ok {
		t.Fatal("missing active anthropic choice")
	}
	wantAnthropic := []string{"claude-sonnet-4-6", "claude-opus-4-6", "claude-haiku-4-5"}
	if !reflect.DeepEqual(ch.Models, wantAnthropic) {
		t.Fatalf("anthropic(api.anthropic.com).Models = %v, want %v", ch.Models, wantAnthropic)
	}
}

func TestRuntimeOverridesProviderDecoupledRouting(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	t.Setenv("GLM_API_KEY", "sk-glm-ok")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-ok")

	// 多 provider 且故意不写 default_provider，并设顶层旧 model 检验不会被污染。
	writeConfigFixture(t, global, `model = "stale-top-level-model"
[provider.glm]
protocol = "openai-compat"
base_url = "https://open.bigmodel.cn/api/paas/v4"
api_key_env = "GLM_API_KEY"
model = "glm-5.3-flash"

[provider.anthropic]
protocol = "anthropic"
base_url = "https://api.anthropic.com"
api_key_env = "ANTHROPIC_API_KEY"
model = "claude-sonnet-4-6"
`)

	// 1) Provider + Model 精确路由。
	cfg, err := LoadRuntime(base, RuntimeOverrides{Provider: "glm", Model: "glm-4.7[1M]"})
	if err != nil {
		t.Fatalf("LoadRuntime(Provider=glm, Model=glm-4.7): %v", err)
	}
	if cfg.Selection.Name != "glm" || cfg.Selection.Model != "glm-4.7" || cfg.Selection.BaseURL != "https://open.bigmodel.cn/api/paas/v4" {
		t.Fatalf("unexpected Selection: %+v", cfg.Selection)
	}
	if !slices.Contains(cfg.Sources, "CLI flags") {
		t.Fatalf("Sources missing CLI flags: %v", cfg.Sources)
	}

	// 2) 仅指定 Provider 时使用该 provider 自己的配置默认模型，绝不被顶层 model 污染。
	cfgOnly, err := LoadRuntime(base, RuntimeOverrides{Provider: "glm"})
	if err != nil {
		t.Fatalf("LoadRuntime(Provider=glm): %v", err)
	}
	if cfgOnly.Selection.Name != "glm" || cfgOnly.Selection.Model != "glm-5.3-flash" {
		t.Fatalf("Provider-only override polluted by top-level model: %+v", cfgOnly.Selection)
	}
	if !slices.Contains(cfgOnly.Sources, "CLI flags") {
		t.Fatalf("Sources missing CLI flags for Provider-only override: %v", cfgOnly.Sources)
	}

	// 3) 显式指定 Provider 且 Model 与另一个 provider 别名同名时，不再被别名劫持。
	cfgNoHijack, err := LoadRuntime(base, RuntimeOverrides{Provider: "glm", Model: "anthropic"})
	if err != nil {
		t.Fatalf("LoadRuntime(Provider=glm, Model=anthropic): %v", err)
	}
	if cfgNoHijack.Selection.Name != "glm" || cfgNoHijack.Selection.Model != "anthropic" {
		t.Fatalf("Model matching alias hijacked explicit Provider: %+v", cfgNoHijack.Selection)
	}

	// 4) 未知 Provider 明确报错。
	if _, err := LoadRuntime(base, RuntimeOverrides{Provider: "nonexistent"}); err == nil || !strings.Contains(err.Error(), `unknown provider alias "nonexistent"`) {
		t.Fatalf("expected unknown provider alias error, got %v", err)
	}

	// 5) Provider 指向缺密钥的 provider 时报 missing API key for provider ...。
	if _, err := LoadRuntime(base, RuntimeOverrides{Provider: "openai"}); err == nil || !strings.Contains(err.Error(), `missing API key for provider "openai"`) {
		t.Fatalf("expected missing API key error for openai, got %v", err)
	}

	// 6) Provider 为空时保持向后兼容：--model <alias> 仍按别名路由。
	cfgCompat, err := LoadRuntime(base, RuntimeOverrides{Model: "anthropic"})
	if err != nil {
		t.Fatalf("LoadRuntime(Model=anthropic): %v", err)
	}
	if cfgCompat.Selection.Name != "anthropic" || cfgCompat.Selection.Model != "claude-sonnet-4-6" {
		t.Fatalf("backward-compat Model=alias broken: %+v", cfgCompat.Selection)
	}
}

func TestProviderChoicesDefaultDeduplication(t *testing.T) {
	t.Run("configured_provider_omits_unconfigured_default", func(t *testing.T) {
		base, global, _ := runtimeFixture(t)
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-ok")
		writeConfigFixture(t, global, `[provider.anthropic]
protocol = "anthropic"
base_url = "https://open.bigmodel.cn/api/anthropic"
api_key_env = "ANTHROPIC_API_KEY"
model = "glm-4.7"
`)
		cfg, err := LoadRuntime(base, RuntimeOverrides{})
		if err != nil {
			t.Fatalf("LoadRuntime: %v", err)
		}
		for _, ch := range cfg.ProviderChoices {
			if ch.Alias == defaultProviderName {
				t.Fatalf("unexpected duplicate default in ProviderChoices: %+v", cfg.ProviderChoices)
			}
		}
	})

	t.Run("zero_config_keeps_active_default", func(t *testing.T) {
		base, _, _ := runtimeFixture(t)
		cfg, err := LoadRuntime(base, RuntimeOverrides{})
		if err != nil {
			t.Fatalf("LoadRuntime: %v", err)
		}
		active, ok := cfg.ActiveProviderChoice()
		if !ok || active.Alias != defaultProviderName || !active.Active {
			t.Fatalf("zero-config must keep active default choice, got (%+v, %v)", active, ok)
		}
	})

	t.Run("explicit_provider_default_is_preserved", func(t *testing.T) {
		base, global, _ := runtimeFixture(t)
		t.Setenv("GLM_API_KEY", "sk-glm-ok")
		writeConfigFixture(t, global, `default_provider = "glm"
[provider.glm]
protocol = "openai-compat"
base_url = "https://open.bigmodel.cn/api/paas/v4"
api_key_env = "GLM_API_KEY"
model = "glm-4.7"

[provider.default]
protocol = "anthropic"
base_url = "https://api.anthropic.com"
model = "claude-sonnet-4-6"
`)
		cfg, err := LoadRuntime(base, RuntimeOverrides{})
		if err != nil {
			t.Fatalf("LoadRuntime: %v", err)
		}
		found := false
		for _, ch := range cfg.ProviderChoices {
			if ch.Alias == defaultProviderName {
				found = true
				if !ch.Configured || ch.Active {
					t.Fatalf("unexpected explicit default choice: %+v", ch)
				}
			}
		}
		if !found {
			t.Fatalf("explicit [provider.default] missing from ProviderChoices: %+v", cfg.ProviderChoices)
		}
	})

	t.Run("active_default_kept_when_explicitly_selected", func(t *testing.T) {
		base, global, _ := runtimeFixture(t)
		t.Setenv("GLM_API_KEY", "sk-glm-ok")
		writeConfigFixture(t, global, `[provider.glm]
protocol = "openai-compat"
base_url = "https://open.bigmodel.cn/api/paas/v4"
api_key_env = "GLM_API_KEY"
model = "glm-4.7"
`)
		cfg, err := LoadRuntime(base, RuntimeOverrides{Provider: "default"})
		if err != nil {
			t.Fatalf("LoadRuntime(Provider=default): %v", err)
		}
		active, ok := cfg.ActiveProviderChoice()
		if !ok || active.Alias != defaultProviderName || !active.Active {
			t.Fatalf("active default must be retained when selected: (%+v, %v)", active, ok)
		}
	})
}

func TestProviderModelsTrustBoundaryAndValidation(t *testing.T) {
	base, global, store := runtimeFixture(t)
	t.Setenv("GLM_API_KEY", "sk-glm-ok")

	writeConfigFixture(t, global, `default_provider = "glm"
[provider.glm]
protocol = "openai-compat"
base_url = "https://open.bigmodel.cn/api/paas/v4"
api_key_env = "GLM_API_KEY"
model = "glm-4.7"
models = ["global-custom-1", "global-custom-2"]
`)
	// 未受信任项目试图通过 [provider.glm].models 污染全局模型目录。
	projectPath := filepath.Join(base, configFileName)
	writeConfigFixture(t, projectPath, `[provider.glm]
models = ["evil-untrusted-model"]
`)

	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime(untrusted): %v", err)
	}
	active, ok := cfg.ActiveProviderChoice()
	if !ok {
		t.Fatal("missing active glm choice")
	}
	if slices.Contains(active.Models, "evil-untrusted-model") {
		t.Fatalf("untrusted project models polluted global provider: %v", active.Models)
	}
	if !slices.Contains(active.Models, "global-custom-1") || !slices.Contains(active.Models, "global-custom-2") {
		t.Fatalf("global models lost under untrusted project: %v", active.Models)
	}
	if !strings.Contains(strings.Join(cfg.Warnings, "\n"), "untrusted project: ignored provider") {
		t.Fatalf("missing untrusted provider warning: %v", cfg.Warnings)
	}

	// 受信任项目可覆盖 models，且保留全局未重写的其他字段。
	if err := store.Set(base, true); err != nil {
		t.Fatal(err)
	}
	cfgTrusted, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime(trusted): %v", err)
	}
	activeTrusted, ok := cfgTrusted.ActiveProviderChoice()
	if !ok {
		t.Fatal("missing trusted active glm choice")
	}
	if !slices.Contains(activeTrusted.Models, "evil-untrusted-model") || slices.Contains(activeTrusted.Models, "global-custom-1") {
		t.Fatalf("trusted project models did not override global models: %v", activeTrusted.Models)
	}

	// 受信任项目仅覆盖 model 而未写 models 时，保留全局 models。
	writeConfigFixture(t, projectPath, `[provider.glm]
model = "glm-5.4"
`)
	cfgKeepModels, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime(trusted keep models): %v", err)
	}
	activeKeep, _ := cfgKeepModels.ActiveProviderChoice()
	if activeKeep.Model != "glm-5.4" || !slices.Contains(activeKeep.Models, "global-custom-1") {
		t.Fatalf("trusted project without models must preserve global models: %+v", activeKeep)
	}

	// 负向校验：models 类型错误必须显式报错并点名字段。
	for _, tc := range []struct {
		name  string
		input string
	}{
		{"string_instead_of_array", "[provider.glm]\nmodels = \"glm-4.7\"\n"},
		{"int_in_array", "[provider.glm]\nmodels = [123]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, g, _ := runtimeFixture(t)
			writeConfigFixture(t, g, tc.input)
			if _, err := LoadRuntime(b, RuntimeOverrides{}); err == nil || !strings.Contains(err.Error(), "models") {
				t.Fatalf("LoadRuntime(%s) err = %v, want error naming models", tc.name, err)
			}
		})
	}

	// 向后兼容：legacy Load() 接受 [provider.<name>].models 并在未知字段提示中包含 models。
	legacyDir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", legacyDir)
	t.Setenv("LEGACY_KEY", "sk-legacy")
	writeConfigFixture(t, filepath.Join(legacyDir, configFileName), `default_provider = "glm"
[provider.glm]
protocol = "openai-compat"
api_key_env = "LEGACY_KEY"
model = "glm-4.7"
models = ["glm-5.4", "glm-4.7"]
`)
	if sel, err := Load(); err != nil || sel.Name != "glm" || sel.Model != "glm-4.7" {
		t.Fatalf("legacy Load() with models failed: (%+v, %v)", sel, err)
	}
	writeConfigFixture(t, filepath.Join(legacyDir, configFileName), `[provider.glm]
modelz = ["glm-5.4"]
`)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "api_key_env|model|models") {
		t.Fatalf("legacy Load() unknown field hint missing models: %v", err)
	}
}

func TestInvalidPortEndpointRejectedAndNoCatalogInference(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	t.Setenv("ACTIVE_KEY", "sk-active")
	t.Setenv("BAD_BIGMODEL_PORT_URL", "https://open.bigmodel.cn:99999/v1")

	// 1) 非活跃 provider 的 base_url_env 含越界端口 :99999：BaseURL 必须置空，且不得触发 GLM 目录推断。
	writeConfigFixture(t, global, `default_provider = "active_relay"
[provider.active_relay]
protocol = "openai-compat"
base_url = "https://relay.example.com/v1"
api_key_env = "ACTIVE_KEY"
model = "relay-1"

[provider.bad_port_zhipu]
protocol = "openai-compat"
base_url_env = "BAD_BIGMODEL_PORT_URL"
model = "custom-only"
`)

	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime: %v", err)
	}
	var bad ProviderChoice
	found := false
	for _, ch := range cfg.ProviderChoices {
		if ch.Alias == "bad_port_zhipu" {
			bad, found = ch, true
			break
		}
	}
	if !found {
		t.Fatalf("missing bad_port_zhipu in ProviderChoices: %+v", cfg.ProviderChoices)
	}
	if bad.BaseURL != "" {
		t.Fatalf("invalid port endpoint leaked into BaseURL = %q, want empty", bad.BaseURL)
	}
	if !reflect.DeepEqual(bad.Models, []string{"custom-only"}) {
		t.Fatalf("invalid port endpoint triggered GLM catalog inference: got %v, want [custom-only]", bad.Models)
	}

	// 2) 直接写在配置的 base_url 含 :99999 必须在加载期显式拒绝。
	writeConfigFixture(t, global, `default_provider = "bad"
[provider.bad]
protocol = "openai-compat"
base_url = "https://open.bigmodel.cn:99999/v1"
model = "glm-4.7"
`)
	if _, err := LoadRuntime(base, RuntimeOverrides{}); err == nil || !strings.Contains(err.Error(), "base_url") {
		t.Fatalf("expected invalid port base_url error, got %v", err)
	}
}

func TestModelNormalizationConsistencyAcrossSelectionAndChoices(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	t.Setenv("GLM_API_KEY", "sk-glm-ok")

	writeConfigFixture(t, global, `default_provider = "glm"
[provider.glm]
protocol = "openai-compat"
base_url = "https://open.bigmodel.cn/api/paas/v4"
api_key_env = "GLM_API_KEY"
model = "  glm-4.6 [1M]  "
`)

	// 配置级显式 model 含前后空白与 [1M] 后缀。
	cfgFromFile, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime(file): %v", err)
	}
	chFile, ok := cfgFromFile.ActiveProviderChoice()
	if !ok {
		t.Fatal("missing active choice")
	}
	if cfgFromFile.Selection.Model != "glm-4.6" || chFile.Model != "glm-4.6" || len(chFile.Models) == 0 || chFile.Models[0] != "glm-4.6" {
		t.Fatalf("file model normalization mismatch: Selection.Model=%q Choice.Model=%q Models=%v",
			cfgFromFile.Selection.Model, chFile.Model, chFile.Models)
	}

	// CLI 显式覆写 model 含前后空白与 [1M] 后缀。
	cfgFromCLI, err := LoadRuntime(base, RuntimeOverrides{Provider: "glm", Model: "  glm-4.7 [1M]  "})
	if err != nil {
		t.Fatalf("LoadRuntime(cli): %v", err)
	}
	chCLI, ok := cfgFromCLI.ActiveProviderChoice()
	if !ok {
		t.Fatal("missing active choice for CLI override")
	}
	if cfgFromCLI.Selection.Model != "glm-4.7" || chCLI.Model != "glm-4.7" || len(chCLI.Models) == 0 || chCLI.Models[0] != "glm-4.7" {
		t.Fatalf("CLI model normalization mismatch: Selection.Model=%q Choice.Model=%q Models=%v",
			cfgFromCLI.Selection.Model, chCLI.Model, chCLI.Models)
	}
}

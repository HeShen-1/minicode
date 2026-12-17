package main

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/ui"
)

func TestUIHostEffortModelProviderSplitAndSessions(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))
	t.Setenv("MINICODE_CONFIG", filepath.Join(home, "config.toml"))
	t.Setenv("MINI_AGENT_DIR", base)
	t.Setenv("MOCK_API_KEY", "super-secret-value-never-leak")
	t.Setenv("READY_OTHER_KEY", "other-secret-never-leak")
	t.Setenv("MISSING_PROVIDER_KEY", "")

	cfgPath := filepath.Join(home, "config.toml")
	writeUIHostFile(t, cfgPath, strings.Join([]string{
		`default_provider = "start"`,
		`effort = "medium"`,
		`[provider.start]`,
		`protocol = "openai-compat"`,
		`base_url = "https://example.invalid/v1"`,
		`api_key_env = "MOCK_API_KEY"`,
		`model = "mock-start"`,
		`models = ["mock-start", "mock-start-fast"]`,
		`[provider.ready_other]`,
		`protocol = "anthropic"`,
		`base_url = "https://ready.invalid"`,
		`api_key_env = "READY_OTHER_KEY"`,
		`model = "mock-ready-other"`,
		`models = ["mock-ready-other", "mock-ready-pro"]`,
		`[provider.locked]`,
		`protocol = "anthropic"`,
		`base_url = "https://locked.invalid"`,
		`api_key_env = "MISSING_PROVIDER_KEY"`,
		`model = "mock-locked"`,
	}, "\n")+"\n")

	engine, _, opts, err := buildUIHost(uiHostCommand(t, io.Discard, []string{"--lang=zh"}), nil)
	if err != nil {
		t.Fatalf("buildUIHost: %v", err)
	}
	defer engine.Close()

	// 1) 初始 effort 与 providerName 注入，/effort 宿主回调校验。
	if opts.ProviderName != "start" || opts.Effort != "medium" || engine.Effort() != "medium" {
		t.Fatalf("initial opts = (provider=%q effort=%q engine=%q), want (start, medium, medium)", opts.ProviderName, opts.Effort, engine.Effort())
	}
	lvl, _, err := opts.Hooks.OnEffort(context.Background(), "HIGH")
	if err != nil || lvl != "high" || engine.Effort() != "high" {
		t.Fatalf("OnEffort(HIGH) = (%q, %v), engine=%q", lvl, err, engine.Effort())
	}
	if _, _, err := opts.Hooks.OnEffort(context.Background(), "bogus"); err == nil {
		t.Fatal("OnEffort(bogus) must fail")
	}
	if engine.Effort() != "high" {
		t.Fatalf("invalid OnEffort mutated engine effort to %q", engine.Effort())
	}

	// 2) ListModels 仅返回当前活跃供应商（start）的模型 + 末尾切换供应商动作项，绝不混入其他供应商或多余 default。
	models, err := opts.Hooks.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 3 {
		t.Fatalf("expected 2 start models + switch_provider action, got %d: %+v", len(models), models)
	}
	if !models[0].Active || models[0].Value != "mock-start" || models[1].Value != "mock-start-fast" {
		t.Fatalf("unexpected start models: %+v", models)
	}
	if last := models[len(models)-1]; last.Action != ui.OptionActionSwitchProvider {
		t.Fatalf("last /model item must be switch_provider action: %+v", last)
	}
	for _, it := range models {
		joined := it.Value + " " + it.Label + " " + it.Description
		for _, forbidden := range []string{"super-secret-value-never-leak", "other-secret-never-leak", "mock-ready-other", "mock-locked", "deepseek"} {
			if strings.Contains(joined, forbidden) {
				t.Fatalf("ListModels leaked or mixed %q in %+v", forbidden, it)
			}
		}
	}

	// 3) ListProviders 列出所有供应商（活跃优先 → 已配置 → 内置 preset），标明密钥就绪与缺失环境变量，无多余 default。
	providers, err := opts.Hooks.ListProviders(context.Background())
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	if len(providers) < 3 || !providers[0].Active || providers[0].Value != "start" || !strings.Contains(providers[0].Description, "密钥就绪") {
		t.Fatalf("first provider choice should be active start with 密钥就绪: %+v", providers)
	}
	foundLocked := false
	for _, p := range providers {
		joined := p.Value + " " + p.Label + " " + p.Description
		if strings.Contains(joined, "super-secret-value-never-leak") || strings.Contains(joined, "other-secret-never-leak") {
			t.Fatalf("ListProviders leaked secret key value in %+v", p)
		}
		if p.Value == "default" {
			t.Fatalf("ListProviders must omit duplicate built-in default when providers configured: %+v", providers)
		}
		if p.Value == "locked" {
			foundLocked = true
			if !p.Disabled || !strings.Contains(p.Description, "[缺失 MISSING_PROVIDER_KEY]") {
				t.Fatalf("locked provider missing disabled/[缺失 ENV] metadata: %+v", p)
			}
		}
	}
	if !foundLocked {
		t.Fatalf("ListProviders missing configured provider 'locked': %+v", providers)
	}

	// 4) /provider 拦截缺失 API Key 的供应商，保持原供应商与模型不变；给出环境变量与 setup 指引。
	if _, _, _, err := opts.Hooks.OnProvider(context.Background(), "locked"); err == nil {
		t.Fatal("OnProvider(locked) must reject missing API key")
	} else if !strings.Contains(err.Error(), "MISSING_PROVIDER_KEY") || !strings.Contains(err.Error(), "minicode setup") {
		t.Fatalf("OnProvider(locked) error missing env/setup guidance: %q", err.Error())
	}
	if engine.Config().Selection.Name != "start" || engine.ModelName() != "mock-start" {
		t.Fatalf("rejected OnProvider mutated engine state: (%q, %q)", engine.Config().Selection.Name, engine.ModelName())
	}

	// 5) /provider 切换到有密钥的 ready_other：同步更新供应商、默认模型与 /model 列表；
	// 随后 /model <custom> 留在 ready_other 上而不跳回 default_provider (start)！
	newProv, newModel, _, err := opts.Hooks.OnProvider(context.Background(), "ready_other")
	if err != nil || newProv != "ready_other" || newModel != "mock-ready-other" || engine.ModelName() != "mock-ready-other" {
		t.Fatalf("OnProvider(ready_other) = (%q, %q, %v), engine=%q", newProv, newModel, err, engine.ModelName())
	}
	afterProvModels, err := opts.Hooks.ListModels(context.Background())
	if err != nil || len(afterProvModels) != 3 || afterProvModels[0].Value != "mock-ready-other" || afterProvModels[1].Value != "mock-ready-pro" {
		t.Fatalf("ListModels after provider switch = %+v, err=%v", afterProvModels, err)
	}
	if gotM, _, err := opts.Hooks.OnModel(context.Background(), "custom-on-ready"); err != nil || gotM != "custom-on-ready" {
		t.Fatalf("OnModel(custom-on-ready) = (%q, %v)", gotM, err)
	}
	if sel := engine.Config().Selection; sel.Name != "ready_other" || sel.Model != "custom-on-ready" {
		t.Fatalf("/model <custom> jumped away from active provider: got %+v, want ready_other/custom-on-ready", sel)
	}

	// 6) listSessions：写一条历史会话并验证返回 ID、轮数与净化摘要；禁用落盘时返回明确错误。
	rec := sessions.New(sessions.Dir())
	rec.Open(sessions.Meta{Cwd: base, Model: "mock-start"}, "inspect bug")
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "inspect \x1b[31mbug\x1b[0m"}}})
	rec.Close()

	sessItems, err := opts.Hooks.ListSessions(context.Background())
	if err != nil || len(sessItems) != 1 {
		t.Fatalf("ListSessions = (%+v, %v), want 1 item", sessItems, err)
	}
	if strings.Contains(sessItems[0].Description, "\x1b") || !strings.Contains(sessItems[0].Description, "inspect bug") {
		t.Fatalf("session description not sanitized or missing summary: %+v", sessItems[0])
	}

	noSessHost := uiHost{engine: runner.New(config.RuntimeConfig{Base: base}, nil, sessions.New("")), base: base}
	if _, err := noSessHost.listSessions(context.Background()); err == nil {
		t.Fatal("listSessions with recording disabled must return error")
	}

	// 7) OnUndo 已注入宿主，新会话空栈返回中文空提示。
	if opts.Hooks.OnUndo == nil {
		t.Fatal("buildUIHost must wire Hooks.OnUndo")
	}
	if out, err := opts.Hooks.OnUndo(context.Background()); err != nil || !strings.Contains(out, "没有可回滚") {
		t.Fatalf("Hooks.OnUndo() on fresh session = (%q, %v)", out, err)
	}
}

func TestUIHostConfigReloadDoesNotLeakRawTOMLSecret(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))
	t.Setenv("MINICODE_CONFIG", filepath.Join(home, "config.toml"))
	t.Setenv("MINI_AGENT_DIR", base)
	t.Setenv("MOCK_API_KEY", "dummy-valid-token")

	cfgPath := filepath.Join(home, "config.toml")
	writeUIHostFile(t, cfgPath, strings.Join([]string{
		`default_provider = "start"`,
		`[provider.start]`,
		`protocol = "openai-compat"`,
		`base_url = "https://example.invalid/v1"`,
		`api_key_env = "MOCK_API_KEY"`,
		`model = "mock-start"`,
	}, "\n")+"\n")

	engine, _, opts, err := buildUIHost(uiHostCommand(t, io.Discard, nil), nil)
	if err != nil {
		t.Fatalf("buildUIHost: %v", err)
	}
	defer engine.Close()

	cases := []struct {
		name     string
		body     string
		secret   string
		wantHint string
	}{
		{
			name:     "unquoted_toml_secret",
			secret:   "fakeplaintextsecretvalue999",
			wantHint: "line 4",
			body: strings.Join([]string{
				`default_provider = "start"`,
				`[provider.start]`,
				`protocol = "openai-compat"`,
				`api_key = fakeplaintextsecretvalue999`,
			}, "\n") + "\n",
		},
		{
			name:     "invalid_effort_value",
			secret:   "fakeSecretEffort998",
			wantHint: "invalid configuration value",
			body: strings.Join([]string{
				`default_provider = "start"`,
				`effort = "fakeSecretEffort998"`,
				`[provider.start]`,
				`protocol = "openai-compat"`,
				`base_url = "https://example.invalid/v1"`,
				`api_key_env = "MOCK_API_KEY"`,
				`model = "mock-start"`,
			}, "\n") + "\n",
		},
		{
			name:     "invalid_mcp_allow_value",
			secret:   "fakeSecretMcp998",
			wantHint: "invalid configuration value",
			body: strings.Join([]string{
				`default_provider = "start"`,
				`[provider.start]`,
				`protocol = "openai-compat"`,
				`base_url = "https://example.invalid/v1"`,
				`api_key_env = "MOCK_API_KEY"`,
				`model = "mock-start"`,
				`[mcp]`,
				`allow = [["fakeSecretMcp998"]]`,
			}, "\n") + "\n",
		},
		{
			name:     "effort_spoofing_allowlist_substring",
			secret:   "secret123",
			wantHint: "invalid configuration value",
			body: strings.Join([]string{
				`default_provider = "start"`,
				`effort = "default_provider is required secret123"`,
				`[provider.start]`,
				`protocol = "openai-compat"`,
				`base_url = "https://example.invalid/v1"`,
				`api_key_env = "MOCK_API_KEY"`,
				`model = "mock-start"`,
			}, "\n") + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeUIHostFile(t, cfgPath, tc.body)
			for _, fn := range []struct {
				name string
				call func() error
			}{
				{"ListModels", func() error { _, err := opts.Hooks.ListModels(context.Background()); return err }},
				{"ListProviders", func() error { _, err := opts.Hooks.ListProviders(context.Background()); return err }},
				{"OnModel", func() error { _, _, err := opts.Hooks.OnModel(context.Background(), "mock-start"); return err }},
				{"OnProvider", func() error { _, _, _, err := opts.Hooks.OnProvider(context.Background(), "start"); return err }},
			} {
				err := fn.call()
				if err == nil {
					t.Fatalf("%s must fail", fn.name)
				}
				msg := err.Error()
				if strings.Contains(msg, tc.secret) {
					t.Fatalf("%s leaked raw config value %q: %q", fn.name, tc.secret, msg)
				}
				if !strings.Contains(msg, tc.wantHint) {
					t.Fatalf("%s error missing %q: %q", fn.name, tc.wantHint, msg)
				}
			}
		})
	}

	// 缺失密钥且 model = "secretModel123" 时：保留缺失环境变量名与 setup 指引，绝不回显原始 model 值。
	t.Setenv("MISSING_SECRET_MODEL_KEY", "")
	writeUIHostFile(t, cfgPath, strings.Join([]string{
		`default_provider = "start"`,
		`[provider.start]`,
		`protocol = "openai-compat"`,
		`base_url = "https://example.invalid/v1"`,
		`api_key_env = "MISSING_SECRET_MODEL_KEY"`,
		`model = "secretModel123"`,
	}, "\n")+"\n")
	for _, fn := range []struct {
		name string
		call func() error
	}{
		{"ListModels", func() error { _, err := opts.Hooks.ListModels(context.Background()); return err }},
		{"ListProviders", func() error { _, err := opts.Hooks.ListProviders(context.Background()); return err }},
		{"OnModel", func() error { _, _, err := opts.Hooks.OnModel(context.Background(), "mock-start"); return err }},
		{"OnProvider", func() error { _, _, _, err := opts.Hooks.OnProvider(context.Background(), "start"); return err }},
	} {
		err := fn.call()
		if err == nil {
			t.Fatalf("%s must fail when API key env is missing", fn.name)
		}
		msg := err.Error()
		if strings.Contains(msg, "secretModel123") {
			t.Fatalf("%s leaked raw model value in missing-key error: %q", fn.name, msg)
		}
		if !strings.Contains(msg, "MISSING_SECRET_MODEL_KEY") || !strings.Contains(msg, `missing API key for provider "start"`) {
			t.Fatalf("%s missing env var hint in missing-key error: %q", fn.name, msg)
		}
	}
}

// TestUIHostCustomAnthropicMissingCredsRedacted 回归 P0-2：
// 自定义 protocol="anthropic" 且未配置 api_key_env、环境无 ANTHROPIC_API_KEY/ANTHROPIC_AUTH_TOKEN 时：
// 1) ListProviders 标明缺失密钥（[缺失 ANTHROPIC_API_KEY]）且 Disabled=true，绝不误标密钥就绪；
// 2) OnProvider 拒绝切换，返回环境变量与 setup 指引，且绝不回显原始 model 值 secretAnthropicModel。
func TestUIHostCustomAnthropicMissingCredsRedacted(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))
	t.Setenv("MINICODE_CONFIG", filepath.Join(home, "config.toml"))
	t.Setenv("MINI_AGENT_DIR", base)
	t.Setenv("MOCK_API_KEY", "dummy-valid-token")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")

	writeUIHostFile(t, filepath.Join(home, "config.toml"), strings.Join([]string{
		`default_provider = "start"`,
		`[provider.start]`,
		`protocol = "openai-compat"`,
		`base_url = "https://example.invalid/v1"`,
		`api_key_env = "MOCK_API_KEY"`,
		`model = "mock-start"`,
		`[provider.my_anth]`,
		`protocol = "anthropic"`,
		`base_url = "https://anth-proxy.invalid"`,
		`model = "secretAnthropicModel"`,
	}, "\n")+"\n")

	engine, _, opts, err := buildUIHost(uiHostCommand(t, io.Discard, []string{"--lang=zh"}), nil)
	if err != nil {
		t.Fatalf("buildUIHost: %v", err)
	}
	defer engine.Close()

	providers, err := opts.Hooks.ListProviders(context.Background())
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	found := false
	for _, p := range providers {
		if p.Value == "my_anth" {
			found = true
			if !p.Disabled || strings.Contains(p.Description, "密钥就绪") || !strings.Contains(p.Description, "[缺失 ANTHROPIC_API_KEY]") {
				t.Fatalf("my_anth provider item should show missing ANTHROPIC_API_KEY and Disabled=true: %+v", p)
			}
		}
	}
	if !found {
		t.Fatalf("my_anth missing from ListProviders: %+v", providers)
	}

	if _, _, _, err := opts.Hooks.OnProvider(context.Background(), "my_anth"); err == nil {
		t.Fatal("OnProvider(my_anth) must reject missing Anthropic credentials")
	} else {
		msg := err.Error()
		if strings.Contains(msg, "secretAnthropicModel") {
			t.Fatalf("OnProvider(my_anth) leaked raw model value: %q", msg)
		}
		if !strings.Contains(msg, "ANTHROPIC_API_KEY") || !strings.Contains(msg, "ANTHROPIC_AUTH_TOKEN") || !strings.Contains(msg, "minicode setup") {
			t.Fatalf("OnProvider(my_anth) missing credential/setup hint: %q", msg)
		}
	}
	if engine.Config().Selection.Name != "start" || engine.ModelName() != "mock-start" {
		t.Fatalf("rejected OnProvider mutated engine state: (%q, %q)", engine.Config().Selection.Name, engine.ModelName())
	}
}

func TestUIHostCLICustomModelFlagPreservedInListModels(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))
	t.Setenv("MINICODE_CONFIG", filepath.Join(home, "config.toml"))
	t.Setenv("MINI_AGENT_DIR", base)
	t.Setenv("MOCK_API_KEY", "dummy-valid-token")

	writeUIHostFile(t, filepath.Join(home, "config.toml"), strings.Join([]string{
		`default_provider = "start"`,
		`[provider.start]`,
		`protocol = "openai-compat"`,
		`base_url = "https://example.invalid/v1"`,
		`api_key_env = "MOCK_API_KEY"`,
		`model = "mock-start"`,
		`[provider.other]`,
		`protocol = "openai-compat"`,
		`base_url = "https://other.invalid/v1"`,
		`api_key_env = "MOCK_API_KEY"`,
		`model = "mock-other"`,
	}, "\n")+"\n")

	engine, _, opts, err := buildUIHost(uiHostCommand(t, io.Discard, []string{"--model", "fixture-custom"}), nil)
	if err != nil {
		t.Fatalf("buildUIHost(--model fixture-custom): %v", err)
	}
	defer engine.Close()

	items, err := opts.Hooks.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(items) != 3 || !items[0].Active || items[0].Value != "fixture-custom" {
		t.Fatalf("first item must be active custom model fixture-custom, got %+v", items)
	}
	if items[1].Value != "mock-start" || items[1].Active {
		t.Fatalf("second item must be inactive configured default mock-start: %+v", items)
	}
	if items[2].Action != ui.OptionActionSwitchProvider {
		t.Fatalf("last item must be switch_provider action: %+v", items)
	}

	// 确认首位自定义项保持 fixture-custom；确认 mock-start 切回默认模型且不换供应商。
	if got, _, err := opts.Hooks.OnModel(context.Background(), items[0].Value); err != nil || got != "fixture-custom" || engine.ModelName() != "fixture-custom" {
		t.Fatalf("confirming custom item = (%q, %v) engine=%q, want fixture-custom", got, err, engine.ModelName())
	}
	if got, _, err := opts.Hooks.OnModel(context.Background(), "mock-start"); err != nil || got != "mock-start" || engine.ModelName() != "mock-start" {
		t.Fatalf("switching to mock-start = (%q, %v) engine=%q, want mock-start", got, err, engine.ModelName())
	}
}

func TestFormatExitSummary(t *testing.T) {
	if got := formatExitSummary("", llm.Usage{Input: 10, Output: 5}, i18n.LangEN); got != "" {
		t.Fatalf("empty sessionID must produce empty exit summary, got %q", got)
	}
	if got := formatExitSummary("   ", llm.Usage{}, i18n.LangZH); got != "" {
		t.Fatalf("whitespace sessionID must produce empty exit summary, got %q", got)
	}

	enNoUsage := formatExitSummary("20261216-180000_fix", llm.Usage{}, i18n.LangEN)
	if !strings.Contains(enNoUsage, "Resume this session with:") || !strings.Contains(enNoUsage, "minicode --resume 20261216-180000_fix\n") {
		t.Fatalf("unexpected EN exit summary: %q", enNoUsage)
	}

	metaOut := formatExitSummary("fixture-$USER", llm.Usage{Input: 1200, Output: 340}, i18n.LangZH)
	if !strings.Contains(metaOut, "可用以下命令续聊本次会话") || !strings.Contains(metaOut, "1200/340 tok") || !strings.Contains(metaOut, "minicode --resume 'fixture-$USER'\n") {
		t.Fatalf("shell metachar ID not safely single-quoted: %q", metaOut)
	}
	if lines := strings.Split(strings.TrimSpace(metaOut), "\n"); len(lines) != 2 {
		t.Fatalf("exit summary should be compact 2 lines, got %d: %q", len(lines), metaOut)
	}

	quoteOut := formatExitSummary("it's-$HOME", llm.Usage{}, i18n.LangEN)
	if !strings.Contains(quoteOut, `minicode --resume 'it'\''s-$HOME'`) {
		t.Fatalf("single-quote ID not safely escaped: %q", quoteOut)
	}

	for _, bad := range []string{
		"20261216-180000\x1b[31mred",
		"20261216\x1b]0;title\x07_id",
		"line1\nline2",
		"line1\rline2",
		"tab\tid",
	} {
		if got := formatExitSummary(bad, llm.Usage{Input: 10, Output: 2}, i18n.LangEN); got != "" {
			t.Fatalf("control-char sessionID %q must not emit forged resume command, got %q", bad, got)
		}
	}
}

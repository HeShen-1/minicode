package main

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

func TestUIHostEffortListModelsListSessionsAndLangSync(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))
	t.Setenv("MINICODE_CONFIG", filepath.Join(home, "config.toml"))
	t.Setenv("MINI_AGENT_DIR", base)
	t.Setenv("MOCK_API_KEY", "super-secret-value-never-leak")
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
		`[provider.other]`,
		`protocol = "anthropic"`,
		`base_url = "https://other.invalid"`,
		`api_key_env = "MISSING_PROVIDER_KEY"`,
		`model = "mock-other"`,
	}, "\n")+"\n")

	engine, host, opts, err := buildUIHost(uiHostCommand(t, io.Discard, nil), nil)
	if err != nil {
		t.Fatalf("buildUIHost: %v", err)
	}
	defer engine.Close()

	// 1) 初始 effort 注入与 /effort 宿主回调校验。
	if opts.Effort != "medium" || engine.Effort() != "medium" {
		t.Fatalf("initial effort = (opts=%q, engine=%q), want medium", opts.Effort, engine.Effort())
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

	// 2) listModels 返回结构化候选，标出当前项与缺失环境变量名，绝不泄漏明文密钥值。
	models, err := opts.Hooks.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) < 2 {
		t.Fatalf("expected >=2 model items, got %+v", models)
	}
	if !models[0].Active || models[0].Value != "start" || !strings.Contains(models[0].Label, "mock-start") {
		t.Fatalf("first model choice should be active start, got %+v", models[0])
	}
	foundOther := false
	for _, it := range models {
		joined := it.Value + " " + it.Label + " " + it.Description
		if strings.Contains(joined, "super-secret-value-never-leak") {
			t.Fatalf("ListModels leaked secret key value in %+v", it)
		}
		if it.Value == "other" {
			foundOther = true
			if !it.Disabled || !strings.Contains(it.Description, "MISSING_PROVIDER_KEY") {
				t.Fatalf("other choice missing disabled/[missing ENV] metadata: %+v", it)
			}
		}
	}
	if !foundOther {
		t.Fatalf("ListModels missing configured provider 'other': %+v", models)
	}

	// 3) 切到自定义模型后，ListModels 必须把自定义模型作为首位 Active 项（Value 为真实模型名），
	// 同时保留原 provider 别名项在下方供用户随时切回默认模型（P1-4）。
	customCfg := engine.Config()
	customCfg.Selection.Name = "start"
	customCfg.Selection.Model = "custom-sonnet-4"
	engine.SetModel(customCfg, nil)
	modelsAfter, err := opts.Hooks.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels after custom SetModel: %v", err)
	}
	if !modelsAfter[0].Active || modelsAfter[0].Value != "custom-sonnet-4" || !strings.Contains(modelsAfter[0].Label, "custom-sonnet-4") {
		t.Fatalf("ListModels first item must keep active custom model value: %+v", modelsAfter[0])
	}
	foundDefaultAlias := false
	for _, it := range modelsAfter[1:] {
		if it.Value == "start" && !it.Active && strings.Contains(it.Label, "mock-start") {
			foundDefaultAlias = true
			break
		}
	}
	if !foundDefaultAlias {
		t.Fatalf("ListModels missing inactive provider alias 'start' to switch back to default: %+v", modelsAfter)
	}
	if newM, _, err := opts.Hooks.OnModel(context.Background(), modelsAfter[0].Value); err != nil || newM != "custom-sonnet-4" || engine.ModelName() != "custom-sonnet-4" {
		t.Fatalf("re-confirming active custom model switched unexpectedly: (%q, %v) engine=%q", newM, err, engine.ModelName())
	}
	if newM, _, err := opts.Hooks.OnModel(context.Background(), "start"); err != nil || newM != "mock-start" || engine.ModelName() != "mock-start" {
		t.Fatalf("selecting provider alias did not restore default model: (%q, %v) engine=%q", newM, err, engine.ModelName())
	}

	// 4) OnLangChange 并发读写无竞态，且 listModels 中文说明同步更新。
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				opts.Hooks.OnLangChange(i18n.LangZH)
			} else {
				opts.Hooks.OnLangChange(i18n.LangEN)
			}
			_ = host.currentLang()
		}(i)
	}
	wg.Wait()
	opts.Hooks.OnLangChange(i18n.LangZH)
	if host.currentLang() != i18n.LangZH {
		t.Fatalf("host.currentLang() = %q, want zh", host.currentLang())
	}
	zhModels, err := opts.Hooks.ListModels(context.Background())
	if err != nil || !strings.Contains(zhModels[0].Description, "密钥就绪") {
		t.Fatalf("zh ListModels description = %+v, err=%v", zhModels[0], err)
	}

	// 5) listSessions：写一条历史会话并验证返回 ID、轮数与净化摘要；禁用落盘时返回明确错误。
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

	// 1) 未加引号的假明文密钥触发 TOML 语法错；
	// 2) effort 非法值校验错；
	// 3) [mcp] allow 非字符串数组元素校验错（P0-1 全路径阻断回显原始配置值）。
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

			if _, err := opts.Hooks.ListModels(context.Background()); err == nil {
				t.Fatal("ListModels must fail")
			} else {
				msg := err.Error()
				if strings.Contains(msg, tc.secret) {
					t.Fatalf("ListModels leaked raw config value %q: %q", tc.secret, msg)
				}
				if !strings.Contains(msg, tc.wantHint) {
					t.Fatalf("ListModels error missing %q: %q", tc.wantHint, msg)
				}
			}

			if _, _, err := opts.Hooks.OnModel(context.Background(), "start"); err == nil {
				t.Fatal("OnModel must fail")
			} else {
				msg := err.Error()
				if strings.Contains(msg, tc.secret) {
					t.Fatalf("OnModel leaked raw config value %q: %q", tc.secret, msg)
				}
				if !strings.Contains(msg, tc.wantHint) {
					t.Fatalf("OnModel error missing %q: %q", tc.wantHint, msg)
				}
			}
		})
	}

	// 缺失密钥且 model = "secretModel123" 时：保留缺失环境变量名提示，但绝不回显原始 model 值。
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
		{"OnModel", func() error { _, _, err := opts.Hooks.OnModel(context.Background(), "start"); return err }},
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

func TestUIHostCLICustomModelFlagPreservedInListModels(t *testing.T) {
	for _, tc := range []struct {
		name               string
		hasDefaultProvider bool
	}{
		{name: "with_default_provider", hasDefaultProvider: true},
		{name: "multi_provider_no_default_provider", hasDefaultProvider: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			base := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))
			t.Setenv("MINICODE_CONFIG", filepath.Join(home, "config.toml"))
			t.Setenv("MINI_AGENT_DIR", base)
			t.Setenv("MOCK_API_KEY", "dummy-valid-token")
			t.Setenv("ANTHROPIC_API_KEY", "dummy-anthropic-token")

			var lines []string
			if tc.hasDefaultProvider {
				lines = append(lines, `default_provider = "start"`)
			}
			lines = append(lines,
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
			)
			writeUIHostFile(t, filepath.Join(home, "config.toml"), strings.Join(lines, "\n")+"\n")

			engine, _, opts, err := buildUIHost(uiHostCommand(t, io.Discard, []string{"--model", "fixture-custom"}), nil)
			if err != nil {
				t.Fatalf("buildUIHost(--model fixture-custom): %v", err)
			}
			defer engine.Close()

			items, err := opts.Hooks.ListModels(context.Background())
			if err != nil {
				t.Fatalf("ListModels: %v", err)
			}
			if len(items) < 2 || !items[0].Active || items[0].Value != "fixture-custom" || !strings.Contains(items[0].Label, "fixture-custom") {
				t.Fatalf("first item must be active custom model fixture-custom, got %+v", items)
			}
			foundStart := false
			for _, it := range items[1:] {
				if it.Value == "start" && !it.Active && strings.Contains(it.Label, "mock-start") {
					foundStart = true
					break
				}
			}
			if !foundStart {
				t.Fatalf("missing default provider item 'start · mock-start': %+v", items)
			}

			// 确认首位自定义项保持 fixture-custom；确认 start 切回 mock-start。
			if got, _, err := opts.Hooks.OnModel(context.Background(), items[0].Value); err != nil || got != "fixture-custom" || engine.ModelName() != "fixture-custom" {
				t.Fatalf("confirming custom item = (%q, %v) engine=%q, want fixture-custom", got, err, engine.ModelName())
			}
			if got, _, err := opts.Hooks.OnModel(context.Background(), "start"); err != nil || got != "mock-start" || engine.ModelName() != "mock-start" {
				t.Fatalf("switching to start alias = (%q, %v) engine=%q, want mock-start", got, err, engine.ModelName())
			}
		})
	}
}

func TestFormatExitSummary(t *testing.T) {
	if got := formatExitSummary("", llm.Usage{Input: 10, Output: 5}, i18n.LangEN); got != "" {
		t.Fatalf("empty sessionID must produce empty exit summary, got %q", got)
	}
	if got := formatExitSummary("   ", llm.Usage{}, i18n.LangZH); got != "" {
		t.Fatalf("whitespace sessionID must produce empty exit summary, got %q", got)
	}

	// 普通安全 ID 直接裸输出。
	enNoUsage := formatExitSummary("20261216-180000_fix", llm.Usage{}, i18n.LangEN)
	if !strings.Contains(enNoUsage, "Resume this session with:") || !strings.Contains(enNoUsage, "minicode --resume 20261216-180000_fix\n") {
		t.Fatalf("unexpected EN exit summary: %q", enNoUsage)
	}

	// 含 shell 元字符 / 单引号的 ID 必须使用 POSIX 单引号安全转义（P1-1）。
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

	// 含控制字符（CSI/OSC/换行/制表符）的异常 ID 绝不伪造篡改后的假 --resume 命令（P1-1）。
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

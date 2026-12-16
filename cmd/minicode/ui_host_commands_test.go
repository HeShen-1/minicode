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

	// 3) 切到自定义模型后，ListModels 必须把当前活跃项更新为实时 engine.ModelName()。
	customCfg := engine.Config()
	customCfg.Selection.Name = "start"
	customCfg.Selection.Model = "custom-sonnet-4"
	engine.SetModel(customCfg, nil)
	modelsAfter, err := opts.Hooks.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels after custom SetModel: %v", err)
	}
	if !modelsAfter[0].Active || !strings.Contains(modelsAfter[0].Label, "custom-sonnet-4") {
		t.Fatalf("ListModels did not reflect live custom model name: %+v", modelsAfter[0])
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

func TestFormatExitSummary(t *testing.T) {
	if got := formatExitSummary("", llm.Usage{Input: 10, Output: 5}, i18n.LangEN); got != "" {
		t.Fatalf("empty sessionID must produce empty exit summary, got %q", got)
	}
	if got := formatExitSummary("   ", llm.Usage{}, i18n.LangZH); got != "" {
		t.Fatalf("whitespace sessionID must produce empty exit summary, got %q", got)
	}

	enNoUsage := formatExitSummary("20261216-180000_fix", llm.Usage{}, i18n.LangEN)
	if !strings.Contains(enNoUsage, "Resume this session with:") || !strings.Contains(enNoUsage, "minicode --resume 20261216-180000_fix") {
		t.Fatalf("unexpected EN exit summary: %q", enNoUsage)
	}

	zhWithUsage := formatExitSummary("20261216-180000_fix\x1b[31m", llm.Usage{Input: 1200, Output: 340}, i18n.LangZH)
	if strings.Contains(zhWithUsage, "\x1b") {
		t.Fatalf("exit summary leaked escape sequence: %q", zhWithUsage)
	}
	if !strings.Contains(zhWithUsage, "可用以下命令续聊本次会话") || !strings.Contains(zhWithUsage, "1200/340 tok") || !strings.Contains(zhWithUsage, "minicode --resume 20261216-180000_fix") {
		t.Fatalf("unexpected ZH exit summary: %q", zhWithUsage)
	}
	if lines := strings.Split(strings.TrimSpace(zhWithUsage), "\n"); len(lines) != 2 {
		t.Fatalf("exit summary should be compact 2 lines, got %d: %q", len(lines), zhWithUsage)
	}
}

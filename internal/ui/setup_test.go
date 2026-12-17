package ui

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
)

var (
	testAliasRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	testEnvRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func testSetupPresets() []SetupPreset {
	return []SetupPreset{
		{Name: "anthropic", Protocol: "anthropic", BaseURL: "https://api.anthropic.com", APIKeyEnv: "ANTHROPIC_API_KEY", Model: "claude-sonnet-4-20250514"},
		{Name: "openai", Protocol: "openai-compat", BaseURL: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY", Model: "gpt-5"},
		{Name: "deepseek", Protocol: "openai-compat", BaseURL: "https://api.deepseek.com/v1", APIKeyEnv: "DEEPSEEK_API_KEY", Model: "deepseek-chat"},
		{Name: "glm", Protocol: "openai-compat", BaseURL: "https://open.bigmodel.cn/api/paas/v4", APIKeyEnv: "GLM_API_KEY", Model: "glm-5"},
		{Name: "openrouter", Protocol: "openai-compat", BaseURL: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY", Model: "openai/gpt-5"},
		{Name: "custom-openai", Protocol: "openai-compat", Custom: true},
		{Name: "custom-anthropic", Protocol: "anthropic", Custom: true},
	}
}

func testValidateSetup(in SetupResult) error {
	switch {
	case !testAliasRe.MatchString(in.ProviderName) || in.ProviderName == "custom-openai" || in.ProviderName == "custom-anthropic":
		return &SetupValidationError{Field: "provider", Message: "invalid provider alias"}
	case in.Protocol != "anthropic" && in.Protocol != "openai-compat":
		return &SetupValidationError{Field: "protocol", Message: "invalid protocol"}
	case (!strings.HasPrefix(in.BaseURL, "http://") && !strings.HasPrefix(in.BaseURL, "https://")) || strings.Contains(in.BaseURL, "#"):
		return &SetupValidationError{Field: "base_url", Message: "invalid base_url"}
	case strings.TrimSpace(in.Model) == "":
		return &SetupValidationError{Field: "model", Message: "empty model"}
	case in.APIKeyEnv != "" && (!testEnvRe.MatchString(in.APIKeyEnv) ||
		strings.HasPrefix(in.APIKeyEnv, "sk_live_") || strings.HasPrefix(in.APIKeyEnv, "sk_test_")):
		return &SetupValidationError{Field: "api_key_env", Message: "invalid api_key_env"}
	case in.Language != "en" && in.Language != "zh":
		return &SetupValidationError{Field: "language", Message: "invalid language"}
	default:
		return nil
	}
}

func newTestSetupModel(opts SetupOptions) *setupModel {
	if opts.InitialWidth == 0 {
		opts.InitialWidth = 80
	}
	if opts.InitialHeight == 0 {
		opts.InitialHeight = 24
	}
	if opts.EnvCheck == nil {
		opts.EnvCheck = func(string) bool { return false }
	}
	opts.Presets = testSetupPresets()
	opts.Validate = testValidateSetup
	return newSetupModel(opts)
}

func sendSetupKey(m *setupModel, msg tea.Msg) tea.Cmd {
	next, cmd := m.Update(msg)
	*m = *next.(*setupModel)
	return cmd
}

func typeSetupText(m *setupModel, s string) {
	for _, r := range s {
		sendSetupKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func TestSetupPickerOrderingBadgesAndArrowNav(t *testing.T) {
	detected := SetupDetected{
		Providers: []SetupProvider{
			{Name: "openai", Protocol: "openai-compat", BaseURL: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY", Model: "gpt-5", Source: "global"},
			{Name: "glm", Protocol: "openai-compat", BaseURL: "https://open.bigmodel.cn/api/paas/v4", APIKeyEnv: "GLM_API_KEY", Model: "glm-5.4", Source: "project"},
		},
		EnvVarsSet: []string{"ANTHROPIC_AUTH_TOKEN"},
	}
	m := newTestSetupModel(SetupOptions{
		Lang:         i18n.LangZH,
		AllowSkip:    true,
		Detected:     detected,
		ConfigPath:   "/home/user/.config/minicode/config.toml",
		InitialWidth: 104,
		EnvCheck: func(name string) bool {
			return name == "ANTHROPIC_AUTH_TOKEN" || name == "DEEPSEEK_API_KEY"
		},
	})

	// 检测到的供应商置前，无重复名称，最后是跳过设置。
	names := make([]string, 0, len(m.options))
	seen := make(map[string]bool)
	for _, opt := range m.options {
		if !opt.skip && !opt.custom {
			if seen[opt.name] {
				t.Fatalf("duplicate provider option %q in %+v", opt.name, m.options)
			}
			seen[opt.name] = true
			names = append(names, opt.name)
		}
	}
	if len(names) < 4 || names[0] != "openai" || names[1] != "glm" || names[2] != "anthropic" || names[3] != "deepseek" {
		t.Fatalf("unexpected option order: %v", names)
	}
	if !m.options[len(m.options)-1].skip {
		t.Fatalf("expected final option to be skip, got %+v", m.options[len(m.options)-1])
	}

	plain := ansi.Strip(m.View().Content)
	for _, want := range []string{
		"minicode setup", "已检测到：", "glm (项目已配 · glm-5.4)", "ANTHROPIC_AUTH_TOKEN (环境已设置)",
		"▸ openai [已配置]", "glm [项目已配]", "anthropic [环境就绪]", "跳过设置", "↑/↓ 选择",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("picker view missing %q:\n%s", want, plain)
		}
	}

	// Down/Up 方向键和 j/k 移动选中标记。
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.cursor != 1 || m.options[m.cursor].name != "glm" {
		t.Fatalf("after Down: cursor=%d option=%+v", m.cursor, m.options[m.cursor])
	}
	if plain = ansi.Strip(m.View().Content); !strings.Contains(plain, "▸ glm [项目已配]") {
		t.Fatalf("selection marker did not move to glm:\n%s", plain)
	}
	for _, step := range []struct {
		key  tea.KeyPressMsg
		want int
	}{
		{tea.KeyPressMsg{Code: 'j', Text: "j"}, 2},
		{tea.KeyPressMsg{Code: tea.KeyUp}, 1},
		{tea.KeyPressMsg{Code: 'k', Text: "k"}, 0},
	} {
		if sendSetupKey(m, step.key); m.cursor != step.want {
			t.Fatalf("after %+v: cursor=%d, want %d", step.key, m.cursor, step.want)
		}
	}
}

func TestSetupFormPrefillVisibleAPIKeyEnvAndSubmit(t *testing.T) {
	detected := SetupDetected{
		Providers: []SetupProvider{{
			Name: "glm", Protocol: "openai-compat", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
			APIKeyEnv: "GLM_API_KEY", Model: "glm-5.4", Source: "project",
		}},
	}
	envPresent := map[string]bool{"CUSTOM_GLM_KEY": true}
	m := newTestSetupModel(SetupOptions{
		Lang:         i18n.LangZH,
		Detected:     detected,
		InitialWidth: 84,
		EnvCheck:     func(name string) bool { return envPresent[name] },
	})

	// Enter 进入第 2 步表单，核对预填值。
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.step != setupStepForm {
		t.Fatalf("expected setupStepForm, got %v", m.step)
	}
	if m.inputs[setupFieldProvider].Value() != "glm" || m.inputs[setupFieldModel].Value() != "glm-5.4" {
		t.Fatalf("prefill mismatch: provider=%q model=%q", m.inputs[setupFieldProvider].Value(), m.inputs[setupFieldModel].Value())
	}

	// Enter 依次跳到 BaseURL -> Model -> API Key Env。
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // -> base_url
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // -> model
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // -> api_key_env
	if m.focus != setupFieldAPIKeyEnv {
		t.Fatalf("expected focus on api_key_env, got %d", m.focus)
	}
	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "GLM_API_KEY") || !strings.Contains(plain, "○ 当前环境未设置") {
		t.Fatalf("expected visible GLM_API_KEY and unset badge:\n%s", plain)
	}

	// 清空并键入新变量名 CUSTOM_GLM_KEY，验证 100% 明文可见且状态实时切换为已设置。
	m.inputs[setupFieldAPIKeyEnv].SetValue("")
	typeSetupText(m, "CUSTOM_GLM_KEY")
	plain = ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "CUSTOM_GLM_KEY") || !strings.Contains(plain, "✓ 已在环境设置") {
		t.Fatalf("typed api_key_env not visible or live env status missing:\n%s", plain)
	}

	// Enter 到语言字段，再 Enter 提交。
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.focus != setupFieldLanguage {
		t.Fatalf("expected focus on language, got %d", m.focus)
	}
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.submitted {
		t.Fatalf("expected form submission, submitErr=%q", m.submitErr)
	}
	want := SetupResult{
		ProviderName: "glm",
		Protocol:     "openai-compat",
		BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
		APIKeyEnv:    "CUSTOM_GLM_KEY",
		Model:        "glm-5.4",
		Language:     "zh",
	}
	if m.result != want {
		t.Fatalf("result = %+v, want %+v", m.result, want)
	}
}

func TestSetupFormSecretPasteRejectedInlineWithoutQuitting(t *testing.T) {
	m := newTestSetupModel(SetupOptions{Lang: i18n.LangEN, InitialWidth: 84})
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // pick anthropic -> step 2
	m.setFocus(setupFieldAPIKeyEnv)
	m.inputs[setupFieldAPIKeyEnv].SetValue("")

	// 粘贴原始密钥（sk-... / sk_live_ / sk_test_ / Bearer ...）必须直接丢弃，绝不进入输入框或渲染到终端。
	for _, pastedSecret := range []string{"sk-abc", "sk-secret-12345", "sk_live_123", "sk_test_123", "Bearer xyz"} {
		sendSetupKey(m, tea.PasteMsg{Content: pastedSecret})
		rawView := m.View().Content
		plain := ansi.Strip(rawView)
		if m.inputs[setupFieldAPIKeyEnv].Value() != "" {
			t.Fatalf("pasted secret %q entered field value: %q", pastedSecret, m.inputs[setupFieldAPIKeyEnv].Value())
		}
		if strings.Contains(rawView, pastedSecret) || strings.Contains(plain, pastedSecret) {
			t.Fatalf("pasted secret %q echoed in View():\n%s", pastedSecret, plain)
		}
		if !strings.Contains(plain, "not a secret") || !strings.Contains(plain, "not the actual secret key") {
			t.Fatalf("expected live inline secret rejection warning:\n%s", plain)
		}
	}

	// 手动键入非法值时，Ctrl+S 提交仍应拦截并聚焦 api_key_env，不退出向导且报错不含密钥明文。
	const typedBad = "sk-typed-bad"
	typeSetupText(m, typedBad)
	sendSetupKey(m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if m.submitted || m.canceled {
		t.Fatalf("wizard should stay open on invalid secret input: submitted=%v canceled=%v", m.submitted, m.canceled)
	}
	if m.focus != setupFieldAPIKeyEnv {
		t.Fatalf("focus = %d, want api_key_env (%d)", m.focus, setupFieldAPIKeyEnv)
	}
	if m.submitErr == "" || strings.Contains(m.submitErr, typedBad) {
		t.Fatalf("unsafe or empty submitErr: %q", m.submitErr)
	}

	// 粘贴合法大写环境变量名 SK_TEST_TOKEN 必须放行、明文显示并可正常保存。
	m.inputs[setupFieldAPIKeyEnv].SetValue("")
	sendSetupKey(m, tea.PasteMsg{Content: "SK_TEST_TOKEN"})
	if got := m.inputs[setupFieldAPIKeyEnv].Value(); got != "SK_TEST_TOKEN" {
		t.Fatalf("valid env var paste = %q, want SK_TEST_TOKEN", got)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "SK_TEST_TOKEN") {
		t.Fatalf("valid pasted SK_TEST_TOKEN not visible in View():\n%s", ansi.Strip(m.View().Content))
	}
	sendSetupKey(m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if !m.submitted || m.result.APIKeyEnv != "SK_TEST_TOKEN" {
		t.Fatalf("expected clean submit after pasting SK_TEST_TOKEN, submitted=%v result=%+v err=%q", m.submitted, m.result, m.submitErr)
	}
}

func TestSetupEscBackAndCancelAndLanguageToggle(t *testing.T) {
	m := newTestSetupModel(SetupOptions{Lang: i18n.LangEN, AllowSkip: true})
	// 选到第 2 项并进入第 2 步。
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.step != setupStepForm {
		t.Fatalf("expected step 2")
	}

	// 在语言字段按 Right / Space 切换 en <-> zh，界面实时切换语言。
	m.setFocus(setupFieldLanguage)
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if m.formLang != i18n.LangZH || m.lang != i18n.LangZH {
		t.Fatalf("expected zh after Right, got formLang=%q lang=%q", m.formLang, m.lang)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "[zh]") || !strings.Contains(ansi.Strip(m.View().Content), "默认语言") {
		t.Fatalf("view did not live-switch to zh:\n%s", ansi.Strip(m.View().Content))
	}
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if m.formLang != i18n.LangEN {
		t.Fatalf("expected en after Space toggle, got %q", m.formLang)
	}

	// Esc 返回第 1 步且保留光标位置。
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.step != setupStepPicker || m.cursor != 1 || m.canceled {
		t.Fatalf("Esc from form should return to picker keeping cursor=1, got step=%v cursor=%d canceled=%v", m.step, m.cursor, m.canceled)
	}

	// 第 1 步按 Esc 干净取消。
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if !m.canceled || m.submitted {
		t.Fatalf("Esc from picker should cancel cleanly: canceled=%v submitted=%v", m.canceled, m.submitted)
	}
	v := m.View()
	if v.Content != "" || v.AltScreen || v.MouseMode != tea.MouseModeNone {
		t.Fatalf("unexpected canceled view: content=%q alt=%v mouse=%v", v.Content, v.AltScreen, v.MouseMode)
	}
}

func TestSetupNarrow40ColRendering(t *testing.T) {
	detected := SetupDetected{
		Providers: []SetupProvider{{
			Name: "glm", Protocol: "openai-compat", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
			APIKeyEnv: "GLM_API_KEY", Model: "glm-5.4", Source: "project",
		}},
		EnvVarsSet: []string{"ANTHROPIC_AUTH_TOKEN"},
	}
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		t.Run(string(lang), func(t *testing.T) {
			m := newTestSetupModel(SetupOptions{
				Lang:          lang,
				AllowSkip:     true,
				Detected:      detected,
				ConfigPath:    "/very/long/path/to/home/.config/minicode/config.toml",
				InitialWidth:  40,
				InitialHeight: 20,
				EnvCheck:      func(string) bool { return true },
			})
			assertBounded := func(stepName string) {
				t.Helper()
				v := m.View()
				if v.AltScreen || v.MouseMode != tea.MouseModeNone {
					t.Fatalf("%s must stay on primary screen without mouse", stepName)
				}
				for idx, line := range strings.Split(v.Content, "\n") {
					if w := ansi.StringWidth(line); w > 40 {
						t.Fatalf("%s line %d exceeds 40 cols (width=%d): %q", stepName, idx, w, ansi.Strip(line))
					}
				}
				if v.Cursor != nil && (v.Cursor.X < 0 || v.Cursor.X >= 40) {
					t.Fatalf("%s cursor X out of bounds: %+v", stepName, v.Cursor)
				}
			}
			assertBounded("picker")
			sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
			assertBounded("form")
		})
	}
}

func TestRunSetupNilValidatorFailsClosed(t *testing.T) {
	var out bytes.Buffer
	res, ok, err := RunSetup(context.Background(), bytes.NewReader(nil), &out, SetupOptions{
		Lang: i18n.LangEN, Presets: testSetupPresets(), InitialWidth: 80, InitialHeight: 24,
	})
	if err == nil || ok || res != (SetupResult{}) || out.Len() != 0 {
		t.Fatalf("RunSetup(Validate=nil) = (%+v, %v, %v) out=%q, want zero, false, non-nil err, empty out", res, ok, err, out.String())
	}

	// 直接构造 setupModel 且未注入 Validate 时，粘贴非法令牌与提交均须 fail-closed。
	m := newSetupModel(SetupOptions{
		Lang: i18n.LangEN, Presets: testSetupPresets(), InitialWidth: 80, InitialHeight: 24,
		EnvCheck: func(string) bool { return false },
	})
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m.setFocus(setupFieldAPIKeyEnv)
	m.inputs[setupFieldAPIKeyEnv].SetValue("")
	sendSetupKey(m, tea.PasteMsg{Content: "abc.def.ghi"})
	if got := m.inputs[setupFieldAPIKeyEnv].Value(); got != "" || strings.Contains(ansi.Strip(m.View().Content), "abc.def.ghi") {
		t.Fatalf("nil-validator paste leaked token: value=%q view=%q", got, ansi.Strip(m.View().Content))
	}
	sendSetupKey(m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if m.submitted || m.submitErr == "" {
		t.Fatalf("nil-validator submit must fail closed: submitted=%v err=%q", m.submitted, m.submitErr)
	}
}

func TestRunSetupCancelContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	_, ok, err := RunSetup(ctx, bytes.NewReader(nil), &out, SetupOptions{
		Lang:          i18n.LangEN,
		Presets:       testSetupPresets(),
		Validate:      testValidateSetup,
		InitialWidth:  80,
		InitialHeight: 24,
		EnvCheck:      func(string) bool { return false },
	})
	if ok || err != nil {
		t.Fatalf("canceled RunSetup = ok:%v err:%v, want false, nil", ok, err)
	}
}

func TestSetupSanitizesANSIAndOSCPayloads(t *testing.T) {
	const osc = "\x1b]0;pwned\x07"
	detected := SetupDetected{
		Providers: []SetupProvider{{
			Name:      "env-proxy" + osc,
			Protocol:  "anthropic",
			BaseURL:   "https://proxy.example.com/" + osc + "\nline2",
			APIKeyEnv: "ANTHROPIC_AUTH_TOKEN" + osc,
			Model:     "claude" + osc,
			Source:    "env",
			EnvSet:    true,
		}},
		EnvVarsSet: []string{"EXTRA_ENV" + osc},
	}
	m := newTestSetupModel(SetupOptions{
		Lang:         i18n.LangEN,
		Detected:     detected,
		ConfigPath:   "/tmp/" + osc + "cfg/config.toml",
		InitialWidth: 90,
		EnvCheck:     func(string) bool { return true },
	})

	step1Raw := m.View().Content
	if strings.Contains(step1Raw, "\x1b]") || strings.Contains(step1Raw, "\x07") {
		t.Fatalf("Step 1 leaked raw OSC/BEL control sequence: %q", step1Raw)
	}

	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	step2Raw := m.View().Content
	if strings.Contains(step2Raw, "\x1b]") || strings.Contains(step2Raw, "\x07") {
		t.Fatalf("Step 2 leaked raw OSC/BEL control sequence: %q", step2Raw)
	}
	for i, ti := range m.inputs {
		if strings.ContainsAny(ti.Value(), "\x1b\x07\r\n") {
			t.Fatalf("input %d retained unsanitized control chars: %q", i, ti.Value())
		}
	}
}

func TestSetupPickerShortTerminalScrollAndReservedAliases(t *testing.T) {
	detected := SetupDetected{
		Providers: []SetupProvider{
			{Name: "custom-openai", Protocol: "openai-compat", BaseURL: "http://localhost:1/v1", Model: "m1", Source: "global"},
			{Name: "glm", Protocol: "openai-compat", BaseURL: "https://open.bigmodel.cn/api/paas/v4", Model: "glm-5.4", Source: "project"},
		},
	}
	for _, height := range []int{8, 10} {
		m := newTestSetupModel(SetupOptions{
			Lang:          i18n.LangEN,
			AllowSkip:     true,
			Detected:      detected,
			InitialWidth:  40,
			InitialHeight: height,
		})
		for step := 0; step < len(m.options); step++ {
			v := m.View()
			lines := strings.Split(v.Content, "\n")
			if len(lines) > height {
				t.Fatalf("height=%d step=%d overflowed (%d lines):\n%s", height, step, len(lines), ansi.Strip(v.Content))
			}
			plain := ansi.Strip(v.Content)
			wantPrefix := "▸ " + m.optionLabel(m.options[m.cursor])
			if !strings.Contains(plain, wantPrefix[:min(len(wantPrefix), 20)]) {
				t.Fatalf("height=%d step=%d selected row %q hidden in view:\n%s", height, step, wantPrefix, plain)
			}
			sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
		}
	}

	// 选择自定义模板并输入保留别名 custom-openai，提交必须被拦截在 provider 字段。
	m := newTestSetupModel(SetupOptions{Lang: i18n.LangEN})
	for i, opt := range m.options {
		if opt.template == "custom-openai" {
			m.cursor = i
			break
		}
	}
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	typeSetupText(m, "custom-openai")
	m.inputs[setupFieldBaseURL].SetValue("http://localhost:11434/v1")
	m.inputs[setupFieldModel].SetValue("local-m")
	sendSetupKey(m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if m.submitted || m.focus != setupFieldProvider || m.submitErr == "" {
		t.Fatalf("reserved alias should be rejected on provider field: submitted=%v focus=%d err=%q", m.submitted, m.focus, m.submitErr)
	}
}

func TestSetupPickerNavWithNonEmptyText(t *testing.T) {
	m := newTestSetupModel(SetupOptions{Lang: i18n.LangEN})
	steps := []struct {
		key  tea.KeyPressMsg
		want int
	}{
		{tea.KeyPressMsg{Code: tea.KeyDown, Text: "down"}, 1},
		{tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl, Text: "\x0e"}, 2},
		{tea.KeyPressMsg{Code: tea.KeyUp, Text: "up"}, 1},
		{tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl, Text: "\x10"}, 0},
	}
	for _, step := range steps {
		if sendSetupKey(m, step.key); m.cursor != step.want {
			t.Fatalf("key %+v: cursor=%d, want %d", step.key, m.cursor, step.want)
		}
	}
}

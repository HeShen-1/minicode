package ui

import (
	"bytes"
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
)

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
	detected := config.DetectedSetup{
		GlobalConfigPath:   "/home/user/.config/minicode/config.toml",
		GlobalConfigExists: true,
		DefaultProvider:    "openai",
		Providers: []config.DetectedProvider{
			{
				Name: "openai", Protocol: "openai-compat", BaseURL: "https://api.openai.com/v1",
				APIKeyEnv: "OPENAI_API_KEY", Model: "gpt-5", Source: "global", EnvSet: false,
			},
			{
				Name: "glm", Protocol: "openai-compat", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
				APIKeyEnv: "GLM_API_KEY", Model: "glm-5.4", Source: "project", EnvSet: false,
			},
		},
		EnvVarsSet: []string{"ANTHROPIC_AUTH_TOKEN"},
	}
	m := newSetupModel(SetupOptions{
		Lang:          i18n.LangZH,
		AllowSkip:     true,
		Detected:      detected,
		ConfigPath:    detected.GlobalConfigPath,
		InitialWidth:  104,
		InitialHeight: 24,
		EnvCheck: func(name string) bool {
			return name == "ANTHROPIC_AUTH_TOKEN" || name == "DEEPSEEK_API_KEY"
		},
	})

	// 检测到的供应商置前，无重复名称，最后是跳过设置。
	names := make([]string, 0, len(m.options))
	seen := make(map[string]bool)
	for _, opt := range m.options {
		if !opt.skip {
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
		"minicode setup",
		"已检测到：",
		"glm (项目已配 · glm-5.4)",
		"ANTHROPIC_AUTH_TOKEN (环境已设置)",
		"▸ openai [已配置]",
		"glm [项目已配]",
		"anthropic [环境就绪]",
		"跳过设置",
		"↑/↓ 选择",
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
	plain = ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "▸ glm [项目已配]") {
		t.Fatalf("selection marker did not move to glm:\n%s", plain)
	}
	sendSetupKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	if m.cursor != 2 {
		t.Fatalf("after j: cursor=%d, want 2", m.cursor)
	}
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.cursor != 1 {
		t.Fatalf("after Up: cursor=%d, want 1", m.cursor)
	}
	sendSetupKey(m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	if m.cursor != 0 {
		t.Fatalf("after k: cursor=%d, want 0", m.cursor)
	}
}

func TestSetupFormPrefillVisibleAPIKeyEnvAndSubmit(t *testing.T) {
	detected := config.DetectedSetup{
		Providers: []config.DetectedProvider{{
			Name: "glm", Protocol: "openai-compat", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
			APIKeyEnv: "GLM_API_KEY", Model: "glm-5.4", Source: "project",
		}},
	}
	envPresent := map[string]bool{"CUSTOM_GLM_KEY": true}
	m := newSetupModel(SetupOptions{
		Lang:          i18n.LangZH,
		Detected:      detected,
		InitialWidth:  84,
		InitialHeight: 24,
		EnvCheck:      func(name string) bool { return envPresent[name] },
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
	want := config.SetupInput{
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
	m := newSetupModel(SetupOptions{
		Lang:          i18n.LangEN,
		InitialWidth:  84,
		InitialHeight: 24,
		EnvCheck:      func(string) bool { return false },
	})
	sendSetupKey(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // pick anthropic -> step 2
	m.setFocus(setupFieldAPIKeyEnv)
	m.inputs[setupFieldAPIKeyEnv].SetValue("")

	const pastedSecret = "sk-ant-secret-key-999"
	sendSetupKey(m, tea.PasteMsg{Content: pastedSecret})

	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "not a secret") {
		t.Fatalf("expected live inline secret rejection warning:\n%s", plain)
	}

	// Ctrl+S 提交应被拦截并聚焦在 api_key_env，不退出向导，且报错文案不含密钥明文。
	sendSetupKey(m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if m.submitted || m.canceled {
		t.Fatalf("wizard should stay open on invalid secret input: submitted=%v canceled=%v", m.submitted, m.canceled)
	}
	if m.focus != setupFieldAPIKeyEnv {
		t.Fatalf("focus = %d, want api_key_env (%d)", m.focus, setupFieldAPIKeyEnv)
	}
	if m.submitErr == "" || strings.Contains(m.submitErr, pastedSecret) {
		t.Fatalf("unsafe or empty submitErr: %q", m.submitErr)
	}

	// 改回合法环境变量名后 Ctrl+S 立即保存成功。
	m.inputs[setupFieldAPIKeyEnv].SetValue("ANTHROPIC_API_KEY")
	sendSetupKey(m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if !m.submitted || m.result.APIKeyEnv != "ANTHROPIC_API_KEY" {
		t.Fatalf("expected clean submit after fixing env var, submitted=%v result=%+v err=%q", m.submitted, m.result, m.submitErr)
	}
}

func TestSetupEscBackAndCancelAndLanguageToggle(t *testing.T) {
	m := newSetupModel(SetupOptions{
		Lang:          i18n.LangEN,
		AllowSkip:     true,
		InitialWidth:  80,
		InitialHeight: 24,
		EnvCheck:      func(string) bool { return false },
	})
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
	detected := config.DetectedSetup{
		GlobalConfigPath: "/very/long/path/to/home/.config/minicode/config.toml",
		Providers: []config.DetectedProvider{{
			Name: "glm", Protocol: "openai-compat", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
			APIKeyEnv: "GLM_API_KEY", Model: "glm-5.4", Source: "project",
		}},
		EnvVarsSet: []string{"ANTHROPIC_AUTH_TOKEN"},
	}
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		t.Run(string(lang), func(t *testing.T) {
			m := newSetupModel(SetupOptions{
				Lang:          lang,
				AllowSkip:     true,
				Detected:      detected,
				ConfigPath:    detected.GlobalConfigPath,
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

func TestRunSetupCancelContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	_, ok, err := RunSetup(ctx, bytes.NewReader(nil), &out, SetupOptions{
		Lang:          i18n.LangEN,
		InitialWidth:  80,
		InitialHeight: 24,
		EnvCheck:      func(string) bool { return false },
	})
	if ok || err != nil {
		t.Fatalf("canceled RunSetup = ok:%v err:%v, want false, nil", ok, err)
	}
}

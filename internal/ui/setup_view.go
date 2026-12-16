package ui

import (
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
)

func (m *setupModel) View() tea.View {
	if m.submitted || m.canceled {
		v := tea.NewView("")
		v.AltScreen = false
		v.MouseMode = tea.MouseModeNone
		return v
	}
	var content string
	var cursor *tea.Cursor
	if m.step == setupStepPicker {
		content = m.viewPicker()
	} else {
		content, cursor = m.viewForm()
	}
	v := tea.NewView(content)
	v.AltScreen = false
	v.MouseMode = tea.MouseModeNone
	v.Cursor = cursor
	return v
}

func (m *setupModel) viewHeader(extra string) string {
	title := m.pal.Brand.Render("minicode setup")
	if extra != "" {
		return FitWidth(title+" "+m.pal.Muted.Render("· "+extra), m.width)
	}
	if m.opts.ConfigPath != "" && m.width >= 44 {
		avail := max(12, m.width-ansi.StringWidth("minicode setup · "))
		return FitWidth(title+" "+m.pal.Muted.Render("· "+FitPathLeft(m.opts.ConfigPath, avail)), m.width)
	}
	return FitWidth(title, m.width)
}

func (m *setupModel) detectedSummaryLine() string {
	var parts []string
	shownEnv := make(map[string]bool)
	for _, p := range m.opts.Detected.Providers {
		srcLabel := m.sourceLabel(p.Source)
		meta := srcLabel
		if p.Model != "" {
			meta += " · " + SanitizeInline(p.Model)
		}
		parts = append(parts, SanitizeInline(p.Name)+" ("+meta+")")
		if p.EnvSet && p.APIKeyEnv != "" {
			shownEnv[p.APIKeyEnv] = true
		}
	}
	for _, envVar := range m.opts.Detected.EnvVarsSet {
		if shownEnv[envVar] {
			continue
		}
		parts = append(parts, SanitizeInline(envVar)+" ("+m.tr("env set", "环境已设置")+")")
	}
	if len(parts) == 0 {
		return ""
	}
	prefix := m.tr("Detected: ", "已检测到：")
	return FitWidth(m.pal.Muted.Render(prefix+strings.Join(parts, " · ")), m.width)
}

func (m *setupModel) sourceLabel(source string) string {
	switch source {
	case "global":
		return m.tr("configured", "已配置")
	case "project":
		return m.tr("project", "项目已配")
	case "env":
		return m.tr("env ready", "环境就绪")
	default:
		return ""
	}
}

func (m *setupModel) optionLabel(opt setupOption) string {
	switch {
	case opt.skip:
		return m.tr("Skip setup", "跳过设置")
	case opt.name == "custom-openai":
		return m.tr("custom OpenAI-compatible", "自定义 OpenAI 兼容供应商")
	case opt.name == "custom-anthropic":
		return m.tr("custom Anthropic-compatible", "自定义 Anthropic 兼容供应商")
	default:
		return SanitizeInline(opt.name)
	}
}

func shortHost(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Host
}

func (m *setupModel) viewPicker() string {
	var lines []string
	lines = append(lines, m.viewHeader(""))
	if summary := m.detectedSummaryLine(); summary != "" {
		lines = append(lines, summary)
	}
	lines = append(lines, "")
	lines = append(lines, FitWidth(m.pal.Heading.Render(m.tr("Select a model provider", "选择模型供应商")), m.width))

	showMeta := m.width >= 52
	leftColW := 0
	if showMeta {
		for _, opt := range m.options {
			w := ansi.StringWidth(m.optionLabel(opt))
			if b := m.sourceLabel(opt.source); b != "" {
				w += 1 + ansi.StringWidth("["+b+"]")
			}
			if w > leftColW {
				leftColW = w
			}
		}
		leftColW = min(leftColW+2, max(18, m.width-20))
	}

	for i, opt := range m.options {
		selected := i == m.cursor
		marker := "  "
		label := m.optionLabel(opt)
		if selected {
			marker = m.pal.Prompt.Render("▸ ")
			label = m.pal.Bold.Render(label)
		}
		badge := ""
		if b := m.sourceLabel(opt.source); b != "" {
			style := m.pal.OK
			if opt.source == "project" {
				style = m.pal.Heading
			}
			badge = " " + style.Render("["+b+"]")
		}
		left := label + badge
		line := marker + left
		if showMeta && !opt.skip && !opt.custom {
			pad := max(2, leftColW-ansi.StringWidth(left))
			var metaParts []string
			if opt.model != "" {
				metaParts = append(metaParts, SanitizeInline(opt.model))
			}
			if host := shortHost(opt.baseURL); host != "" {
				metaParts = append(metaParts, host)
			}
			if len(metaParts) > 0 {
				line += strings.Repeat(" ", pad) + m.pal.Muted.Render(strings.Join(metaParts, " · "))
			}
		}
		lines = append(lines, FitWidth(line, m.width))
	}

	lines = append(lines, "")
	hint := m.tr("↑/↓ select · Enter next · Esc cancel", "↑/↓ 选择 · Enter 下一步 · Esc 退出")
	lines = append(lines, FitWidth(m.pal.Muted.Render(hint), m.width))
	return strings.Join(lines, "\n")
}

func (m *setupModel) fieldLabels() [setupFieldCount]string {
	return [setupFieldCount]string{
		m.tr("Provider alias", "供应商别名"),
		m.tr("Base URL", "服务器地址"),
		m.tr("Model", "模型"),
		m.tr("API Key Env", "API 密钥变量名"),
		m.tr("Default Language", "默认语言"),
	}
}

func (m *setupModel) viewForm() (string, *tea.Cursor) {
	inline := m.formInlineLayout()
	labelW := m.formLabelColWidth()
	labels := m.fieldLabels()

	var lines []string
	var cursor *tea.Cursor

	extra := m.optionLabel(m.selected)
	if proto := SanitizeInline(m.selected.protocol); proto != "" && proto != extra {
		extra += " · " + proto
	}
	lines = append(lines, m.viewHeader(extra))
	lines = append(lines, m.pal.Gutter.Render(strings.Repeat("─", min(m.width, 64))))

	for i := 0; i < setupFieldLanguage; i++ {
		focused := m.focus == i
		marker := "  "
		labelText := labels[i]
		if focused {
			marker = m.pal.Prompt.Render("▸ ")
			labelText = m.pal.Bold.Render(labelText)
		} else {
			labelText = m.pal.Muted.Render(labelText)
		}
		inputView := m.inputs[i].View()

		if inline {
			pad := max(1, labelW-ansi.StringWidth(labels[i]))
			prefixX := 2 + ansi.StringWidth(labels[i]) + pad
			rowY := len(lines)
			lines = append(lines, FitWidth(marker+labelText+strings.Repeat(" ", pad)+inputView, m.width))
			if focused {
				if c := m.inputs[i].Cursor(); c != nil {
					c.X = min(m.width-1, prefixX+c.X)
					c.Y = rowY
					cursor = c
				}
			}
		} else {
			lines = append(lines, FitWidth(marker+labelText, m.width))
			rowY := len(lines)
			lines = append(lines, FitWidth("  "+inputView, m.width))
			if focused {
				if c := m.inputs[i].Cursor(); c != nil {
					c.X = min(m.width-1, 2+c.X)
					c.Y = rowY
					cursor = c
				}
			}
		}

		if i == setupFieldAPIKeyEnv {
			statusIndent := "  "
			if inline {
				statusIndent = strings.Repeat(" ", 2+labelW)
			}
			lines = append(lines, FitWidth(statusIndent+m.renderAPIKeyEnvStatus(), m.width))
		}
	}

	// 字段 4：默认语言双态切换（en / zh）
	langFocused := m.focus == setupFieldLanguage
	langMarker := "  "
	langLabel := labels[setupFieldLanguage]
	if langFocused {
		langMarker = m.pal.Prompt.Render("▸ ")
		langLabel = m.pal.Bold.Render(langLabel)
	} else {
		langLabel = m.pal.Muted.Render(langLabel)
	}
	langToggle := m.renderLanguageToggle()
	if inline {
		pad := max(1, labelW-ansi.StringWidth(labels[setupFieldLanguage]))
		lines = append(lines, FitWidth(langMarker+langLabel+strings.Repeat(" ", pad)+langToggle, m.width))
	} else {
		lines = append(lines, FitWidth(langMarker+langLabel, m.width))
		lines = append(lines, FitWidth("  "+langToggle, m.width))
	}

	if m.submitErr != "" {
		lines = append(lines, "")
		lines = append(lines, m.pal.Err.Render(FitWidth("✗ "+m.submitErr, m.width)))
	}

	lines = append(lines, "")
	hint := m.tr(
		"↑/↓/Tab field · ←/→ language · Enter next/save · Ctrl+S save · Esc back",
		"↑/↓/Tab 切换 · ←/→ 语言 · Enter 下一步/保存 · Ctrl+S 保存 · Esc 返回",
	)
	lines = append(lines, FitWidth(m.pal.Muted.Render(hint), m.width))
	return strings.Join(lines, "\n"), cursor
}

func (m *setupModel) renderAPIKeyEnvStatus() string {
	val := strings.TrimSpace(m.inputs[setupFieldAPIKeyEnv].Value())
	switch {
	case val == "":
		return m.pal.Muted.Render(m.tr("○ Leave empty for keyless local endpoints", "○ 留空表示无需密钥（如本地模型）"))
	case isInvalidAPIKeyEnv(val):
		return m.pal.Err.Render(m.tr("✗ Use env var name (e.g. OPENAI_API_KEY), not a secret", "✗ 请填环境变量名（如 OPENAI_API_KEY），勿贴明文密钥"))
	case m.envCheck(val):
		return m.pal.OK.Render(m.tr("✓ set in environment", "✓ 已在环境设置"))
	default:
		return m.pal.Muted.Render(m.tr("○ not set in environment", "○ 当前环境未设置"))
	}
}

func (m *setupModel) renderLanguageToggle() string {
	enText := "en"
	zhText := "zh"
	if m.formLang == i18n.LangEN {
		return m.pal.Select.Render("[en]") + "  " + m.pal.Option.Render(zhText)
	}
	return m.pal.Option.Render(enText) + "  " + m.pal.Select.Render("[zh]")
}

func (m *setupModel) formInlineLayout() bool {
	return m.width >= 56
}

func (m *setupModel) formLabelColWidth() int {
	if m.lang == i18n.LangZH {
		return 16
	}
	return 19
}

func (m *setupModel) tr(en, zh string) string {
	if m.lang == i18n.LangZH {
		return zh
	}
	return en
}

func (m *setupModel) localizedValidationError(err *config.SetupInputError) string {
	switch err.Field {
	case "provider":
		return m.tr("Provider alias must use letters, digits, _ or -.", "别名只能包含英文字母、数字、下划线或连字符。")
	case "base_url":
		return m.tr("Base URL must be HTTP(S) without credentials, query or fragment.", "服务器地址必须是 HTTP(S) URL，不能包含凭据、查询参数或片段。")
	case "model":
		return m.tr("Model must be non-empty.", "模型不能为空。")
	case "api_key_env":
		return m.tr("Use an env var name (e.g. OPENAI_API_KEY), never a plaintext secret.", "请填写环境变量名（如 OPENAI_API_KEY），切勿粘贴明文密钥。")
	case "language":
		return m.tr("Language must be en or zh.", "界面语言必须是 en 或 zh。")
	default:
		return SanitizeInline(err.Error())
	}
}

func isInvalidAPIKeyEnv(val string) bool {
	if val == "" {
		return false
	}
	probe := config.SetupInput{
		ProviderName: "probe",
		Protocol:     "openai-compat",
		BaseURL:      "https://api.example.com",
		Model:        "m",
		APIKeyEnv:    val,
		Language:     "en",
	}
	return config.ValidateSetupInput(probe) != nil
}

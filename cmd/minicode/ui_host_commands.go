package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/ui"
)

var (
	safeResumeIDPattern             = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	safeMissingAPIKeyPattern        = regexp.MustCompile(`^missing API key for provider "([^"]+)" \(model ".*"\): set ([A-Za-z_][A-Za-z0-9_]*) in your environment or configure \[provider\.([^\]]+)\] in ~/.config/minicode/config\.toml$`)
	safeMissingAnthropicKeyPattern  = regexp.MustCompile(`^missing API key for provider "([^"]+)" \(model ".*"\): set ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN in your environment, or configure a provider in ~/.config/minicode/config\.toml$`)
	safeMissingAnthropicCredPattern = regexp.MustCompile(`^missing Anthropic credentials for provider "([^"]+)"`)
	safeMissingProtocolPattern      = regexp.MustCompile(`^\[provider\.[^\]]+\] missing protocol field \(supported: "anthropic", "openai-compat"\)$`)
	safeEndpointPattern             = regexp.MustCompile(`^\[provider\.[^\]]+\] endpoint must be an HTTP\(S\) URL without credentials, query or fragment$`)
	safeBaseURLEnvPattern           = regexp.MustCompile(`^\[provider\.[^\]]+\] base_url_env="[A-Za-z_][A-Za-z0-9_]*" is empty; set [A-Za-z_][A-Za-z0-9_]* in your environment or configure \[provider\.[^\]]+\] in ~/.config/minicode/config\.toml$`)
)

func (h uiHost) currentLang() i18n.Lang {
	if h.lang != "" {
		return h.lang
	}
	return i18n.LangEN
}

func (h uiHost) effort(ctx context.Context, level string) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	normalized, err := h.engine.SetEffort(level)
	if err != nil {
		return "", "", err
	}
	return normalized, "", nil
}

// loadActiveRuntimeForPicker 按当前引擎活跃供应商重新读取配置（清空 CLI --model 覆盖以反映真实默认模型），
// 供 /model 与 /provider 选择器共享，确保配置错误一律经 sanitizeConfigLoadErr 默认拒绝脱敏。
func (h uiHost) loadActiveRuntimeForPicker(ctx context.Context) (config.RuntimeConfig, config.Selection, string, error) {
	if err := ctx.Err(); err != nil {
		return config.RuntimeConfig{}, config.Selection{}, "", err
	}
	curCfg := h.engine.Config()
	curSel := curCfg.Selection
	curModel := strings.TrimSpace(h.engine.ModelName())

	overrides := h.overrides
	overrides.Model = ""
	if curSel.Name != "" {
		overrides.Provider = curSel.Name
	}
	cfg, err := loadCLIRuntime(io.Discard, h.base, overrides)
	if err != nil {
		return config.RuntimeConfig{}, curSel, curModel, sanitizeConfigLoadErr(err)
	}
	if err := ctx.Err(); err != nil {
		return config.RuntimeConfig{}, curSel, curModel, err
	}
	return cfg, curSel, curModel, nil
}

// listModels 仅展示当前活跃供应商提供的模型（来自 ActiveProviderChoice().Models），
// 末尾附带「⇄ 切换供应商…」动作项一键跳转 /provider，绝不混入未配置/无密钥的其他供应商。
func (h uiHost) listModels(ctx context.Context) ([]ui.OptionItem, error) {
	cfg, curSel, curModel, err := h.loadActiveRuntimeForPicker(ctx)
	if err != nil {
		return nil, err
	}
	active, ok := cfg.ActiveProviderChoice()
	if !ok {
		active = config.ProviderChoice{
			Alias:    curSel.Name,
			Model:    curModel,
			Models:   []string{curModel},
			Protocol: curSel.Protocol,
			KeyReady: true,
			Active:   true,
		}
	}
	return buildActiveProviderModelItems(active, curModel, h.currentLang()), nil
}

// listProviders 列出全部供应商（活跃优先 → 已配置 → 有密钥预设 → 其余预设），
// 标明协议、默认模型与密钥状态（密钥就绪 vs [缺失 ENV_VAR]），绝不暴露明文密钥。
func (h uiHost) listProviders(ctx context.Context) ([]ui.OptionItem, error) {
	cfg, _, curModel, err := h.loadActiveRuntimeForPicker(ctx)
	if err != nil {
		return nil, err
	}
	return buildProviderOptionItems(cfg.ProviderChoices, curModel, h.currentLang()), nil
}

// provider 热切活跃供应商：缺失 API Key 时拒绝切换并给出环境变量与 minicode setup 指引；
// 密钥就绪（或无需密钥）时热切并同步返回新供应商名与默认模型。
func (h uiHost) provider(ctx context.Context, name string) (string, string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", "", err
	}
	alias := strings.TrimSpace(name)
	if alias == "" {
		curSel := h.engine.Config().Selection
		return "", "", fmt.Sprintf("Provider: %s (%s)", curSel.Name, h.engine.ModelName()), nil
	}
	overrides := h.overrides
	overrides.Provider = alias
	overrides.Model = ""
	var diagnostics strings.Builder
	cfg, err := loadCLIRuntime(&diagnostics, h.base, overrides)
	if err != nil {
		return "", "", "", sanitizeConfigLoadErr(err)
	}
	model, err := runtimeModel(cfg)
	if err != nil {
		return "", "", "", formatHostReloadErr(diagnostics.String(), err)
	}
	if err := ctx.Err(); err != nil {
		return "", "", "", err
	}
	h.engine.SetModel(cfg, model)
	return cfg.Selection.Name, cfg.Selection.Model, fmt.Sprintf("%sProvider: %s (%s)", diagnostics.String(), cfg.Selection.Name, cfg.Selection.Model), nil
}

func formatHostReloadErr(diag string, err error) error {
	safe := sanitizeConfigLoadErr(err)
	if cleanDiag := ui.SanitizeBlock(diag); cleanDiag != "" {
		return fmt.Errorf("%s%s", cleanDiag, safe.Error())
	}
	return safe
}

// sanitizeConfigLoadErr 对 /model 与 /provider 重载路径的所有配置解析与校验错误执行默认拒绝脱敏（P0-1）：
// 仅放行已知不含原始配置值的安全错误，阻断 TOML 语法、effort、mcp、permissions 等报错把
// 配置文件中的明文假密钥或原始值回显到终端与 scrollback。
func sanitizeConfigLoadErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	const (
		syntaxHint = "invalid TOML syntax; check ~/.config/minicode/config.toml and .minicode.toml"
		valueHint  = "failed to reload config: invalid configuration value; run minicode --help or check ~/.config/minicode/config.toml and .minicode.toml"
	)
	var (
		pe      toml.ParseError
		pep     *toml.ParseError
		isParse bool
		line    int
	)
	switch {
	case errors.As(err, &pe):
		isParse = true
		line = pe.Position.Line
		if line <= 0 {
			line = pe.Line
		}
	case errors.As(err, &pep) && pep != nil:
		isParse = true
		line = pep.Position.Line
		if line <= 0 {
			line = pep.Line
		}
	}
	raw := err.Error()
	if isParse || strings.Contains(raw, "toml: line ") || strings.Contains(raw, "toml: error:") {
		if line > 0 {
			return fmt.Errorf("failed to reload config (line %d): %s", line, syntaxHint)
		}
		return fmt.Errorf("failed to reload config: %s", syntaxHint)
	}
	clean := ui.SanitizeInline(raw)
	if safeMsg, ok := formatSafeConfigReloadError(clean); ok {
		return errors.New(safeMsg)
	}
	return errors.New(valueHint)
}

func formatSafeConfigReloadError(msg string) (string, bool) {
	switch {
	case msg == "default_provider is required when multiple providers are configured":
		return msg, true
	case strings.HasPrefix(msg, "missing API key for provider "):
		if m := safeMissingAPIKeyPattern.FindStringSubmatch(msg); len(m) == 4 {
			// 剥离 (model "...") 原始配置值，仅保留 provider 别名、环境变量名与 setup 指引。
			return fmt.Sprintf("missing API key for provider %q: set %s in your environment, run minicode setup, or configure [provider.%s] in ~/.config/minicode/config.toml", m[1], m[2], m[3]), true
		}
		if m := safeMissingAnthropicKeyPattern.FindStringSubmatch(msg); len(m) == 2 {
			// 自定义 anthropic 供应商未配 api_key_env 时同样剥离 (model "...")，保留默认凭据环境变量指引（P0-2）。
			return fmt.Sprintf("missing API key for provider %q: set ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN in your environment, run minicode setup, or configure [provider.%s] in ~/.config/minicode/config.toml", m[1], m[1]), true
		}
		return "", false
	case strings.HasPrefix(msg, "missing Anthropic credentials for provider "):
		if m := safeMissingAnthropicCredPattern.FindStringSubmatch(msg); len(m) == 2 {
			return fmt.Sprintf("missing API key for provider %q: set ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN in your environment, run minicode setup, or configure [provider.%s] in ~/.config/minicode/config.toml", m[1], m[1]), true
		}
		return "", false
	case strings.HasPrefix(msg, "unknown provider alias "):
		return msg, true
	case safeMissingProtocolPattern.MatchString(msg),
		safeEndpointPattern.MatchString(msg),
		safeBaseURLEnvPattern.MatchString(msg):
		return msg, true
	default:
		return "", false
	}
}

func buildActiveProviderModelItems(active config.ProviderChoice, curModel string, lang i18n.Lang) []ui.OptionItem {
	isZH := lang == i18n.LangZH
	msg := i18n.For(lang)

	seen := make(map[string]struct{}, len(active.Models)+1)
	ordered := make([]string, 0, len(active.Models)+1)
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" {
			return
		}
		if _, dup := seen[m]; dup {
			return
		}
		seen[m] = struct{}{}
		ordered = append(ordered, m)
	}

	if curModel != "" {
		add(curModel)
	}
	add(active.Model)
	for _, m := range active.Models {
		add(m)
	}

	items := make([]ui.OptionItem, 0, len(ordered)+1)
	for _, modelID := range ordered {
		isActive := curModel != "" && modelID == curModel
		if curModel == "" && modelID == active.Model {
			isActive = true
		}
		var descParts []string
		if active.Protocol != "" {
			descParts = append(descParts, active.Protocol)
		}
		switch {
		case modelID == active.Model:
			if isZH {
				descParts = append(descParts, "默认")
			} else {
				descParts = append(descParts, "default")
			}
		case isActive && !slices.Contains(active.Models, modelID):
			if isZH {
				descParts = append(descParts, "自定义")
			} else {
				descParts = append(descParts, "custom")
			}
		}
		if active.KeyReady {
			if isZH {
				descParts = append(descParts, "密钥就绪")
			} else {
				descParts = append(descParts, "key ready")
			}
		}
		items = append(items, ui.OptionItem{
			Value:       modelID,
			Label:       modelID,
			Description: strings.Join(descParts, " · "),
			Active:      isActive,
		})
	}

	// 列表末尾提供一键跳转 /provider 的动作项，保持 /model 与 /provider 职责清晰分离。
	items = append(items, ui.OptionItem{
		Value:       ui.OptionActionSwitchProvider,
		Label:       msg.PickerSwitchProviderLabel,
		Description: msg.PickerSwitchProviderDesc,
		Action:      ui.OptionActionSwitchProvider,
	})
	return items
}

func buildProviderOptionItems(choices []config.ProviderChoice, curModel string, lang i18n.Lang) []ui.OptionItem {
	isZH := lang == i18n.LangZH
	items := make([]ui.OptionItem, 0, len(choices))
	for _, c := range choices {
		modelName := c.Model
		if c.Active && curModel != "" {
			modelName = curModel
		}
		var descParts []string
		if modelName != "" {
			descParts = append(descParts, modelName)
		}
		if c.Protocol != "" {
			descParts = append(descParts, c.Protocol)
		}
		if c.Configured {
			if isZH {
				descParts = append(descParts, "已配置")
			} else {
				descParts = append(descParts, "configured")
			}
		}
		switch {
		case c.KeyReady:
			if isZH {
				descParts = append(descParts, "密钥就绪")
			} else {
				descParts = append(descParts, "key ready")
			}
		default:
			envHint := c.APIKeyEnv
			if envHint == "" && c.Protocol == "anthropic" {
				envHint = "ANTHROPIC_API_KEY"
			}
			if envHint != "" {
				if isZH {
					descParts = append(descParts, fmt.Sprintf("[缺失 %s]", envHint))
				} else {
					descParts = append(descParts, fmt.Sprintf("[missing %s]", envHint))
				}
			}
		}

		items = append(items, ui.OptionItem{
			Value:       c.Alias,
			Label:       c.Alias,
			Description: strings.Join(descParts, " · "),
			Active:      c.Active,
			Disabled:    !c.KeyReady,
		})
	}
	return items
}

func (h uiHost) listSessions(ctx context.Context) ([]ui.OptionItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h.sessionRoot == "" {
		return nil, errors.New("Session recording is disabled.")
	}
	rows, err := h.engine.ListSessions()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	curID := h.engine.SessionID()
	limit := min(20, len(rows))
	items := make([]ui.OptionItem, 0, limit)
	for _, row := range rows[:limit] {
		desc := fmt.Sprintf("%s · %d turns", row.StartedAt.Format("2006-01-02 15:04"), row.UserTurns)
		title := strings.TrimSpace(ui.SanitizeInline(row.Name))
		if title == "" {
			title = strings.TrimSpace(ui.SanitizeInline(row.Summary))
		}
		if title != "" {
			desc += " · " + ui.FitWidth(title, 48)
		}
		items = append(items, ui.OptionItem{
			Value:       row.ID,
			Label:       row.ID,
			Description: desc,
			Active:      curID != "" && row.ID == curID,
		})
	}
	return items, nil
}

// formatExitSummary 构造退出后紧接对话末尾的 1–2 行克制续聊提示；
// 未产生有效会话（sessionID 为空）或含控制字符的异常 ID 时返回空字符串，绝不伪造无法恢复的假命令（P1-1）。
func formatExitSummary(sessionID string, usage llm.Usage, lang i18n.Lang) string {
	if strings.TrimSpace(sessionID) == "" || ui.SanitizeInline(sessionID) != sessionID {
		return ""
	}
	msg := i18n.For(lang)
	header := msg.ExitResumeHeader
	if usage.Input > 0 || usage.Output > 0 {
		header = fmt.Sprintf(msg.ExitResumeHeaderUsageFmt, usage.Input, usage.Output)
	}
	arg := sessionID
	if !safeResumeIDPattern.MatchString(arg) {
		arg = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	return fmt.Sprintf("\n%s\n  minicode --resume %s\n", header, arg)
}

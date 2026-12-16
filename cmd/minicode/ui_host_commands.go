package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/ui"
)

var (
	safeResumeIDPattern        = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	safeMissingAPIKeyPattern   = regexp.MustCompile(`^missing API key for provider "([^"]+)" \(model ".*"\): set ([A-Za-z_][A-Za-z0-9_]*) in your environment or configure \[provider\.([^\]]+)\] in ~/.config/minicode/config\.toml$`)
	safeMissingProtocolPattern = regexp.MustCompile(`^\[provider\.[^\]]+\] missing protocol field \(supported: "anthropic", "openai-compat"\)$`)
	safeEndpointPattern        = regexp.MustCompile(`^\[provider\.[^\]]+\] endpoint must be an HTTP\(S\) URL without credentials, query or fragment$`)
	safeBaseURLEnvPattern      = regexp.MustCompile(`^\[provider\.[^\]]+\] base_url_env="[A-Za-z_][A-Za-z0-9_]*" is empty; set [A-Za-z_][A-Za-z0-9_]* in your environment or configure \[provider\.[^\]]+\] in ~/.config/minicode/config\.toml$`)
)

type uiHostLang struct {
	mu   sync.RWMutex
	lang i18n.Lang
}

func newUIHostLang(lang i18n.Lang) *uiHostLang {
	if lang == "" {
		lang = i18n.LangEN
	}
	return &uiHostLang{lang: lang}
}

func (l *uiHostLang) get() i18n.Lang {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.lang == "" {
		return i18n.LangEN
	}
	return l.lang
}

func (l *uiHostLang) set(lang i18n.Lang) {
	if lang == "" {
		return
	}
	l.mu.Lock()
	l.lang = lang
	l.mu.Unlock()
}

func (h uiHost) currentLang() i18n.Lang {
	if h.langState != nil {
		return h.langState.get()
	}
	if h.lang != "" {
		return h.lang
	}
	return i18n.LangEN
}

func (h uiHost) setLang(lang i18n.Lang) {
	if h.langState != nil {
		h.langState.set(lang)
	}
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

// listModels 实时读取配置并结合引擎当前活跃模型构造 /model 交互选择器候选清单。
// 严禁暴露明文密钥，仅显示所需环境变量名与是否就绪状态。
func (h uiHost) listModels(ctx context.Context) ([]ui.OptionItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	curCfg := h.engine.Config()
	curSel := curCfg.Selection
	curModel := strings.TrimSpace(h.engine.ModelName())

	// 清空 CLI --model 覆盖，使 ProviderChoices 展示各 provider 真实的默认模型，
	// 避免 --model <custom> 启动时把当前自定义模型误当成 provider 默认模型（P1-4）。
	overrides := h.overrides
	overrides.Model = ""
	cfg, err := loadCLIRuntime(io.Discard, h.base, overrides)
	if err != nil && curSel.Name != "" &&
		(err.Error() == "default_provider is required when multiple providers are configured" || strings.HasPrefix(err.Error(), "missing API key for provider ")) {
		overrides.Model = curSel.Name
		cfg, err = loadCLIRuntime(io.Discard, h.base, overrides)
	}
	if err != nil {
		return nil, sanitizeConfigLoadErr(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return buildModelOptionItems(cfg.ProviderChoices, curSel, curModel, h.currentLang()), nil
}

// sanitizeConfigLoadErr 对 /model 重载路径的所有配置解析与校验错误执行默认拒绝脱敏（P0-1）：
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
			// 剥离 (model "...") 原始配置值，仅保留 provider 别名与所需环境变量名指引。
			return fmt.Sprintf("missing API key for provider %q: set %s in your environment or configure [provider.%s] in ~/.config/minicode/config.toml", m[1], m[2], m[3]), true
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

func buildModelOptionItems(choices []config.ProviderChoice, curSel config.Selection, curModel string, lang i18n.Lang) []ui.OptionItem {
	type modelEntry struct {
		choice   config.ProviderChoice
		value    string
		isCustom bool
	}
	entries := make([]modelEntry, 0, len(choices)+1)
	matchedActive := false
	for _, c := range choices {
		isCurrentProvider := curSel.Name != "" && c.Alias == curSel.Name
		if isCurrentProvider {
			matchedActive = true
			if curModel != "" && curModel != c.Model {
				// 运行态已切到自定义模型：将自定义模型作为独立 Active 首项（Value 为真实模型名），
				// 同时保留原 provider 别名项在下方供用户随时切回默认模型（P1-4）。
				customChoice := c
				customChoice.Model = curModel
				customChoice.Active = true
				entries = append(entries, modelEntry{choice: customChoice, value: curModel, isCustom: true})

				c.Active = false
				entries = append(entries, modelEntry{choice: c, value: c.Alias})
				continue
			}
			c.Active = true
			if curModel != "" {
				c.Model = curModel
			}
			entries = append(entries, modelEntry{choice: c, value: c.Alias})
			continue
		}
		c.Active = false
		entries = append(entries, modelEntry{choice: c, value: c.Alias})
	}
	if !matchedActive && (curSel.Name != "" || curModel != "") {
		val := curModel
		if val == "" {
			val = curSel.Name
		}
		entries = append(entries, modelEntry{
			choice: config.ProviderChoice{
				Alias:    curSel.Name,
				Model:    curModel,
				Protocol: curSel.Protocol,
				KeyReady: true,
				Active:   true,
			},
			value:    val,
			isCustom: curModel != "",
		})
	}
	slices.SortFunc(entries, func(a, b modelEntry) int {
		if r := cmp.Compare(modelChoiceRank(a.choice), modelChoiceRank(b.choice)); r != 0 {
			return r
		}
		return cmp.Compare(a.choice.Alias, b.choice.Alias)
	})

	isZH := lang == i18n.LangZH
	items := make([]ui.OptionItem, 0, len(entries))
	for _, e := range entries {
		c := e.choice
		val := e.value
		if val == "" {
			val = c.Model
		}
		label := c.Alias
		if label != "" && c.Model != "" {
			label = c.Alias + " · " + c.Model
		} else if label == "" {
			label = c.Model
		}

		var descParts []string
		if c.Protocol != "" {
			descParts = append(descParts, c.Protocol)
		}
		if e.isCustom {
			if isZH {
				descParts = append(descParts, "自定义")
			} else {
				descParts = append(descParts, "custom")
			}
		} else if c.Configured {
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
		case c.APIKeyEnv != "":
			if isZH {
				descParts = append(descParts, fmt.Sprintf("[缺失 %s]", c.APIKeyEnv))
			} else {
				descParts = append(descParts, fmt.Sprintf("[missing %s]", c.APIKeyEnv))
			}
		}

		items = append(items, ui.OptionItem{
			Value:       val,
			Label:       label,
			Description: strings.Join(descParts, " · "),
			Active:      c.Active,
			Disabled:    !c.KeyReady,
		})
	}
	return items
}

func modelChoiceRank(c config.ProviderChoice) int {
	switch {
	case c.Active:
		return 0
	case c.Configured:
		return 1
	case c.KeyReady:
		return 2
	default:
		return 3
	}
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

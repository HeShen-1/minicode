package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/ui"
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
	cfg, err := loadCLIRuntime(io.Discard, h.base, h.overrides)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	curCfg := h.engine.Config()
	curSel := curCfg.Selection
	curModel := strings.TrimSpace(h.engine.ModelName())
	return buildModelOptionItems(cfg.ProviderChoices, curSel, curModel, h.currentLang()), nil
}

func buildModelOptionItems(choices []config.ProviderChoice, curSel config.Selection, curModel string, lang i18n.Lang) []ui.OptionItem {
	reconciled := make([]config.ProviderChoice, 0, len(choices)+1)
	matchedActive := false
	for _, c := range choices {
		c.Active = curSel.Name != "" && c.Alias == curSel.Name
		if c.Active {
			matchedActive = true
			if curModel != "" {
				c.Model = curModel
			}
		}
		reconciled = append(reconciled, c)
	}
	if !matchedActive && (curSel.Name != "" || curModel != "") {
		reconciled = append(reconciled, config.ProviderChoice{
			Alias:    curSel.Name,
			Model:    curModel,
			Protocol: curSel.Protocol,
			KeyReady: true,
			Active:   true,
		})
	}
	slices.SortFunc(reconciled, func(a, b config.ProviderChoice) int {
		if r := cmp.Compare(modelChoiceRank(a), modelChoiceRank(b)); r != 0 {
			return r
		}
		return cmp.Compare(a.Alias, b.Alias)
	})

	isZH := lang == i18n.LangZH
	items := make([]ui.OptionItem, 0, len(reconciled))
	for _, c := range reconciled {
		val := c.Alias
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
// 未产生有效会话（sessionID 为空）时返回空字符串，退出后不留任何多余输出。
func formatExitSummary(sessionID string, usage llm.Usage, lang i18n.Lang) string {
	id := strings.TrimSpace(ui.SanitizeInline(sessionID))
	if id == "" {
		return ""
	}
	msg := i18n.For(lang)
	header := msg.ExitResumeHeader
	if usage.Input > 0 || usage.Output > 0 {
		header = fmt.Sprintf(msg.ExitResumeHeaderUsageFmt, usage.Input, usage.Output)
	}
	arg := id
	if strings.ContainsAny(arg, " \t") {
		arg = fmt.Sprintf("%q", arg)
	}
	return fmt.Sprintf("\n%s\n  minicode --resume %s\n", header, arg)
}

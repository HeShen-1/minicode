package config

import (
	"cmp"
	"net/url"
	"os"
	"slices"
)

// ProviderChoice 暴露结构化可选 provider 候选清单，供宿主 /model 交互选择器消费。
// 密钥值永不进此结构，只暴露环境变量名与是否就绪状态。
type ProviderChoice struct {
	Alias      string // provider 别名（如 anthropic, glm, deepseek）
	Model      string // 该 provider 的默认/配置模型名（已 stripModelSuffix）
	Protocol   string // anthropic | openai-compat
	BaseURL    string // 已解析的端点（不暴露明文密钥）
	APIKeyEnv  string // 所需环境变量名（绝不放密钥值）
	KeyReady   bool   // APIKeyEnv == "" || os.Getenv(APIKeyEnv) != ""
	Configured bool   // 是否来自用户全局或受信任项目配置（而非仅内置 preset）
	Active     bool   // 是否为当前 Selection.Name
}

func buildProviderChoices(presets map[string]runtimeProvider, configured map[string]bool, active Selection) []ProviderChoice {
	choices := make([]ProviderChoice, 0, len(presets))
	for alias, spec := range presets {
		isActive := alias == active.Name
		model := stripModelSuffix(spec.Model)
		baseURL := resolveChoiceBaseURL(spec)
		if isActive {
			if active.Model != "" {
				model = active.Model
			}
			if active.BaseURL != "" {
				baseURL = active.BaseURL
			}
		} else if model == "" {
			model = Model()
		}
		choices = append(choices, ProviderChoice{
			Alias:      alias,
			Model:      model,
			Protocol:   spec.Protocol,
			BaseURL:    baseURL,
			APIKeyEnv:  spec.APIKeyEnv,
			KeyReady:   spec.APIKeyEnv == "" || os.Getenv(spec.APIKeyEnv) != "",
			Configured: configured[alias],
			Active:     isActive,
		})
	}
	slices.SortFunc(choices, func(a, b ProviderChoice) int {
		if r := cmp.Compare(providerChoiceRank(a), providerChoiceRank(b)); r != 0 {
			return r
		}
		return cmp.Compare(a.Alias, b.Alias)
	})
	return choices
}

// providerChoiceRank 决定 /model 选择器的展示优先级:
// Active(0) → 用户显式 Configured(1) → KeyReady 的内置 preset(2) → 其余内置 preset(3)。
func providerChoiceRank(c ProviderChoice) int {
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

func resolveChoiceBaseURL(spec runtimeProvider) string {
	if spec.BaseURLEnv != "" {
		return redactChoiceEndpoint(os.Getenv(spec.BaseURLEnv))
	}
	baseURL := spec.BaseURL
	if spec.Protocol == "anthropic" && baseURL == "" {
		baseURL = os.Getenv("ANTHROPIC_BASE_URL")
		if baseURL == "" {
			baseURL = "https://api.anthropic.com"
		}
	}
	return redactChoiceEndpoint(baseURL)
}

func redactChoiceEndpoint(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" {
		return raw
	}
	// 非活跃 provider 未经 validEndpoint 校验，剥离凭据与查询串以防选择器暴露敏感信息。
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

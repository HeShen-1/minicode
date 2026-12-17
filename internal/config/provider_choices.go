package config

import (
	"cmp"
	"os"
	"slices"
)

// ProviderChoice 暴露结构化可选 provider 候选清单，供宿主 /model 交互选择器消费。
// 密钥值永不进此结构，只暴露环境变量名与是否就绪状态。
type ProviderChoice struct {
	Alias      string   // provider 别名（如 anthropic, glm, deepseek）
	Model      string   // 该 provider 的默认/配置模型名（已 stripModelSuffix）
	Models     []string // 该供应商可用的去重有序模型列表
	Protocol   string   // anthropic | openai-compat
	BaseURL    string   // 已解析的端点（不暴露明文密钥）
	APIKeyEnv  string   // 所需环境变量名（绝不放密钥值）
	KeyReady   bool     // 指定 APIKeyEnv 非空，或未指定时（anthropic 需 ANTHROPIC_API_KEY/ANTHROPIC_AUTH_TOKEN；openai-compat 匿名后端就绪）
	Configured bool     // 是否来自用户全局或受信任项目配置（而非仅内置 preset）
	Active     bool     // 是否为当前 Selection.Name
}

func buildProviderChoices(presets map[string]runtimeProvider, configured map[string]bool, active Selection) []ProviderChoice {
	choices := make([]ProviderChoice, 0, len(presets))
	for alias, spec := range presets {
		// 用户已显式配置至少一个 provider 且未显式配置/激活内置 default 时，
		// 跳过内置 default，避免选择器与已配置 provider 重复展示同一模型。
		if alias == defaultProviderName && len(configured) > 0 && active.Name != defaultProviderName && !configured[defaultProviderName] {
			continue
		}
		isActive := alias == active.Name
		model := normalizeModelID(spec.Model)
		baseURL := resolveChoiceBaseURL(spec)
		activeModel := ""
		if isActive {
			if normActive := normalizeModelID(active.Model); normActive != "" {
				model = normActive
				activeModel = normActive
			}
			if active.BaseURL != "" && validEndpoint(active.BaseURL) {
				baseURL = active.BaseURL
			}
		} else if model == "" {
			model = normalizeModelID(Model())
		}
		keyReady := spec.APIKeyEnv == "" || os.Getenv(spec.APIKeyEnv) != ""
		if spec.Protocol == "anthropic" && spec.APIKeyEnv == "" {
			// 自定义或内置 anthropic 供应商未显式配置 api_key_env 时，运行时依赖默认环境凭据。
			keyReady = os.Getenv("ANTHROPIC_API_KEY") != "" || os.Getenv("ANTHROPIC_AUTH_TOKEN") != ""
		}
		choices = append(choices, ProviderChoice{
			Alias:      alias,
			Model:      model,
			Models:     buildProviderModels(alias, baseURL, spec, activeModel),
			Protocol:   spec.Protocol,
			BaseURL:    baseURL,
			APIKeyEnv:  spec.APIKeyEnv,
			KeyReady:   keyReady,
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
	var baseURL string
	if spec.BaseURLEnv != "" {
		baseURL = os.Getenv(spec.BaseURLEnv)
	} else {
		baseURL = spec.BaseURL
		if spec.Protocol == "anthropic" && baseURL == "" {
			baseURL = os.Getenv("ANTHROPIC_BASE_URL")
			if baseURL == "" {
				baseURL = "https://api.anthropic.com"
			}
		}
	}
	// 非活跃候选的环境变量未经 LoadRuntime 活跃校验，所有写入 ProviderChoice.BaseURL 的地址
	// 必须通过 validEndpoint，否则一律置空，避免泄漏误填密钥或含凭据/查询串的 URL。
	if !validEndpoint(baseURL) {
		return ""
	}
	return baseURL
}

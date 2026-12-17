package config

import (
	"net/url"
	"slices"
	"strings"
)

// normalizeModelID 清理模型名空白并剥离 "[1M]" 等客户端后缀，确保去重与发往 API 口径一致。
func normalizeModelID(raw string) string {
	return strings.TrimSpace(stripModelSuffix(strings.TrimSpace(raw)))
}

// normalizeModelList 归一化、过滤空串并保序去重配置中的 models 列表。
func normalizeModelList(models []string) []string {
	if len(models) == 0 {
		return nil
	}
	out := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, raw := range models {
		id := normalizeModelID(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// buildProviderModels 按优先级构造某供应商去重有序的可用模型列表：
// 1. 当前活跃模型（仅当该 provider 活跃且 activeModel 非空）
// 2. 该 provider 配置的默认 model
// 3. 该 provider 配置的 models = [...]
// 4. 按端点 host 或别名推断的内置常用模型目录（仅补充，不覆盖用户显式配置）
// 若上述全为空则兜底 Model()。
func buildProviderModels(alias, baseURL string, spec runtimeProvider, activeModel string) []string {
	var out []string
	seen := make(map[string]struct{}, 8)
	add := func(raw string) {
		id := normalizeModelID(raw)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}

	add(activeModel)
	add(spec.Model)
	for _, m := range spec.Models {
		add(m)
	}
	for _, m := range builtinModelsForProvider(alias, baseURL) {
		add(m)
	}
	if len(out) == 0 {
		add(Model())
	}
	return out
}

// builtinModelsForProvider 根据已解析端点域名（优先）或 provider 别名推断常用模型目录。
// 域名优先可正确识别挂在 anthropic 别名下的智谱兼容端点（open.bigmodel.cn/api/anthropic）。
func builtinModelsForProvider(alias, baseURL string) []string {
	host := endpointHost(baseURL)
	switch {
	case hostMatchesDomain(host, "bigmodel.cn"):
		return []string{"glm-5.4", "glm-5.3-flash", "glm-4.7", "glm-4.6", "glm-4.5-air"}
	case hostMatchesDomain(host, "api.anthropic.com"):
		return []string{"claude-sonnet-4-6", "claude-opus-4-6", "claude-haiku-4-5"}
	case hostMatchesDomain(host, "api.openai.com"):
		return []string{"gpt-5.4", "gpt-5", "gpt-4.1", "o4-mini"}
	case hostMatchesDomain(host, "deepseek.com"):
		return []string{"deepseek-chat", "deepseek-reasoner"}
	case hostMatchesDomain(host, "openrouter.ai"):
		return []string{"anthropic/claude-sonnet-4.6", "openai/gpt-5", "google/gemini-2.5-pro", "deepseek/deepseek-r1"}
	}

	switch strings.ToLower(strings.TrimSpace(alias)) {
	case "glm":
		return []string{"glm-5.4", "glm-5.3-flash", "glm-4.7", "glm-4.6", "glm-4.5-air"}
	case "anthropic":
		return []string{"claude-sonnet-4-6", "claude-opus-4-6", "claude-haiku-4-5"}
	case "openai":
		return []string{"gpt-5.4", "gpt-5", "gpt-4.1", "o4-mini"}
	case "deepseek":
		return []string{"deepseek-chat", "deepseek-reasoner"}
	case "openrouter":
		return []string{"anthropic/claude-sonnet-4.6", "openai/gpt-5", "google/gemini-2.5-pro", "deepseek/deepseek-r1"}
	default:
		return nil
	}
}

func endpointHost(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func hostMatchesDomain(host, domain string) bool {
	return host != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// ActiveProviderChoice 返回当前活跃 Selection.Name 对应的 ProviderChoice（深拷贝 Models）。
func (c RuntimeConfig) ActiveProviderChoice() (ProviderChoice, bool) {
	if c.Selection.Name == "" {
		return ProviderChoice{}, false
	}
	for _, ch := range c.ProviderChoices {
		if ch.Alias == c.Selection.Name {
			ch.Models = slices.Clone(ch.Models)
			return ch, true
		}
	}
	return ProviderChoice{}, false
}

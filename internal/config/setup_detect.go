package config

import (
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// DetectedProvider 描述自动发现的已有供应商配置或环境就绪候选项（绝不包含密钥明文）。
type DetectedProvider struct {
	Name      string
	Protocol  string
	BaseURL   string
	APIKeyEnv string
	Model     string
	Source    string // "global"、"project" 或 "env"
	EnvSet    bool
}

// DetectedSetup 汇总本机已有全局配置、受信任项目配置与当前进程环境变量状态。
type DetectedSetup struct {
	GlobalConfigPath   string
	GlobalConfigExists bool
	Language           string
	DefaultProvider    string
	Providers          []DetectedProvider
	EnvVarsSet         []string
}

var setupKnownEnvVars = []string{
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_AUTH_TOKEN",
	"OPENAI_API_KEY",
	"DEEPSEEK_API_KEY",
	"GLM_API_KEY",
	"OPENROUTER_API_KEY",
}

// DetectExistingSetup 只读扫描全局配置、受信任项目 .minicode.toml 与进程环境变量名状态。
// 未受信任的项目绝不导入任何端点或供应商配置，且任何路径均不存储或暴露密钥明文。
func DetectExistingSetup(base string) DetectedSetup {
	var out DetectedSetup
	presets := providerPresets()
	byName := make(map[string]DetectedProvider)
	envSet := make(map[string]bool)

	if globalPath, err := GlobalConfigPath(); err == nil {
		out.GlobalConfigPath = globalPath
		if _, statErr := os.Lstat(globalPath); statErr == nil {
			out.GlobalConfigExists = true
		}
		detectFromLayer(globalPath, "global", presets, byName, &out)
	}

	if isTrustedProject(base) {
		if canon, err := CanonicalProject(base); err == nil {
			detectFromLayer(filepath.Join(canon, configFileName), "project", presets, byName, &out)
		}
	}

	detectFromEnv(presets, byName, envSet)

	for _, name := range setupKnownEnvVars {
		if os.Getenv(name) != "" {
			envSet[name] = true
		}
	}
	for name, dp := range byName {
		if dp.APIKeyEnv != "" && os.Getenv(dp.APIKeyEnv) != "" {
			dp.EnvSet = true
			envSet[dp.APIKeyEnv] = true
			byName[name] = dp
		}
	}

	out.Providers = sortDetectedProviders(byName, out.DefaultProvider)
	out.EnvVarsSet = slices.Sorted(maps.Keys(envSet))
	return out
}

func isTrustedProject(base string) bool {
	if strings.TrimSpace(base) == "" {
		return false
	}
	canon, err := CanonicalProject(base)
	if err != nil {
		return false
	}
	store, err := UserTrustStore()
	if err != nil {
		return false
	}
	paths, err := store.Projects()
	if err != nil {
		return false
	}
	return slices.Contains(paths, canon)
}

func detectFromLayer(path, source string, presets map[string]runtimeProvider, byName map[string]DetectedProvider, out *DetectedSetup) {
	file := runtimeFile{WebFetch: defaultWebFetch()}
	var cfg RuntimeConfig
	md, _, err := cfg.readLayer(path, &file)
	if err != nil || md == nil {
		return
	}
	if source == "global" && md.IsDefined("language") && (file.Language == "en" || file.Language == "zh") {
		out.Language = file.Language
	}
	if file.DefaultProvider != "" && (source == "global" || out.DefaultProvider == "") {
		out.DefaultProvider = file.DefaultProvider
	}

	topModel := stripModelSuffix(strings.TrimSpace(file.Model))
	_, topModelIsAlias := presets[topModel]

	for _, name := range slices.Sorted(maps.Keys(file.Providers)) {
		src := file.Providers[name]
		layerProvider(presets, name, src)
		dp := detectedFromSpec(name, presets[name], source)
		if topModel != "" && !topModelIsAlias && src.Model == "" &&
			(name == file.DefaultProvider || (file.DefaultProvider == "" && len(file.Providers) == 1)) {
			dp.Model = topModel
		}
		byName[name] = dp
	}

	if len(file.Providers) > 0 {
		return
	}
	alias := file.DefaultProvider
	if alias == "" && topModelIsAlias {
		alias = topModel
	}
	if alias == "" || alias == defaultProviderName {
		return
	}
	if spec, ok := presets[alias]; ok {
		dp := detectedFromSpec(alias, spec, source)
		if topModel != "" && !topModelIsAlias {
			dp.Model = topModel
		}
		byName[alias] = dp
	}
}

func detectedFromSpec(name string, spec runtimeProvider, source string) DetectedProvider {
	baseURL := strings.TrimSpace(spec.BaseURL)
	if baseURL == "" && spec.BaseURLEnv != "" {
		if candidate := strings.TrimSpace(os.Getenv(spec.BaseURLEnv)); validEndpoint(candidate) && !strings.Contains(candidate, "#") {
			baseURL = candidate
		}
	}
	if spec.Protocol == "anthropic" && baseURL == "" {
		if candidate := strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL")); validEndpoint(candidate) && !strings.Contains(candidate, "#") {
			baseURL = candidate
		} else {
			baseURL = "https://api.anthropic.com"
		}
	}
	return DetectedProvider{
		Name:      name,
		Protocol:  spec.Protocol,
		BaseURL:   baseURL,
		APIKeyEnv: spec.APIKeyEnv,
		Model:     stripModelSuffix(strings.TrimSpace(spec.Model)),
		Source:    source,
		EnvSet:    spec.APIKeyEnv != "" && os.Getenv(spec.APIKeyEnv) != "",
	}
}

func detectFromEnv(presets map[string]runtimeProvider, byName map[string]DetectedProvider, envSet map[string]bool) {
	// 优先识别 ANTHROPIC_BASE_URL + ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY 组合（如代理或中转网关）。
	envBase := strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL"))
	anthKey := ""
	switch {
	case os.Getenv("ANTHROPIC_AUTH_TOKEN") != "":
		anthKey = "ANTHROPIC_AUTH_TOKEN"
	case os.Getenv("ANTHROPIC_API_KEY") != "":
		anthKey = "ANTHROPIC_API_KEY"
	}
	if envBase != "" && validEndpoint(envBase) && !strings.Contains(envBase, "#") && anthKey != "" {
		envSet[anthKey] = true
		model := stripModelSuffix(strings.TrimSpace(os.Getenv("ANTHROPIC_MODEL")))
		if model == "" {
			model = presets["anthropic"].Model
		}
		cand := DetectedProvider{
			Name:      "anthropic",
			Protocol:  "anthropic",
			BaseURL:   envBase,
			APIKeyEnv: anthKey,
			Model:     model,
			Source:    "env",
			EnvSet:    true,
		}
		if existing, exists := byName["anthropic"]; !exists {
			byName["anthropic"] = cand
		} else if existing.BaseURL != envBase || existing.APIKeyEnv != anthKey {
			cand.Name = "env"
			if _, envExists := byName["env"]; !envExists {
				byName["env"] = cand
			}
		}
	}

	// 其余内置预设若当前环境已有对应 APIKeyEnv，则作为环境就绪候选项置前展示。
	for _, p := range BuiltinPresets() {
		if p.Custom {
			continue
		}
		if _, exists := byName[p.Name]; exists {
			continue
		}
		keyEnv := p.APIKeyEnv
		if p.Name == "anthropic" && os.Getenv(keyEnv) == "" && os.Getenv("ANTHROPIC_AUTH_TOKEN") != "" {
			keyEnv = "ANTHROPIC_AUTH_TOKEN"
		}
		if keyEnv != "" && os.Getenv(keyEnv) != "" {
			envSet[keyEnv] = true
			byName[p.Name] = DetectedProvider{
				Name:      p.Name,
				Protocol:  p.Protocol,
				BaseURL:   p.BaseURL,
				APIKeyEnv: keyEnv,
				Model:     p.Model,
				Source:    "env",
				EnvSet:    true,
			}
		}
	}
}

func sortDetectedProviders(byName map[string]DetectedProvider, defaultName string) []DetectedProvider {
	if len(byName) == 0 {
		return nil
	}
	list := make([]DetectedProvider, 0, len(byName))
	for _, dp := range byName {
		list = append(list, dp)
	}
	rank := func(dp DetectedProvider) int {
		if defaultName != "" && dp.Name == defaultName {
			return 0
		}
		switch dp.Source {
		case "global":
			return 1
		case "project":
			return 2
		default:
			return 3
		}
	}
	slices.SortFunc(list, func(a, b DetectedProvider) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return list
}

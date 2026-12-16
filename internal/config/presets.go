package config

// PresetInfo describes a provider option for setup. Custom templates require an alias and provider details.
type PresetInfo struct {
	Name      string
	Protocol  string
	BaseURL   string
	APIKeyEnv string
	Model     string
	Custom    bool
}

// BuiltinPresets returns the setup menu in display order, including the custom templates.
func BuiltinPresets() []PresetInfo {
	runtime := providerPresets()
	opts := make([]PresetInfo, 0, 7)
	for _, name := range []string{"anthropic", "openai", "deepseek", "glm", "openrouter"} {
		p := runtime[name]
		opts = append(opts, PresetInfo{
			Name: name, Protocol: p.Protocol, BaseURL: p.BaseURL, APIKeyEnv: p.APIKeyEnv, Model: p.Model,
		})
	}
	return append(opts,
		PresetInfo{Name: "custom-openai", Protocol: "openai-compat", Custom: true},
		PresetInfo{Name: "custom-anthropic", Protocol: "anthropic", Custom: true},
	)
}

// FindPreset looks up a setup option by its exact name.
func FindPreset(name string) (PresetInfo, bool) {
	for _, p := range BuiltinPresets() {
		if p.Name == name {
			return p, true
		}
	}
	return PresetInfo{}, false
}

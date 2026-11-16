package llm

import "fmt"

// NewProvider 是协议 → 适配器的唯一工厂(#15):
// provider 名由 toml 决定,但真正决定适配器的是 protocol;
// 当前仅 anthropic 协议,GLM 中转是它的一个实例。
// baseURL 为空 = SDK 默认(env ANTHROPIC_BASE_URL,与今日构造逐字节一致);
// 非空 = 显式指定(多中转/本地网关)。密钥仍走环境,适配器永不落盘。
func NewProvider(protocol, model, baseURL string) (LanguageModel, error) {
	switch protocol {
	case "anthropic":
		if baseURL == "" {
			return NewAnthropic(model), nil
		}
		return NewAnthropicWithBaseURL(model, baseURL), nil
	case "":
		return nil, fmt.Errorf("provider protocol 为空:配置必须写 protocol(当前仅支持 \"anthropic\")")
	default:
		return nil, fmt.Errorf("未知 provider protocol %q(当前仅支持 \"anthropic\")", protocol)
	}
}

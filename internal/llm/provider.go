package llm

import (
	"fmt"
	"os"
)

// NewProvider 是协议 → 适配器的唯一工厂(#15/#18):
// provider 名由 toml 决定,但真正决定适配器的是 protocol;
// anthropic(GLM 中转)与 openai-compat(DeepSeek/Qwen/ollama/任意中转)两个协议,
// 不再加更多原生协议(#9 决议)。baseURL 为空:anthropic = SDK 默认,
// openai-compat = 显式报错(端点只能来自配置,不硬编码任何端点)。
// apiKeyEnv 是密钥环境变量名(base_url_env 同款模式):值启动时从环境解析,
// 适配器永不落盘;名字为空 = 匿名后端(ollama)。
func NewProvider(protocol, model, baseURL, apiKeyEnv string) (LanguageModel, error) {
	switch protocol {
	case "anthropic":
		if baseURL == "" {
			return NewAnthropic(model), nil
		}
		return NewAnthropicWithBaseURL(model, baseURL), nil
	case "openai-compat":
		if baseURL == "" {
			return nil, fmt.Errorf("openai-compat 必须配 base_url_env(端点只能来自配置,不硬编码任何端点)")
		}
		if apiKeyEnv != "" && os.Getenv(apiKeyEnv) == "" {
			return nil, fmt.Errorf("openai-compat 的 api_key_env=%q 指向的环境变量为空", apiKeyEnv)
		}
		return NewOpenAICompat(model, baseURL, apiKeyEnv), nil
	case "":
		return nil, fmt.Errorf("provider protocol 为空:配置必须写 protocol(支持 \"anthropic\" / \"openai-compat\")")
	default:
		return nil, fmt.Errorf("未知 provider protocol %q(支持 \"anthropic\" / \"openai-compat\")", protocol)
	}
}

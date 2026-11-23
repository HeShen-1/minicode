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
//
// 重试(#63)在这里统一套上:裸适配器不带重试,工厂缺省重试 DefaultRetries 次,
// WithRetries(0) 关闭——两条协议只有这一处策略,不会各长一套。
func NewProvider(protocol, model, baseURL, apiKeyEnv string, opts ...ProviderOption) (LanguageModel, error) {
	settings := providerSettings{retries: DefaultRetries}
	for _, opt := range opts {
		opt(&settings)
	}
	if settings.retries < 0 {
		return nil, fmt.Errorf("模型重试次数不能为负( got %d)", settings.retries)
	}
	bare, err := newBareProvider(protocol, model, baseURL, apiKeyEnv)
	if err != nil {
		return nil, err
	}
	if settings.retries == 0 {
		return bare, nil
	}
	return &retried{inner: bare, policy: RetryPolicy{Max: settings.retries}}, nil
}

// newBareProvider 造不带重试的裸适配器(适配器自身的测试走这里的行为)。
func newBareProvider(protocol, model, baseURL, apiKeyEnv string) (LanguageModel, error) {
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

// ProviderOption 调整 NewProvider 的装配;不传 = 产品缺省。
type ProviderOption func(*providerSettings)

type providerSettings struct {
	retries int
}

// WithRetries 覆盖重试次数(不含首次):0 = 不重试,负值由 NewProvider 报错。
func WithRetries(n int) ProviderOption {
	return func(s *providerSettings) { s.retries = n }
}

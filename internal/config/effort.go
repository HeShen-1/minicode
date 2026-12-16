package config

import (
	"fmt"
	"os"
	"strings"
)

// ValidEfforts effort 档位(#33):off=关 thinking;强度五档
// low/medium/high/xhigh/max = 思考程度 1024/2048/3072/6144/12288(内部映射到
// 协议层的 thinking_budget——那只是表达"想多久"的形状,不是用户预算)。
// effort 不改 max_tokens、不改上下文窗口:上下文永远是模型支持的最大值。
var ValidEfforts = []string{"off", "low", "medium", "high", "xhigh", "max"}

// ParseEffort 校验并规范化 effort 档位:大小写无关,空白按 "off" 处理;
// 非法值点名报错并列出合法集合。
func ParseEffort(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "off", nil
	}
	for _, v := range ValidEfforts {
		if strings.EqualFold(v, trimmed) {
			return v, nil
		}
	}
	return "", fmt.Errorf("effort %q 非法(合法: %s)", raw, strings.Join(ValidEfforts, "|"))
}

// effortOpts effort → Anthropic Generate 逃生舱参数(#33 /effort)。
func effortOpts(level string) map[string]any {
	// 只表达思考程度:不再写 max_tokens。生成上限与上下文窗口由模型/配置决定,
	// 与 effort 无关。thinking_budget 是协议用来表达程度的内部形状,不是预算口径。
	switch level {
	case "low":
		return map[string]any{"thinking": true, "thinking_budget": 1024}
	case "medium":
		return map[string]any{"thinking": true, "thinking_budget": 2048}
	case "high":
		return map[string]any{"thinking": true, "thinking_budget": 3072}
	case "xhigh":
		return map[string]any{"thinking": true, "thinking_budget": 6144}
	case "max":
		return map[string]any{"thinking": true, "thinking_budget": 12288}
	}
	return nil // off/未知:显式关(不写 = anthropic 默认关,#4 纪律)
}

// LoadEffort 读 [无段] effort 键(#33);非法值点名报错。
func LoadEffort() (string, error) {
	fc, err := loadFile()
	if err != nil {
		return "off", err
	}
	return ParseEffort(fc.Effort)
}

// EffortOptsFor 档位 → Anthropic opts(REPL /effort 热切用,#33)。
func EffortOptsFor(level string) map[string]any { return effortOpts(level) }

// EffortOptsForProtocol 按协议把 effort 档位映射成 LanguageModel.Generate 逃生舱参数:
//   - off / 空 / 未知 → nil(不改默认行为)
//   - anthropic → thinking + thinking_budget(绝不写 max_tokens)
//   - openai-compat → 标准 reasoning_effort(low/medium/high;xhigh/max 收敛到 high,绝不写 max_tokens)
func EffortOptsForProtocol(protocol, level string) map[string]any {
	lvl, err := ParseEffort(level)
	if err != nil || lvl == "off" {
		return nil
	}
	switch protocol {
	case "anthropic":
		return EffortOptsFor(lvl)
	case "openai-compat":
		switch lvl {
		case "low":
			return map[string]any{"reasoning_effort": "low"}
		case "medium":
			return map[string]any{"reasoning_effort": "medium"}
		case "high", "xhigh", "max":
			return map[string]any{"reasoning_effort": "high"}
		}
	}
	return nil
}

// GenerateOpts 是发给 LanguageModel.Generate 的逃生舱参数(#18)。
// 默认 nil = 全默认(anthropic 适配器里 GLM thinking 显式关);
// MINI_AGENT_THINKING=1/on/true/yes 时显式开 thinking(吃 max_tokens 与延迟,想清楚再开)。
func GenerateOpts() map[string]any {
	if lvl, err := LoadEffort(); err == nil && lvl != "off" {
		return effortOpts(lvl)
	}
	switch strings.ToLower(os.Getenv("MINI_AGENT_THINKING")) {
	case "1", "true", "on", "yes":
		return map[string]any{"thinking": true}
	default:
		return nil
	}
}

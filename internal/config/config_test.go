package config

import (
	"testing"
)

// 无 .mini-agent.toml 时,Load 必须复刻今日行为(#15 验收:行为逐字节一致):
// 内置 default provider、anthropic 协议、模型走 env 兜底链、BaseURL 留空(SDK 默认)。
func TestLoadNoTomlKeepsLegacyBehavior(t *testing.T) {
	t.Setenv("MINI_AGENT_DIR", t.TempDir())
	t.Setenv("MINI_AGENT_MODEL", "")
	t.Setenv("ANTHROPIC_MODEL", "") // 防外部 shell 的 env 污染默认值断言

	sel, err := Load()
	if err != nil {
		t.Fatalf("无 toml 时 Load 不应报错, got %v", err)
	}
	if sel.Name != "default" || sel.Protocol != "anthropic" {
		t.Fatalf("want 内置 default/anthropic, got name=%q protocol=%q", sel.Name, sel.Protocol)
	}
	if sel.Model != "glm-5.3-flash" {
		t.Fatalf("want 默认模型 glm-5.3-flash, got %q", sel.Model)
	}
	if sel.BaseURL != "" {
		t.Fatalf("want BaseURL 留空(SDK 默认), got %q", sel.BaseURL)
	}
}

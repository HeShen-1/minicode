package config

import (
	"os"
	"path/filepath"
	"testing"
)

// writeToml 在隔离工作目录里落一份配置,返回目录路径。
// 每个测试独立 t.TempDir + t.Setenv,互不污染。
func writeToml(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, ".mini-agent.toml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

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

// 无 toml 时 env 兜底链不变:MINI_AGENT_MODEL 依旧生效(#15 验收:env 兜底不变)。
func TestLoadNoTomlEnvFallbackStillWorks(t *testing.T) {
	t.Setenv("MINI_AGENT_DIR", t.TempDir())
	t.Setenv("MINI_AGENT_MODEL", "glm-5.3-air")
	t.Setenv("ANTHROPIC_MODEL", "")

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Model != "glm-5.3-air" {
		t.Fatalf("want env 兜底模型 glm-5.3-air, got %q", sel.Model)
	}
}

// default_provider 按名字选中后端:两个 provider,选 b(证明按名字路由,不是碰 map 顺序)。
func TestLoadTomlSelectsProviderByName(t *testing.T) {
	writeToml(t, `
default_provider = "b"

[provider.a]
protocol = "anthropic"
model = "model-a"

[provider.b]
protocol = "anthropic"
model = "model-b"
`)

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Name != "b" || sel.Model != "model-b" {
		t.Fatalf("want name=b model=model-b, got name=%q model=%q", sel.Name, sel.Model)
	}
}

// toml 显式 model 优先于 env(env 是兜底,不是覆盖:#15「env 与 secret.env 兜底不变」)。
func TestLoadTomlModelOverridesEnv(t *testing.T) {
	writeToml(t, `
default_provider = "glm"

[provider.glm]
protocol = "anthropic"
model = "glm-5.3-air"
`)
	t.Setenv("MINI_AGENT_MODEL", "from-env")

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Model != "glm-5.3-air" {
		t.Fatalf("want toml model 胜出 glm-5.3-air, got %q", sel.Model)
	}
}

// toml 未写 model 时回落 env 链(兜底不变);[1M] 类客户端后缀照旧剥掉。
func TestLoadTomlModelFallsBackToEnvAndStripsSuffix(t *testing.T) {
	writeToml(t, `
default_provider = "glm"

[provider.glm]
protocol = "anthropic"
model = "glm-5.3-flash[1M]"
`)
	t.Setenv("MINI_AGENT_MODEL", "ignored-because-toml-set")

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Model != "glm-5.3-flash" {
		t.Fatalf("want 后缀已剥 glm-5.3-flash, got %q", sel.Model)
	}
}

// base_url_env 只存环境变量名,值启动时从环境解析(密钥不落盘)。
func TestLoadTomlResolvesBaseURLFromEnv(t *testing.T) {
	writeToml(t, `
default_provider = "glm"

[provider.glm]
protocol = "anthropic"
base_url_env = "GLM_BASE_URL"
model = "glm-5.3-flash"
`)
	t.Setenv("GLM_BASE_URL", "https://example.invalid/v1")

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.BaseURLEnv != "GLM_BASE_URL" || sel.BaseURL != "https://example.invalid/v1" {
		t.Fatalf("want env 名+值都解析, got env=%q url=%q", sel.BaseURLEnv, sel.BaseURL)
	}
}

// 单 provider 未写 default_provider → 安全默认用它(无歧义,不静默吞)。
func TestLoadTomlSingleProviderImpliesDefault(t *testing.T) {
	writeToml(t, `
[provider.solo]
protocol = "anthropic"
model = "solo-model"
`)

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Name != "solo" || sel.Model != "solo-model" {
		t.Fatalf("want solo/solo-model, got name=%q model=%q", sel.Name, sel.Model)
	}
}

// 空 toml(零 provider)→ 与无 toml 等价:内置 default(安全默认)。
func TestLoadTomlEmptyFileIsBuiltinDefault(t *testing.T) {
	writeToml(t, "")

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Name != "default" || sel.Protocol != "anthropic" || sel.Model != "glm-5.3-flash" {
		t.Fatalf("want 内置 default, got %+v", sel)
	}
}

// default_provider 指向内置 "default" 名字且无显式段 → 内置 GLM/anthropic 恒可解析。
func TestLoadTomlDefaultNameWithoutSectionUsesBuiltin(t *testing.T) {
	writeToml(t, `
default_provider = "default"

[provider.other]
protocol = "anthropic"
model = "other-model"
`)

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Name != "default" || sel.Protocol != "anthropic" || sel.Model != "glm-5.3-flash" {
		t.Fatalf("want 内置 default, got %+v", sel)
	}
}

// 显式 [provider.default] 覆盖内置行为(同名可自定义)。
func TestLoadTomlExplicitDefaultSectionOverridesBuiltin(t *testing.T) {
	writeToml(t, `
default_provider = "default"

[provider.default]
protocol = "anthropic"
model = "custom-default"
`)

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Name != "default" || sel.Model != "custom-default" {
		t.Fatalf("want 显式段覆盖内置, got name=%q model=%q", sel.Name, sel.Model)
	}
}

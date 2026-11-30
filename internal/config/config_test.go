package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/permission"
)

// writeToml 在隔离工作目录里落一份配置,返回目录路径。
// 每个测试独立 t.TempDir + t.Setenv,互不污染。
// 模型 env 一律清空:Model() 的兜底链会读外部 shell 的 ANTHROPIC_MODEL
// (本机设了 glm-5.4),不断言「内置默认」的测试会被它带偏。
func writeToml(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	t.Setenv("MINI_AGENT_MODEL", "")
	t.Setenv("ANTHROPIC_MODEL", "")
	if err := os.WriteFile(filepath.Join(dir, ".minicode.toml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// 无 .minicode.toml 时,Load 必须复刻今日行为(#15 验收:行为逐字节一致):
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

// ===== 未知字段 / 缺段:显式报错或安全默认,绝不静默吞 =====

// 未知字段(拼写错误的 model、想混进来的 api_key)→ 显式报错并列出字段名。
// 顺带钉死密钥不落盘:toml 里根本不存在 api_key 这个合法字段。
func TestLoadTomlUnknownFieldErrors(t *testing.T) {
	for name, content := range map[string]string{
		"顶层未知字段": `
default_provider = "glm"
compact_model = "typo-or-future-field"

[provider.glm]
protocol = "anthropic"
`,
		"provider 内未知字段": `
[provider.glm]
protocol = "anthropic"
api_key = "sk-should-never-live-here"
`,
	} {
		t.Run(name, func(t *testing.T) {
			writeToml(t, content)
			_, err := Load()
			if err == nil {
				t.Fatalf("未知字段必须显式报错,却静默通过了")
			}
			for _, want := range []string{".minicode.toml", "未知配置字段"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("报错要包含 %q(定位到文件), got %v", want, err)
				}
			}
		})
	}
}

// [provider.<name>] 缺 protocol → 显式报错,不给半定义的 provider 悄悄选适配器。
func TestLoadTomlMissingProtocolErrors(t *testing.T) {
	writeToml(t, `
default_provider = "glm"

[provider.glm]
model = "no-protocol"
`)

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "protocol") {
		t.Fatalf("缺 protocol 必须报错, got %v", err)
	}
}

// default_provider 指向不存在的名字 → 显式报错(多半是拼写错误,不能静默回退)。
func TestLoadTomlUnknownDefaultProviderErrors(t *testing.T) {
	writeToml(t, `
default_provider = "typo-name"

[provider.glm]
protocol = "anthropic"
`)

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "typo-name") {
		t.Fatalf("未知 default_provider 必须报错并点名, got %v", err)
	}
}

// 多个 provider 未写 default_provider → 歧义,显式报错并列出可选名字。
func TestLoadTomlMultiProviderWithoutDefaultErrors(t *testing.T) {
	writeToml(t, `
[provider.a]
protocol = "anthropic"

[provider.b]
protocol = "anthropic"
`)

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "default_provider") {
		t.Fatalf("多 provider 无 default 必须报错, got %v", err)
	}
}

// base_url_env 声明了但环境变量为空 → 显式报错,不静默回退到 SDK 默认(防打错中转)。
func TestLoadTomlBaseURLEnvUnsetErrors(t *testing.T) {
	writeToml(t, `
default_provider = "glm"

[provider.glm]
protocol = "anthropic"
base_url_env = "MISSING_BASE_URL"
`)
	t.Setenv("MISSING_BASE_URL", "")

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "MISSING_BASE_URL") {
		t.Fatalf("base_url_env 空值必须报错并点名变量, got %v", err)
	}
}

// toml 语法错误 → 显式报错(带文件路径),不带病启动。
func TestLoadTomlSyntaxError(t *testing.T) {
	writeToml(t, `
default_provider = "glm"
[provider.glm
protocol = "anthropic"
`)

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), ".minicode.toml") {
		t.Fatalf("语法错误必须报错并定位文件, got %v", err)
	}
}

// ===== openai-compat 路由(#18):api_key_env 只存环境变量名,值永不进 Selection =====

// api_key_env 解析出环境变量名;密钥值不落盘也不进 Selection(结构上没有能装值的字段)。
func TestLoadTomlResolvesAPIKeyEnvName(t *testing.T) {
	writeToml(t, `
default_provider = "deepseek"

[provider.deepseek]
protocol = "openai-compat"
base_url_env = "DEEPSEEK_BASE_URL"
api_key_env = "DEEPSEEK_API_KEY"
model = "deepseek-chat"
`)
	t.Setenv("DEEPSEEK_BASE_URL", "https://api.deepseek.com")
	t.Setenv("DEEPSEEK_API_KEY", "sk-live-secret-value")

	sel, err := Load()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.APIKeyEnv != "DEEPSEEK_API_KEY" {
		t.Fatalf("want APIKeyEnv=DEEPSEEK_API_KEY(只有名字), got %q", sel.APIKeyEnv)
	}
	// 密钥值不得出现在 Selection 的任何字段里(值只在适配器构造时从 env 解析)
	if strings.Contains(fmt.Sprint(sel), "sk-live-secret-value") {
		t.Fatalf("密钥值不得进入 Selection, got %+v", sel)
	}
}

// api_key_env 声明了但环境变量为空 → 显式报错点名变量(与 base_url_env 同款防呆)。
func TestLoadTomlAPIKeyEnvUnsetErrors(t *testing.T) {
	writeToml(t, `
default_provider = "deepseek"

[provider.deepseek]
protocol = "openai-compat"
base_url_env = "DEEPSEEK_BASE_URL"
api_key_env = "MISSING_API_KEY"
model = "deepseek-chat"
`)
	t.Setenv("DEEPSEEK_BASE_URL", "https://api.deepseek.com")
	t.Setenv("MISSING_API_KEY", "")

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "MISSING_API_KEY") {
		t.Fatalf("api_key_env 空值必须报错并点名变量, got %v", err)
	}
}

// GenerateOpts:默认 nil(thinking 关,吃 max_tokens 与延迟,#4);
// MINI_AGENT_THINKING 显式开;乱值按关处理(逃生舱不误伤默认路径)。
func TestGenerateOptsThinkingSwitch(t *testing.T) {
	t.Setenv("MINI_AGENT_THINKING", "")
	if opts := GenerateOpts(); opts != nil {
		t.Fatalf("默认必须 nil, got %v", opts)
	}
	for _, on := range []string{"1", "true", "ON", "yes"} {
		t.Setenv("MINI_AGENT_THINKING", on)
		opts := GenerateOpts()
		if opts == nil || opts["thinking"] != true {
			t.Fatalf("MINI_AGENT_THINKING=%s 必须开 thinking, got %v", on, opts)
		}
	}
	t.Setenv("MINI_AGENT_THINKING", "0")
	if opts := GenerateOpts(); opts != nil {
		t.Fatalf("乱值/0 必须按关处理(nil), got %v", opts)
	}
}

// effort 只表达思考程度:各档都写 thinking_budget,但绝不写 max_tokens,
// 也绝不携带上下文窗口——后者只由模型决定。
func TestEffortOptsDoNotTouchBudgetOrContext(t *testing.T) {
	for _, lvl := range ValidEfforts {
		opts := EffortOptsFor(lvl)
		if lvl == "off" {
			if opts != nil {
				t.Fatalf("off 必须 nil, got %v", opts)
			}
			continue
		}
		if opts == nil || opts["thinking"] != true {
			t.Fatalf("%s 应开 thinking, got %v", lvl, opts)
		}
		if _, ok := opts["thinking_budget"].(int); !ok {
			t.Fatalf("%s 缺思考程度值, got %v", lvl, opts)
		}
		if _, ok := opts["max_tokens"]; ok {
			t.Fatalf("%s 不得写 max_tokens(与预算无关), got %v", lvl, opts)
		}
	}
}

// 上下文默认取模型最大值:GLM 1M;未知模型留 0(底栏退回 in/out 文本)。
func TestContextWindowForModel(t *testing.T) {
	if got := ContextWindowFor("glm-5.3-flash"); got != 1_000_000 {
		t.Fatalf("GLM 应为 1M, got %d", got)
	}
	if got := ContextWindowFor("GLM-4.6"); got != 1_000_000 {
		t.Fatalf("大小写不敏感, got %d", got)
	}
	if got := ContextWindowFor("some-unknown-model"); got != 0 {
		t.Fatalf("未知模型不猜, got %d", got)
	}
}

// 项目状态认知(#25):system prompt 必须带一条指引——回答项目进度类问题前,
// 先读 AGENTS.md 与相关 issue 的评论(gh issue view <n> --comments)再下结论,
// issue 显示 OPEN 不等于未实施(首晚试用:OPEN 的 #14 被误读为"待实施")。
func TestSystemPromptProjectStatusAwareness(t *testing.T) {
	p := SystemPrompt("default")
	for _, want := range []string{"AGENTS.md", "--comments", "OPEN"} {
		if !strings.Contains(p, want) {
			t.Fatalf("system prompt 缺项目状态指引 %q:\n%s", want, p)
		}
	}
	// SystemPromptFor 在基线上追加档位说明:各档都必须保留这条指引
	for _, mode := range []permission.Mode{
		permission.ModeDefault, permission.ModeWork, permission.ModePlan, permission.ModeYolo,
	} {
		if got := SystemPromptFor("default", mode); !strings.Contains(got, "--comments") {
			t.Fatalf("SystemPromptFor(mode=%s) 丢了项目状态指引:\n%s", mode, got)
		}
	}
}

// ===== LoadProvider:按名字解析单个 provider(task 子代理的 model 路由,#22)=====

// 具名 provider 按段解析:与 Load 同一套校验(env 空值显式报错、model 剥后缀)。
func TestLoadProviderByName(t *testing.T) {
	writeToml(t, `
default_provider = "main"

[provider.main]
protocol = "anthropic"
model = "main-model"

[provider.side]
protocol = "openai-compat"
base_url_env = "SIDE_BASE_URL"
model = "side-model[1M]"
`)
	t.Setenv("SIDE_BASE_URL", "https://side.example.com")

	sel, err := LoadProvider("side")
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Name != "side" || sel.Protocol != "openai-compat" ||
		sel.BaseURL != "https://side.example.com" || sel.Model != "side-model" {
		t.Fatalf("want side provider resolved, got %+v", sel)
	}
}

// model 参数写 "default" 而无显式 [provider.default] 段 → 内置主模型(恒可解析)。
func TestLoadProviderDefaultResolvesBuiltin(t *testing.T) {
	writeToml(t, `
[provider.side]
protocol = "anthropic"
model = "side-model"
`)
	sel, err := LoadProvider("default")
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if sel.Name != "default" || sel.Protocol != "anthropic" || sel.Model != Model() {
		t.Fatalf("want builtin default, got %+v", sel)
	}
}

// 名字不存在 → 显式报错并列出可用名;模型拿到的错误即下一步指引。
func TestLoadProviderUnknownNameErrors(t *testing.T) {
	writeToml(t, `
default_provider = "main"

[provider.main]
protocol = "anthropic"
model = "main-model"
`)
	_, err := LoadProvider("gpt-9")
	if err == nil || !strings.Contains(err.Error(), "gpt-9") || !strings.Contains(err.Error(), "main") {
		t.Fatalf("unknown provider must error naming it and list available, got %v", err)
	}
}

// LoadProvider 与 Load 共用同一段的校验:api_key_env 空值同样显式报错。
func TestLoadProviderValidatesSameAsLoad(t *testing.T) {
	writeToml(t, `
[provider.strict]
protocol = "openai-compat"
base_url_env = "STRICT_BASE_URL"
api_key_env = "MISSING_KEY"
model = "m"
`)
	t.Setenv("STRICT_BASE_URL", "https://x.example.com")
	t.Setenv("MISSING_KEY", "")
	if _, err := LoadProvider("strict"); err == nil || !strings.Contains(err.Error(), "MISSING_KEY") {
		t.Fatalf("named provider must run the same env validation, got %v", err)
	}
}

// 改名迁移(#26 后续,2026-11-17):新名 .minicode.toml 优先;
// 只有旧名 .mini-agent.toml 时沿用并兼容读取,不静默丢配置。
func TestConfigLegacyFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)

	legacy := filepath.Join(dir, ".mini-agent.toml")
	body := `
default_provider = "old"

[provider.old]
protocol = "anthropic"
model = "glm-old"
`
	if err := os.WriteFile(legacy, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sel, err := Load()
	if err != nil {
		t.Fatalf("旧配置应被沿用: %v", err)
	}
	if sel.Model != "glm-old" {
		t.Fatalf("旧配置内容应生效, got %+v", sel)
	}

	// 两名并存 → 新名赢
	newer := filepath.Join(dir, ".minicode.toml")
	if err := os.WriteFile(newer, []byte(strings.Replace(body, "glm-old", "glm-new", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if sel, err := Load(); err != nil || sel.Model != "glm-new" {
		t.Fatalf("新名优先, got %+v err=%v", sel, err)
	}
}

// [ui] 段解析(#35):resize_debounce_ms 显式配置生效,非法负值点名报错,
// 不静默吞(配置即产品)。
func TestLoadUIResizeDebounce(t *testing.T) {
	writeToml(t, "[ui]\nresize_debounce_ms = 120\n")
	spec, err := LoadUI()
	if err != nil {
		t.Fatalf("合法配置不该报错: %v", err)
	}
	if spec.ResizeDebounce != 120 {
		t.Fatalf("want 120, got %d", spec.ResizeDebounce)
	}

	writeToml(t, "[ui]\nresize_debounce_ms = -1\n")
	if _, err := LoadUI(); err == nil || !strings.Contains(err.Error(), "resize_debounce_ms") {
		t.Fatalf("负值应点名报错, got %v", err)
	}
}

// #46:标题/链接缺省开、bell 缺省 always;可显式关,非法 bell 点名报错。
func TestLoadUINotifications(t *testing.T) {
	writeToml(t, "[ui]\n")
	spec, err := LoadUI()
	if err != nil || !spec.SetTitle || !spec.Hyperlinks || spec.Bell != "always" {
		t.Fatalf("缺省, got %+v err=%v", spec, err)
	}
	writeToml(t, "[ui]\nset_title = false\nhyperlinks = false\nbell = \"never\"\n")
	spec, err = LoadUI()
	if err != nil || spec.SetTitle || spec.Hyperlinks || spec.Bell != "never" {
		t.Fatalf("显式关闭, got %+v err=%v", spec, err)
	}
	writeToml(t, "[ui]\nbell = \"loud\"\n")
	if _, err := LoadUI(); err == nil || !strings.Contains(err.Error(), "bell") {
		t.Fatalf("非法 bell 应点名报错, got %v", err)
	}
}

// #44A/#44B:附件上限缺省 32768,! shell 缺省开、可显式关。
func TestLoadUIAtAndBang(t *testing.T) {
	writeToml(t, "[ui]\n")
	spec, err := LoadUI()
	if err != nil || spec.AtAttachMax != DefaultAtAttachMaxBytes || !spec.BangShell {
		t.Fatalf("缺省, got at=%d bang=%v err=%v", spec.AtAttachMax, spec.BangShell, err)
	}
	writeToml(t, "[ui]\nat_attach_max_bytes = 1024\nbang_shell = false\n")
	spec, err = LoadUI()
	if err != nil || spec.AtAttachMax != 1024 || spec.BangShell {
		t.Fatalf("显式配置, got at=%d bang=%v err=%v", spec.AtAttachMax, spec.BangShell, err)
	}
}

// [ui].show_key_hints(#71 重新成为有效开关):缺省开,显式 false 关;非法值点名报错。
func TestLoadUIShowKeyHints(t *testing.T) {
	writeToml(t, "[ui]\n")
	spec, err := LoadUI()
	if err != nil || !spec.ShowKeyHints {
		t.Fatalf("缺省应 true, got %v err=%v", spec.ShowKeyHints, err)
	}
	writeToml(t, "[ui]\nshow_key_hints = false\n")
	spec, err = LoadUI()
	if err != nil || spec.ShowKeyHints {
		t.Fatalf("显式 false 应关闭, got %v err=%v", spec.ShowKeyHints, err)
	}
}

func TestLoadUIShowKeyHintsInvalid(t *testing.T) {
	writeToml(t, "[ui]\nshow_key_hints = \"no\"\n")
	if _, err := LoadUI(); err == nil || !strings.Contains(err.Error(), "show_key_hints") {
		t.Fatalf("非法值应点名报错, got %v", err)
	}
}

// [ui].paste_fold_min_lines(#40):缺省=5,显式 0=关闭,负值点名报错。
func TestLoadUIPasteFoldMin(t *testing.T) {
	writeToml(t, "[ui]\n")
	spec, err := LoadUI()
	if err != nil || spec.PasteFoldMin != DefaultPasteFoldMin {
		t.Fatalf("缺省应为 5, got %d err=%v", spec.PasteFoldMin, err)
	}

	writeToml(t, "[ui]\npaste_fold_min_lines = 0\n")
	spec, err = LoadUI()
	if err != nil || spec.PasteFoldMin != 0 {
		t.Fatalf("显式 0 应关闭, got %d err=%v", spec.PasteFoldMin, err)
	}

	writeToml(t, "[ui]\npaste_fold_min_lines = 12\n")
	spec, err = LoadUI()
	if err != nil || spec.PasteFoldMin != 12 {
		t.Fatalf("want 12, got %d err=%v", spec.PasteFoldMin, err)
	}

	writeToml(t, "[ui]\npaste_fold_min_lines = -1\n")
	if _, err := LoadUI(); err == nil || !strings.Contains(err.Error(), "paste_fold_min_lines") {
		t.Fatalf("负值应点名报错, got %v", err)
	}
}

// [ui].exit_guard_ms(#41):两段式 Ctrl-C 窗口可配,负值点名报错。
func TestLoadUIExitGuardMs(t *testing.T) {
	writeToml(t, "[ui]\nexit_guard_ms = 1500\n")
	spec, err := LoadUI()
	if err != nil {
		t.Fatalf("合法配置不该报错: %v", err)
	}
	if spec.ExitGuardMs != 1500 {
		t.Fatalf("want 1500, got %d", spec.ExitGuardMs)
	}

	writeToml(t, "[ui]\nexit_guard_ms = -1\n")
	if _, err := LoadUI(); err == nil || !strings.Contains(err.Error(), "exit_guard_ms") {
		t.Fatalf("负值应点名报错, got %v", err)
	}
}

// [ui].at_attach_max_bytes(#44A):0/缺省=默认,负值点名报错(评审修复:
// 此前负值静默回落默认,违反「非法值绝不静默吞」)。
func TestLoadUIAtAttachMax(t *testing.T) {
	writeToml(t, "[ui]\nat_attach_max_bytes = 1024\n")
	spec, err := LoadUI()
	if err != nil {
		t.Fatalf("合法配置不该报错: %v", err)
	}
	if spec.AtAttachMax != 1024 {
		t.Fatalf("want 1024, got %d", spec.AtAttachMax)
	}

	writeToml(t, "[ui]\nat_attach_max_bytes = -1\n")
	if _, err := LoadUI(); err == nil || !strings.Contains(err.Error(), "at_attach_max_bytes") {
		t.Fatalf("负值应点名报错, got %v", err)
	}
}

// #48:命令超时缺省 60s,可显式配置,低于下限点名报错。
func TestLoadAgentCommandTimeout(t *testing.T) {
	writeToml(t, "[agent]\n")
	spec, err := LoadAgent()
	if err != nil || spec.CommandTimeoutMS != DefaultCommandTimeoutMS {
		t.Fatalf("缺省, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\ncommand_timeout_ms = 12000\n")
	spec, err = LoadAgent()
	if err != nil || spec.CommandTimeoutMS != 12000 {
		t.Fatalf("显式配置, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\ncommand_timeout_ms = 1000\n")
	if _, err := LoadAgent(); err == nil || !strings.Contains(err.Error(), "command_timeout_ms") {
		t.Fatalf("低于下限应点名报错, got %v", err)
	}
}

// 工具输出封顶:缺省 50 行 / 4000 字符,可显式配置,低于下限点名报错。
func TestLoadAgentToolOutput(t *testing.T) {
	writeToml(t, "[agent]\n")
	spec, err := LoadAgent()
	if err != nil || spec.ToolOutputMaxLines != DefaultToolOutputMaxLines || spec.ToolOutputMaxChars != DefaultToolOutputMaxChars {
		t.Fatalf("缺省, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\ntool_output_max_lines = 200\ntool_output_max_chars = 20000\n")
	spec, err = LoadAgent()
	if err != nil || spec.ToolOutputMaxLines != 200 || spec.ToolOutputMaxChars != 20000 {
		t.Fatalf("显式配置, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\ntool_output_max_lines = 5\n")
	if _, err := LoadAgent(); err == nil || !strings.Contains(err.Error(), "tool_output_max_lines") {
		t.Fatalf("低于下限应点名报错, got %v", err)
	}
	writeToml(t, "[agent]\ntool_output_max_chars = 10\n")
	if _, err := LoadAgent(); err == nil || !strings.Contains(err.Error(), "tool_output_max_chars") {
		t.Fatalf("低于下限应点名报错, got %v", err)
	}
}

// #49:子代理实时进度缺省开,可显式关闭(关则只显示标题/收口)。
func TestLoadUITaskProgress(t *testing.T) {
	writeToml(t, "[ui]\n")
	spec, err := LoadUI()
	if err != nil || !spec.TaskProgress {
		t.Fatalf("缺省应开, got %+v err=%v", spec, err)
	}
	writeToml(t, "[ui]\ntask_progress = false\n")
	spec, err = LoadUI()
	if err != nil || spec.TaskProgress {
		t.Fatalf("显式关闭, got %+v err=%v", spec, err)
	}
}

// #47:todo 工具缺省开,可显式关闭(关则不注册工具)。
func TestLoadAgentTodoTool(t *testing.T) {
	writeToml(t, "[agent]\n")
	spec, err := LoadAgent()
	if err != nil || !spec.TodoTool {
		t.Fatalf("缺省应开, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\ntodo_tool = false\n")
	spec, err = LoadAgent()
	if err != nil || spec.TodoTool {
		t.Fatalf("显式关闭, got %+v err=%v", spec, err)
	}
}

// [agent].max_turns:缺省 0 = 不限轮,正数为上限,负值点名报错。
func TestLoadAgentMaxTurns(t *testing.T) {
	writeToml(t, "[agent]\n")
	spec, err := LoadAgent()
	if err != nil || spec.MaxTurns != 0 {
		t.Fatalf("缺省应不限轮, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\nmax_turns = 30\n")
	spec, err = LoadAgent()
	if err != nil || spec.MaxTurns != 30 {
		t.Fatalf("显式上限, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\nmax_turns = 0\n")
	if spec, err = LoadAgent(); err != nil || spec.MaxTurns != 0 {
		t.Fatalf("显式 0 仍是不限轮, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\nmax_turns = -1\n")
	if _, err = LoadAgent(); err == nil || !strings.Contains(err.Error(), "max_turns") {
		t.Fatalf("负值应点名报错, got %v", err)
	}
}

// [agent].api_retries(#63):缺省 10,0 = 不重试,负值点名报错。
func TestLoadAgentAPIRetries(t *testing.T) {
	writeToml(t, "[agent]\n")
	spec, err := LoadAgent()
	if err != nil || spec.APIRetries != DefaultAPIRetries {
		t.Fatalf("缺省, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\napi_retries = 0\n")
	if spec, err = LoadAgent(); err != nil || spec.APIRetries != 0 {
		t.Fatalf("显式 0 = 不重试, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\napi_retries = -1\n")
	if _, err = LoadAgent(); err == nil || !strings.Contains(err.Error(), "api_retries") {
		t.Fatalf("负值应点名报错, got %v", err)
	}
}

// [agent].background_notify(#65):后台任务完成即注入回合;缺省 true,可关。
func TestLoadAgentBackgroundNotify(t *testing.T) {
	writeToml(t, "[agent]\n")
	spec, err := LoadAgent()
	if err != nil || !spec.BackgroundNotify {
		t.Fatalf("缺省应开启, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\nbackground_notify = false\n")
	if spec, err = LoadAgent(); err != nil || spec.BackgroundNotify {
		t.Fatalf("显式 false 应关闭, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\nbackground_notify = \"yes\"\n")
	if _, err = LoadAgent(); err == nil {
		t.Fatal("非布尔值应报错")
	}
}

// [agent].loop_detection(#61):重复工具调用检测;缺省开,可关。
func TestLoadAgentLoopDetection(t *testing.T) {
	writeToml(t, "[agent]\n")
	spec, err := LoadAgent()
	if err != nil || !spec.LoopDetection {
		t.Fatalf("缺省应开启, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\nloop_detection = false\n")
	if spec, err = LoadAgent(); err != nil || spec.LoopDetection {
		t.Fatalf("显式 false 应关闭, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\nloop_detection = 1\n")
	if _, err = LoadAgent(); err == nil {
		t.Fatal("非布尔值应报错")
	}
}

// [agent].turn_compaction(#62):轮边界压缩;缺省开,可关。
func TestLoadAgentTurnCompaction(t *testing.T) {
	writeToml(t, "[agent]\n")
	spec, err := LoadAgent()
	if err != nil || !spec.TurnCompaction {
		t.Fatalf("缺省应开启, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\nturn_compaction = false\n")
	if spec, err = LoadAgent(); err != nil || spec.TurnCompaction {
		t.Fatalf("显式 false 应关闭, got %+v err=%v", spec, err)
	}
	writeToml(t, "[agent]\nturn_compaction = \"on\"\n")
	if _, err = LoadAgent(); err == nil {
		t.Fatal("非布尔值应报错")
	}
}

// [agent].interactive_extra_commands(评审 #17):追加交互黑名单可配;
// 带空格的项点名报错(每项必须是单个命令名)。
func TestLoadAgentInteractiveExtra(t *testing.T) {
	writeToml(t, "[agent]\ninteractive_extra_commands = [\"psql\", \"mysql\"]\n")
	spec, err := LoadAgent()
	if err != nil {
		t.Fatalf("合法配置不该报错: %v", err)
	}
	if len(spec.InteractiveExtra) != 2 || spec.InteractiveExtra[0] != "psql" {
		t.Fatalf("want [psql mysql], got %v", spec.InteractiveExtra)
	}

	writeToml(t, "[agent]\ninteractive_extra_commands = [\"git log\"]\n")
	if _, err := LoadAgent(); err == nil || !strings.Contains(err.Error(), "interactive_extra_commands") {
		t.Fatalf("带空格的项应点名报错, got %v", err)
	}
}

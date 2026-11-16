package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ===== [permissions] 段加载(#17)=====

// 无 toml → 零规则:读默认全开、命令走档位默认。
func TestLoadPermissionsNoToml(t *testing.T) {
	t.Setenv("MINI_AGENT_DIR", t.TempDir())
	rules, err := LoadPermissions()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if len(rules.AllowCommands)+len(rules.DenyCommands)+len(rules.ProtectPaths) != 0 {
		t.Fatalf("无 toml 应零规则, got %+v", rules)
	}
}

// [permissions] 段解析成规则;provider 路由不受影响。
func TestLoadPermissionsParsesSection(t *testing.T) {
	writeToml(t, `
default_provider = "glm"

[provider.glm]
protocol = "anthropic"
model = "glm-5.3-flash"

[permissions]
allow_commands = ["go test", "ls"]
deny_commands = ["git push"]
protect_paths = [".git/**", "*.env"]
`)

	rules, err := LoadPermissions()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if want := []string{"go test", "ls"}; !equal(rules.AllowCommands, want) {
		t.Fatalf("allow_commands got %v", rules.AllowCommands)
	}
	if want := []string{"git push"}; !equal(rules.DenyCommands, want) {
		t.Fatalf("deny_commands got %v", rules.DenyCommands)
	}
	if want := []string{".git/**", "*.env"}; !equal(rules.ProtectPaths, want) {
		t.Fatalf("protect_paths got %v", rules.ProtectPaths)
	}
	// provider 路由同文件共存不冲突
	if sel, err := Load(); err != nil || sel.Model != "glm-5.3-flash" {
		t.Fatalf("Load 应照常工作, got %+v, %v", sel, err)
	}
}

// [permissions] 内未知字段显式报错(#15 同款严格风格,绝不静默吞)。
func TestLoadPermissionsUnknownFieldErrors(t *testing.T) {
	writeToml(t, `
[permissions]
allow_commands = ["ls"]
auto_approve = true
`)
	if _, err := LoadPermissions(); err == nil || !strings.Contains(err.Error(), "未知配置字段") {
		t.Fatalf("未知字段必须报错, got %v", err)
	}
}

// 空规则与非法 glob 显式报错:半残规则不静默失效。
func TestLoadPermissionsValidatesRules(t *testing.T) {
	writeToml(t, `
[permissions]
allow_commands = ["ls", "  "]
`)
	if _, err := LoadPermissions(); err == nil || !strings.Contains(err.Error(), "空规则") {
		t.Fatalf("空规则必须报错, got %v", err)
	}

	writeToml(t, `
[permissions]
protect_paths = ["[unclosed"]
`)
	if _, err := LoadPermissions(); err == nil || !strings.Contains(err.Error(), "字符类未闭合") {
		t.Fatalf("非法 glob 必须报错, got %v", err)
	}
}

// ===== AppendAllowCommands:命令 always-allow 持久化(#17)=====

// 无配置文件 → 创建只含 [permissions] 的新文件。
func TestAppendCreatesFile(t *testing.T) {
	t.Setenv("MINI_AGENT_DIR", t.TempDir())
	if err := AppendAllowCommands([]string{"go test"}); err != nil {
		t.Fatalf("got %v", err)
	}
	rules, err := LoadPermissions()
	if err != nil {
		t.Fatalf("round-trip: %v", err)
	}
	if !equal(rules.AllowCommands, []string{"go test"}) {
		t.Fatalf("got %v", rules.AllowCommands)
	}
}

// 已有 [permissions].allow_commands → 合并去重;deny/protect 与未知键保留。
func TestAppendMergesAndDedups(t *testing.T) {
	writeToml(t, `
[permissions]
allow_commands = ["ls"]
deny_commands = ["git push"]
protect_paths = [".git/**"]
custom_future_field = "keep-me"
`)

	if err := AppendAllowCommands([]string{"go test", "ls"}); err != nil {
		t.Fatalf("got %v", err)
	}
	data, _ := os.ReadFile(ConfigPath())
	text := string(data)
	for _, want := range []string{
		`allow_commands = ["ls", "go test"]`, // 合并且去重
		`deny_commands = ["git push"]`,
		`protect_paths = [".git/**"]`,
		`custom_future_field = "keep-me"`, // 未知键不丢
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("改写后应包含 %q:\n%s", want, text)
		}
	}
}

// 没有 [permissions] 段 → 追加新段;其余内容(未知段+注释)逐字节保留。
func TestAppendPreservesRestOfFile(t *testing.T) {
	dir := writeToml(t, `# 顶部注释
default_provider = "glm"

# glm 的注释
[provider.glm]
protocol = "anthropic"
model = "glm-5.3-flash"
`)
	before, _ := os.ReadFile(filepath.Join(dir, ".mini-agent.toml"))

	if err := AppendAllowCommands([]string{"rg"}); err != nil {
		t.Fatalf("got %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, ".mini-agent.toml"))

	afterText := string(after)
	if !strings.HasPrefix(afterText, string(before)) {
		t.Fatalf("原有内容应逐字节保留(仅追加):\n--- before ---\n%s\n--- after ---\n%s", before, afterText)
	}
	if !strings.Contains(afterText, "[permissions]") || !strings.Contains(afterText, `"rg"`) {
		t.Fatalf("应追加 [permissions] 段:\n%s", afterText)
	}
	// 追加后仍可正常加载(provider 路由不破)
	if sel, err := Load(); err != nil || sel.Model != "glm-5.3-flash" {
		t.Fatalf("追加后 Load 应照常工作, got %+v, %v", sel, err)
	}
}

// [permissions] 不是最后一段时,后面的段逐字节保留。
func TestAppendPreservesFollowingSections(t *testing.T) {
	writeToml(t, `
[permissions]
allow_commands = ["a"]

[provider.glm]
protocol = "anthropic"
`)
	if err := AppendAllowCommands([]string{"b"}); err != nil {
		t.Fatalf("got %v", err)
	}
	data, _ := os.ReadFile(ConfigPath())
	text := string(data)
	for _, want := range []string{`allow_commands = ["a", "b"]`, "[provider.glm]", `protocol = "anthropic"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("应包含 %q:\n%s", want, text)
		}
	}
	// provider 段的内容一字不动
	if !strings.Contains(text, "\n[provider.glm]\nprotocol = \"anthropic\"\n") {
		t.Fatalf("后续段应逐字节保留:\n%s", text)
	}
}

// 幂等:同一规则重复追加只留一条。
func TestAppendIdempotent(t *testing.T) {
	t.Setenv("MINI_AGENT_DIR", t.TempDir())
	for i := 0; i < 3; i++ {
		if err := AppendAllowCommands([]string{"go test"}); err != nil {
			t.Fatalf("got %v", err)
		}
	}
	rules, err := LoadPermissions()
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if !equal(rules.AllowCommands, []string{"go test"}) {
		t.Fatalf("应只有一条, got %v", rules.AllowCommands)
	}
}

// 损坏的 toml:拒绝追加,文件保持原样(绝不带病改写)。
func TestAppendRefusesCorruptFile(t *testing.T) {
	dir := writeToml(t, `
[provider.glm
protocol = "anthropic"
`)
	path := filepath.Join(dir, ".mini-agent.toml")
	before, _ := os.ReadFile(path)
	if err := AppendAllowCommands([]string{"ls"}); err == nil {
		t.Fatalf("损坏配置必须报错")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatalf("报错时文件不得被改动")
	}
}

// [permissions] 内出现嵌套表:拒绝自动改写(改写会把它错当顶层段)。
func TestAppendRefusesNestedTableInPermissions(t *testing.T) {
	writeToml(t, `
[permissions]
allow_commands = ["a"]

[permissions.hooks]
x = 1
`)
	if err := AppendAllowCommands([]string{"b"}); err == nil || !strings.Contains(err.Error(), "嵌套") {
		t.Fatalf("嵌套表必须拒绝改写, got %v", err)
	}
}

// equal 断言两个字符串切片相同。
func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

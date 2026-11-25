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
grant_scope_tools = ["git", "gh"]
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
	if want := []string{"git", "gh"}; !equal(rules.GrantScopeTools, want) {
		t.Fatalf("grant_scope_tools got %v", rules.GrantScopeTools)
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
	before, _ := os.ReadFile(filepath.Join(dir, ".minicode.toml"))

	if err := AppendAllowCommands([]string{"rg"}); err != nil {
		t.Fatalf("got %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, ".minicode.toml"))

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
	path := filepath.Join(dir, ".minicode.toml")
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

// 顶层点分键定义的 permissions(Review #10):permissions.allow_commands = [...]
// 在根表就地建表,盲目追加 [permissions] 段会"表已定义"解析错误,下次启动
// 直接起不来。必须就地拼接替换点分区域,改写后配置仍可正常解析加载。
func TestAppendSplicesDottedPermissionsKeys(t *testing.T) {
	dir := writeToml(t, `default_provider = "glm"

permissions.allow_commands = ["ls"]
permissions.deny_commands = ["git push"]

[provider.glm]
protocol = "anthropic"
model = "glm-5.3-flash"
`)

	if err := AppendAllowCommands([]string{"go test"}); err != nil {
		t.Fatalf("got %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, ".minicode.toml"))
	text := string(data)
	if strings.Contains(text, "permissions.allow_commands") {
		t.Fatalf("点分键应被替换成 [permissions] 段, not keep both:\n%s", text)
	}
	rules, err := LoadPermissions()
	if err != nil {
		t.Fatalf("改写后配置必须可解析(点分键+追加段会解析错误): %v\n%s", err, text)
	}
	if !equal(rules.AllowCommands, []string{"ls", "go test"}) {
		t.Fatalf("点分区域应被合并改写, got %v", rules.AllowCommands)
	}
	if !equal(rules.DenyCommands, []string{"git push"}) {
		t.Fatalf("点分键里的其他规则应保留, got %v", rules.DenyCommands)
	}
	// provider 段与其余内容逐字节保留
	if !strings.Contains(text, "\n[provider.glm]\nprotocol = \"anthropic\"\nmodel = \"glm-5.3-flash\"\n") {
		t.Fatalf("后续段应逐字节保留:\n%s", text)
	}
	// 前导的 root 键也在区域内之前,原样保留
	if !strings.HasPrefix(text, "default_provider = \"glm\"\n") {
		t.Fatalf("区域前的顶层键应保留:\n%s", text)
	}
}

// 点分键区域后跟另一张表的顶层键:区域在那里收尾,别人家的键不得吞掉,
// 且 [permissions] 块必须落在根节末尾(根级键值排在一切表头之前)。
func TestAppendSplicesDottedRegionStopsAtForeignKey(t *testing.T) {
	dir := writeToml(t, `permissions.allow_commands = ["ls"]
default_provider = "glm"

[provider.glm]
protocol = "anthropic"
`)
	if err := AppendAllowCommands([]string{"rg"}); err != nil {
		t.Fatalf("got %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, ".minicode.toml"))
	text := string(data)
	if !strings.Contains(text, `default_provider = "glm"`) {
		t.Fatalf("区域后的顶层键应保留:\n%s", text)
	}
	if strings.Contains(text, "permissions.allow_commands") {
		t.Fatalf("点分行应被删除, 不得与 [permissions] 段并存:\n%s", text)
	}
	if sel, err := Load(); err != nil || sel.Model == "" {
		t.Fatalf("改写后 Load 应照常工作(provider 路由不破), got %+v, %v\n%s", sel, err, text)
	}
	rules, err := LoadPermissions()
	if err != nil || !equal(rules.AllowCommands, []string{"ls", "rg"}) {
		t.Fatalf("改写后应可加载且规则合并, got %v, %v\n%s", rules, err, text)
	}
}

// 多行数组的点分键:整个数组都在区域内,续行不得被误判成别人的键。
func TestAppendSplicesDottedMultilineArray(t *testing.T) {
	dir := writeToml(t, `permissions.allow_commands = [
  "ls",
  "rg pattern",
]
`)
	if err := AppendAllowCommands([]string{"go test"}); err != nil {
		t.Fatalf("got %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, ".minicode.toml"))
	text := string(data)
	rules, err := LoadPermissions()
	if err != nil || !equal(rules.AllowCommands, []string{"ls", "rg pattern", "go test"}) {
		t.Fatalf("多行数组区域应整体替换并合并, got %v, %v\n%s", rules, err, text)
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

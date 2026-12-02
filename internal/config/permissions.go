package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/HeShen-1/minicode/internal/permission"
)

// permissionsSpec 是 [permissions] 段:命令前缀规则与禁写 glob(#17)。
// 密钥无关;读默认全开,规则只收紧命令与写。
type permissionsSpec struct {
	AllowCommands []string `toml:"allow_commands"`
	DenyCommands  []string `toml:"deny_commands"`
	ProtectPaths  []string `toml:"protect_paths"`
	// GrantScopeTools 覆盖「工具+子命令」授权身份归一表(nil/空 = 内置默认表;
	// 完整替换,不与默认表合并)。见 internal/permission/subcommand.go。
	GrantScopeTools []string `toml:"grant_scope_tools"`
}

// toRules 换成 permission 包的规则类型(值拷贝,config 不持有引用)。
func (p permissionsSpec) toRules() permission.Rules {
	return permission.Rules{
		AllowCommands:   p.AllowCommands,
		DenyCommands:    p.DenyCommands,
		ProtectPaths:    p.ProtectPaths,
		GrantScopeTools: p.GrantScopeTools,
	}
}

// validated 校验规则:空规则、非法 glob 显式报错——半残规则绝不静默失效。
func (p permissionsSpec) validated() (permission.Rules, error) {
	for name, list := range map[string][]string{
		"allow_commands":    p.AllowCommands,
		"deny_commands":     p.DenyCommands,
		"grant_scope_tools": p.GrantScopeTools,
	} {
		for _, r := range list {
			if strings.TrimSpace(r) == "" {
				return permission.Rules{}, fmt.Errorf("permissions.%s 含空规则", name)
			}
		}
	}
	for _, g := range p.ProtectPaths {
		if err := permission.ValidateGlob(g); err != nil {
			return permission.Rules{}, fmt.Errorf("permissions.protect_paths: %w", err)
		}
	}
	return p.toRules(), nil
}

// LoadPermissions 解析 [permissions] 段为权限规则(#17):
//   - 无 toml / 无该段 → 零规则(读默认全开,命令走档位默认)
//   - 空规则、非法 glob 显式报错,绝不静默失效
func LoadPermissions() (permission.Rules, error) {
	fc, err := loadFile()
	if err != nil {
		return permission.Rules{}, err
	}
	return fc.Permissions.validated()
}

// AppendAllowCommands 把前缀规则并入项目配置的 [permissions].allow_commands
// (命令 always-allow 的持久化,#17)。幂等(已有规则不重复);
// 只重写 [permissions] 段本身,其余内容(未知段/注释/未知键)逐字节保留;
// 嵌套表与损坏 toml 拒绝改写——自动写配置绝不弄脏用户手写的部分。
func AppendAllowCommands(rules []string) error {
	path := ConfigPath()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	original := string(data)

	// 解析现有内容:不合法直接报错,绝不带病重写
	m := map[string]any{}
	if original != "" {
		if _, err := toml.Decode(original, &m); err != nil {
			return fmt.Errorf("parse %s: %w(拒绝对损坏配置追加)", path, err)
		}
	}
	perms, _ := m["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	for k, v := range perms {
		switch v.(type) {
		case map[string]any, []map[string]any:
			return fmt.Errorf("[permissions].%s 是嵌套表,拒绝自动改写(请手工编辑)", k)
		}
	}

	// 合并:已有顺序保留,新规则去重追加;非字符串项拒绝(混合数组无法编码)
	existing, _ := perms["allow_commands"].([]any)
	allow := make([]any, 0, len(existing)+len(rules))
	seen := map[string]bool{}
	for _, v := range existing {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("permissions.allow_commands 含非字符串项 %v,拒绝自动改写", v)
		}
		seen[s] = true
		allow = append(allow, s)
	}
	for _, r := range rules {
		r = strings.TrimSpace(r)
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		allow = append(allow, r)
	}
	perms["allow_commands"] = allow

	var body bytes.Buffer
	if err := toml.NewEncoder(&body).Encode(perms); err != nil {
		return fmt.Errorf("encode permissions: %w", err)
	}
	block := "[permissions]\n" + body.String()

	updated := splicePermissionsSection(original, block)
	// 原子写:临时文件 + rename,崩溃不留半截配置
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(updated), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// splicePermissionsSection 把 original 里的 permissions 区域整体替换为 block;
// 没有该区域则追加到文件尾。区域不只是 [permissions] 段头:根节里的顶层
// 点分键(permissions.allow_commands = ...)同样在根表就地定义 permissions
// 表——无视它们盲目追加 [permissions] 段会"表已定义"解析错误,下次启动直接
// 起不来(Review #10)。点分区域的块不落原位:根级键值必须排在一切表头之前,
// 插早了会把区域后面的顶层键吞进 [permissions] 表;块插到根节末尾
// (下一个真实段头处),点分行就地删除。多行字符串内的段头不算(三引号配对跳过)。
func splicePermissionsSection(original, block string) string {
	if strings.TrimSpace(original) == "" {
		return block
	}
	lines := strings.Split(original, "\n")
	mlFence := func(line string) bool {
		return strings.Count(line, `"""`)%2 == 1 || strings.Count(line, "'''")%2 == 1
	}
	start, end := -1, -1
	inMultiline := false
	headerRegion := false // 区域起点是 [permissions] 段头:裸键属于段内,不作边界
	sawHeader := false    // 已见过任何段头:此后的点分键属于某张表,不是根节 permissions
	for i, line := range lines {
		if mlFence(line) {
			inMultiline = !inMultiline
			continue
		}
		if inMultiline {
			continue
		}
		t := strings.TrimSpace(line)
		if isSectionHeader(t) {
			sawHeader = true
		}
		if start >= 0 {
			stop := isSectionHeader(t)
			if !headerRegion && !stop { // 点分键区域:另一张表的顶层键也收尾,别人的键不吞
				if k := topLevelKeyName(t); k != "" && !isPermissionsTopLevelKey(k) {
					stop = true
				}
			}
			if stop {
				end = i
				break
			}
			continue
		}
		switch {
		case isPermissionsHeader(t):
			start, headerRegion = i, true
		case isPermissionsDescendantHeader(t):
			start, headerRegion = i, false
		case !sawHeader && isPermissionsTopLevelKey(t):
			start, headerRegion = i, false
		}
	}

	blockLines := strings.Split(block, "\n")
	var out []string
	switch {
	case start < 0: // 追加:与前文留一个空行
		out = lines
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "")
		}
		out = append(out, blockLines...)
	case headerRegion: // [permissions] 段:段头处换新,段尾照旧保留
		out = append([]string{}, lines[:start]...)
		out = append(out, blockLines...)
		if end >= 0 {
			out = append(out, lines[end:]...)
		}
	default: // 点分区域:点分行就地删除,块插到根节末尾(下一个段头前)
		out = append([]string{}, lines[:start]...)
		if end >= 0 {
			ins := firstHeaderFrom(lines, end)
			out = append(out, lines[end:ins]...)
			out = append(out, blockLines...)
			out = append(out, lines[ins:]...)
		} else {
			out = append(out, blockLines...)
		}
	}
	return strings.Join(out, "\n")
}

// firstHeaderFrom 从 from 行起找第一个真实段头行(三引号多行字符串感知),
// 找不到返回 len(lines)。
func firstHeaderFrom(lines []string, from int) int {
	inML := false
	for i := from; i < len(lines); i++ {
		l := lines[i]
		if strings.Count(l, `"""`)%2 == 1 || strings.Count(l, "'''")%2 == 1 {
			inML = !inML
			continue
		}
		if inML {
			continue
		}
		if isSectionHeader(strings.TrimSpace(l)) {
			return i
		}
	}
	return len(lines)
}

// isSectionHeader 报告一行(去空白后)是否 TOML 表头([x] 或 [[x]])。
func isSectionHeader(line string) bool {
	return strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]")
}

// isPermissionsHeader 报告一行是否 [permissions] 段头(容忍 [ permissions ] 写法)。
func isPermissionsHeader(line string) bool {
	t := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "["), "]")
	return strings.TrimSpace(t) == "permissions"
}

// isPermissionsDescendantHeader 报告一行是否 permissions 后代段头
// ([permissions.x] / [[permissions.x]]):它同样声明了 permissions 表的存在,
// 追加 [permissions] 前必须把它当区域边界。
func isPermissionsDescendantHeader(line string) bool {
	t := strings.TrimSpace(line)
	if !isSectionHeader(t) {
		return false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(t, "["), "]")
	if strings.HasPrefix(inner, "[") && strings.HasSuffix(inner, "]") {
		inner = inner[1 : len(inner)-1] // [[permissions.x]] 数组表
	}
	parts := strings.Split(inner, ".")
	return len(parts) >= 2 && strings.TrimSpace(parts[0]) == "permissions"
}

// isPermissionsTopLevelKey 报告键名是否 permissions 本尊或其点分后代
// (permissions / permissions.x / permissions.x.y):
//   - 一行是键赋值时(经 topLevelKeyName),它代表根表就地定义的 permissions
//     表——区域起点;
//   - 点分区域内扫描时,它代表还是 permissions 自己的键,不作边界。
func isPermissionsTopLevelKey(key string) bool {
	return key == "permissions" || strings.HasPrefix(key, "permissions.")
}

// topLevelKeyName 报告一行是否顶层裸键赋值,是则返回键名(形如 name 或
// name.sub);段头、注释、多行数组/字符串续行都返回空串。
func topLevelKeyName(line string) string {
	t := strings.TrimSpace(line)
	if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "[") {
		return ""
	}
	eq := strings.Index(t, "=")
	if eq <= 0 {
		return ""
	}
	key := strings.TrimSpace(t[:eq])
	if strings.ContainsAny(key, " \t\"'") {
		return "" // 键段含空白/引号:是续行或带引号的怪写法,不当顶层键处理
	}
	return key
}

// commands.go — 项目自定义斜杠命令(#55):.minicode/commands/*.md 一文件一命令。
// 模板只支持 {{arg}} 与 {{selection}};未知占位符加载时点名报错,绝不静默留字面量。
// 密钥类模板不特殊处理(README 警示:命令正文会进模型上下文与会话事件流)。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// CustomCommand 一条项目命令:Name 不含斜杠;Desc 首行说明;Template 提示模板。
type CustomCommand struct {
	Name     string
	Desc     string
	Template string
}

// CustomCommandsDir 项目命令目录(相对沙箱根)。
const CustomCommandsDir = ".minicode/commands"

var placeholderRe = regexp.MustCompile(`\{\{([^{}]*)\}\}`)

// LoadCustomCommands 加载并校验项目命令。
// builtinNames 是内置命令名集合(不含斜杠),由调用方传入——config 不认识 main 的表。
// 目录不存在 / 开关关闭 → 零开销返回 nil,nil。
func LoadCustomCommands(base string, builtinNames map[string]bool) ([]CustomCommand, error) {
	spec, err := LoadAgent()
	if err != nil {
		return nil, err
	}
	if !spec.CustomCommands {
		return nil, nil
	}
	dir := filepath.Join(base, CustomCommandsDir)
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读 %s: %w", dir, err)
	}
	var out []CustomCommand
	seen := map[string]bool{}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".md")
		if !validCommandName(name) {
			return nil, fmt.Errorf("%s: 命令名 %q 非法(只能用小写字母、数字、连字符)", e.Name(), name)
		}
		if builtinNames[name] || seen[name] {
			return nil, fmt.Errorf("%s: 命令名 /%s 与内置命令冲突", e.Name(), name)
		}
		data, readErr := os.ReadFile(filepath.Join(dir, e.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("读 %s: %w", e.Name(), readErr)
		}
		desc, body, parseErr := parseCommandFile(string(data))
		if parseErr != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), parseErr)
		}
		if phErr := checkPlaceholders(body, e.Name()); phErr != nil {
			return nil, phErr
		}
		out = append(out, CustomCommand{Name: name, Desc: desc, Template: strings.TrimSpace(body)})
		seen[name] = true
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func validCommandName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			continue
		}
		return false
	}
	return true
}

// parseCommandFile 首行 front-matter(description:)或 H1 为描述,其余为模板正文。
func parseCommandFile(data string) (desc, body string, err error) {
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		end := -1
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				end = i
				break
			}
		}
		if end < 0 {
			return "", "", fmt.Errorf("front-matter 未闭合(缺第二个 ---)")
		}
		for _, l := range lines[1:end] {
			if k, v, ok := strings.Cut(strings.TrimSpace(l), ":"); ok {
				if k == "description" || k == "desc" {
					desc = strings.Trim(strings.TrimSpace(v), `"'`)
				}
			}
		}
		if desc == "" {
			return "", "", fmt.Errorf("front-matter 缺 description 字段")
		}
		return desc, strings.Join(lines[end+1:], "\n"), nil
	}
	first := strings.TrimSpace(lines[0])
	if strings.HasPrefix(first, "# ") {
		return strings.TrimSpace(strings.TrimPrefix(first, "# ")), strings.Join(lines[1:], "\n"), nil
	}
	return "", "", fmt.Errorf("首行必须是 H1(# 描述)或 front-matter(---)")
}

// checkPlaceholders 未知占位符点名报错(加载时即失败,绝不静默留字面量)。
func checkPlaceholders(body, file string) error {
	for _, m := range placeholderRe.FindAllStringSubmatch(body, -1) {
		name := strings.TrimSpace(m[1])
		if name != "arg" && name != "selection" {
			return fmt.Errorf("%s: 未知占位符 {{%s}}(合法: arg|selection)", file, name)
		}
	}
	return nil
}

// ExpandCommand 展开模板:{{arg}} = 整段参数,{{selection}} = 预留位(当前为空)。
// 模板没有 {{arg}} 时参数不丢弃——接在模板尾(#55 验收:「/custom <参数>
// 参数接在模板后」;评审修复:原先静默吞掉,用户无感知)。
func ExpandCommand(template, arg string) string {
	s := strings.ReplaceAll(template, "{{arg}}", arg)
	s = strings.ReplaceAll(s, "{{selection}}", "")
	if arg != "" && !strings.Contains(template, "{{arg}}") {
		s = s + "\n" + arg
	}
	return strings.TrimSpace(s)
}

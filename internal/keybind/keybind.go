// Package keybind 是键位配置(#56)的单一事实来源:动作名、默认键位、键序列
// 解析/校验。模态内固定键(权限 y/a/N、菜单 ↑↓、取消 Esc、退出 Ctrl-C)
// 不在此列——它们不参与配置,文档明示。
package keybind

import (
	"fmt"
	"sort"
	"strings"
)

// Action 一个可配置动作:Name 即 [keys] 的 key,Spec 默认键,Label 面板显示名。
type Action struct {
	Name  string
	Spec  string
	Label string
}

// Actions 全部可配置动作(穷举校验的来源)。顺序即 /help 展示序。
var Actions = []Action{
	{"help", "?", "?"},
	{"mode", "shift+tab", "Shift+Tab"},
	{"redraw", "ctrl+l", "Ctrl-L"},
	{"newline", "ctrl+j", "Ctrl-J"},
	{"undo", "ctrl+/", "Ctrl-/"},
	{"editor", "ctrl+g", "Ctrl-G"},
	{"search", "ctrl+r", "Ctrl-R"},
	{"tool_view", "ctrl+o", "Ctrl-O"},
	{"todo", "ctrl+t", "Ctrl-T"},
	{"complete", "tab", "Tab"},
	{"word_left", "alt+b", "Alt-B"},
	{"word_right", "alt+f", "Alt-F"},
	{"word_delete", "alt+d", "Alt-D"},
	{"word_backspace", "alt+backspace", "Alt+Backspace"},
	{"kill_word", "ctrl+w", "Ctrl-W"},
	{"kill_to_start", "ctrl+u", "Ctrl-U"},
	{"kill_to_end", "ctrl+k", "Ctrl-K"},
	{"home", "home", "Home"},
	{"end", "end", "End"},
	{"page_up", "pageup", "PageUp"},
	{"page_down", "pagedown", "PageDown"},
}

// FixedSpecs 保留给模态/取消/退出的键,不接受 [keys] 覆盖。
var FixedSpecs = []string{"esc", "ctrl+c", "up", "down"}

// LegalActions 返回全部合法 action 名(排序后给报错提示用)。
func LegalActions() []string {
	out := make([]string, 0, len(Actions))
	for _, a := range Actions {
		out = append(out, a.Name)
	}
	sort.Strings(out)
	return out
}

// Defaults 返回 action → 默认规范键位。
func Defaults() map[string]string {
	out := make(map[string]string, len(Actions))
	for _, a := range Actions {
		out[a.Name] = a.Spec
	}
	return out
}

// HasAction 报告 action 名是否合法。
func HasAction(name string) bool {
	for _, a := range Actions {
		if a.Name == name {
			return true
		}
	}
	return false
}

// Parse 规范化并校验键序列,失败时返回点名错误。
// 支持 ctrl+x / alt+x / shift+tab / shift+enter 与具名键(enter、home、f1…)。
func Parse(spec string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(spec))
	if s == "" {
		return "", fmt.Errorf("键序列为空")
	}
	parts := strings.Split(s, "+")
	key := parts[len(parts)-1]
	mods := parts[:len(parts)-1]
	for _, m := range mods {
		if m != "ctrl" && m != "alt" && m != "shift" {
			return "", fmt.Errorf("键序列 %q 的修饰键 %q 非法(合法: ctrl|alt|shift)", spec, m)
		}
	}
	for i := 0; i < len(mods); i++ {
		for j := i + 1; j < len(mods); j++ {
			if mods[i] == mods[j] {
				return "", fmt.Errorf("键序列 %q 的修饰键 %q 重复", spec, mods[i])
			}
		}
	}
	if !validKey(key) {
		return "", fmt.Errorf("键序列 %q 的键 %q 非法(合法: a-z / 0-9 / / / enter|tab|esc|backspace|delete|home|end|pageup|pagedown|up|down|left|right|f1-f12)", spec, key)
	}
	return strings.Join(append(mods, key), "+"), nil
}

func validKey(k string) bool {
	if len(k) == 1 {
		r := rune(k[0])
		return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("?/[]-\\`", r)
	}
	switch k {
	case "enter", "tab", "esc", "backspace", "delete", "home", "end",
		"pageup", "pagedown", "up", "down", "left", "right":
		return true
	}
	if len(k) == 2 && k[0] == 'f' && k[1] >= '1' && k[1] <= '9' {
		return true
	}
	if len(k) == 3 && k[0] == 'f' && k[1] == '1' && (k[2] == '0' || k[2] == '1' || k[2] == '2') {
		return true
	}
	return false
}

// Display 把规范键序列转成面板显示形式("ctrl+j" → "Ctrl-J")。
func Display(spec string) string {
	parts := strings.Split(spec, "+")
	for i, p := range parts {
		switch p {
		case "ctrl":
			parts[i] = "Ctrl"
		case "alt":
			parts[i] = "Alt"
		case "shift":
			parts[i] = "Shift"
		case "pageup":
			parts[i] = "PageUp"
		case "pagedown":
			parts[i] = "PageDown"
		case "backspace":
			parts[i] = "Backspace"
		case "enter":
			parts[i] = "Enter"
		case "tab":
			parts[i] = "Tab"
		case "esc":
			parts[i] = "Esc"
		default:
			if len(p) == 1 && p[0] >= 'a' && p[0] <= 'z' {
				parts[i] = strings.ToUpper(p)
			}
		}
	}
	return strings.Join(parts, "-")
}

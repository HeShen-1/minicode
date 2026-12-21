package ui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// SanitizeBlock 在渲染边界净化不可信多行文本（模型正文、工具输出、报错信息）：
// 剥离 ANSI/OSC/DCS 等终端转义序列、BiDi 伪装控制符及 C0/C1 控制字符，仅保留换行。
func SanitizeBlock(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = ansi.Strip(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteByte('\n')
		case r == '\t':
			b.WriteString("    ")
		case isUnsafeControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SanitizeInline 净化不可信单行文本（路径、命令、工具摘要、错误标题），将换行折叠为空格。
func SanitizeInline(s string) string {
	cleaned := SanitizeBlock(s)
	if !strings.ContainsRune(cleaned, '\n') {
		return cleaned
	}
	parts := strings.Split(cleaned, "\n")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// isUnsafeControl 拦截 C0/C1 控制字符与 Unicode BiDi 方向覆盖字符，避免终端欺骗或错位。
func isUnsafeControl(r rune) bool {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return true
	}
	// BiDi override / isolate controls 与 Unicode 行/段分隔符（Trojan Source / 视觉与行注入防御）。
	if r == 0x2028 || r == 0x2029 || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
		return true
	}
	return unicode.Is(unicode.Cc, r)
}

// ToolDisplayName 把核心工具名归一为双语下稳定的英文展示名（蓝图 §5.1）。
func ToolDisplayName(raw string) string {
	clean := SanitizeInline(raw)
	switch strings.ToLower(clean) {
	case "read", "read_file":
		return "Read"
	case "edit", "edit_file":
		return "Edit"
	case "write", "write_file":
		return "Write"
	case "bash", "run_command", "shell":
		return "Bash"
	case "glob":
		return "Glob"
	case "grep":
		return "Grep"
	case "search":
		return "Search"
	case "task":
		return "Task"
	case "list_background", "command_list":
		return "Jobs"
	case "command_output":
		return "Output"
	default:
		if clean == "" {
			return "Tool"
		}
		return clean
	}
}

// FitWidth 把单行文本按可见列宽截断，保证宽字符与 ANSI 序列完整闭合。
func FitWidth(s string, width int) string {
	if width <= 0 {
		return s
	}
	if ansi.StringWidth(s) <= width {
		return s
	}
	if width == 1 {
		return ansi.Truncate(s, 1, "")
	}
	return ansi.Truncate(s, width, "…")
}

// FitPathLeft 从左侧裁剪长路径，保留尾部目录与文件名便于在窄屏下辨认。
func FitPathLeft(s string, width int) string {
	clean := SanitizeInline(s)
	if width <= 0 || ansi.StringWidth(clean) <= width {
		return clean
	}
	if width <= 2 {
		return FitWidth(clean, width)
	}
	w := ansi.StringWidth(clean)
	return ansi.TruncateLeft(clean, w-width+1, "…")
}

// WrapLines 按终端宽度安全折行（兼容 CJK 宽字符、emoji 与超长无空格串）。
func WrapLines(s string, width int) []string {
	if s == "" {
		return nil
	}
	if width <= 0 {
		return strings.Split(s, "\n")
	}
	rawLines := strings.Split(s, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if line == "" {
			out = append(out, "")
			continue
		}
		if ansi.StringWidth(line) <= width {
			out = append(out, line)
			continue
		}
		wrapped := ansi.Wrap(line, width, " ")
		for _, wl := range strings.Split(wrapped, "\n") {
			if ansi.StringWidth(wl) > width {
				hard := ansi.Hardwrap(wl, width, true)
				out = append(out, strings.Split(hard, "\n")...)
			} else {
				out = append(out, wl)
			}
		}
	}
	return out
}

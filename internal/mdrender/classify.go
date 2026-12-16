package mdrender

import (
	"path/filepath"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/theme"
)

// codeKind 是行内反引号片段的语义类别：避免全屏关键信息清一色变黄，
// 让文件、命令、代码符号、议题/状态各自落在清晰可辨的语义色上。
type codeKind uint8

const (
	codeSymbol codeKind = iota // 默认：标识符、函数、结构体、配置键、提交哈希
	codeFile                   // 文件路径、目录、常见文件名/后缀
	codeCmd                    // Shell 命令、CLI 选项旗标、/slash 命令
	codeIssue                  // #108、PR #110、P1/P2/P3、版本号
	codeOk                     // PASS / OK / exit 0
	codeErr                    // FAIL / ERR / PANIC / P0 / exit N(N!=0)
)

var knownCommands = map[string]bool{
	"awk": true, "bash": true, "cargo": true, "cat": true, "cd": true,
	"chmod": true, "cp": true, "curl": true, "docker": true, "env": true,
	"find": true, "gh": true, "git": true, "go": true, "gofmt": true,
	"grep": true, "head": true, "kubectl": true, "ls": true, "make": true,
	"minicode": true, "mkdir": true, "mv": true, "node": true, "npm": true,
	"orca": true, "pnpm": true, "pytest": true, "python": true, "python3": true,
	"rg": true, "rm": true, "sed": true, "sh": true, "sort": true,
	"tail": true, "tmux": true, "wc": true, "yarn": true, "zsh": true,
}

var knownFileExts = map[string]bool{
	".c": true, ".cc": true, ".cpp": true, ".css": true, ".env": true,
	".go": true, ".h": true, ".html": true, ".ini": true, ".java": true,
	".js": true, ".json": true, ".jsonl": true, ".jsx": true, ".lock": true,
	".log": true, ".md": true, ".mjs": true, ".mod": true, ".png": true,
	".py": true, ".rs": true, ".sh": true, ".sql": true, ".sum": true,
	".svg": true, ".toml": true, ".ts": true, ".tsx": true, ".txt": true,
	".xml": true, ".yaml": true, ".yml": true,
}

var knownFileNames = map[string]bool{
	"Dockerfile": true, "LICENSE": true, "Makefile": true, "README": true,
}

// classifyCode 按常见编程语境把行内反引号文本分成文件/命令/议题/状态/符号，
// 零正则开销，纯内存判定。
func classifyCode(raw string) codeKind {
	s := strings.TrimSpace(raw)
	if s == "" {
		return codeSymbol
	}
	upper := strings.ToUpper(s)
	switch upper {
	case "PASS", "OK", "SUCCESS", "GREEN", "EXIT 0":
		return codeOk
	case "FAIL", "FAILED", "ERR", "ERROR", "PANIC", "SIGSEGV", "P0":
		return codeErr
	}
	if strings.HasPrefix(s, "exit ") && s != "exit 0" {
		return codeErr
	}
	if isIssueOrTag(s) {
		return codeIssue
	}
	if isCommandSpan(s) {
		return codeCmd
	}
	if isFileSpan(s) {
		return codeFile
	}
	return codeSymbol
}

func isIssueOrTag(s string) bool {
	if s == "P1" || s == "P2" || s == "P3" {
		return true
	}
	if strings.HasPrefix(s, "#") && len(s) > 1 && isAllDigits(s[1:]) {
		return true
	}
	if strings.HasPrefix(s, "PR #") && len(s) > 4 && isAllDigits(s[4:]) {
		return true
	}
	// 版本号 v0.2.0
	if len(s) >= 4 && s[0] == 'v' && s[1] >= '0' && s[1] <= '9' && strings.Contains(s, ".") {
		return true
	}
	return false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isCommandSpan(s string) bool {
	if strings.HasPrefix(s, "$ ") || strings.HasPrefix(s, "! ") {
		return true
	}
	// CLI 选项旗标（如 --theme、--race、-count=1）
	if strings.HasPrefix(s, "--") && len(s) > 2 && unicode.IsLetter(rune(s[2])) {
		return true
	}
	if strings.HasPrefix(s, "-") && len(s) >= 2 && unicode.IsLetter(rune(s[1])) && !strings.Contains(s, "/") {
		return true
	}
	// 单个斜杠命令（如 /theme、/undo、/resume），排除多段绝对路径（如 /home/river/a.go）
	if strings.HasPrefix(s, "/") && !strings.Contains(s[1:], "/") && !strings.Contains(s, ".") {
		fields := strings.Fields(s)
		if len(fields) >= 1 && len(fields[0]) > 1 {
			return true
		}
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	first := fields[0]
	if knownCommands[first] {
		return true
	}
	// 常见脚本执行 ./scripts/check.sh、./bin/minicode
	if strings.HasPrefix(first, "./") && (len(fields) > 1 || strings.HasSuffix(first, ".sh")) {
		return true
	}
	return false
}

func isFileSpan(s string) bool {
	if strings.Contains(s, "://") {
		return false // URL 不算本地文件
	}
	// 去掉可能附带的 :行号 或 (说明)
	head := s
	if idx := strings.IndexAny(head, " \t"); idx >= 0 {
		return false // 含空格一般不是纯路径
	}
	if colon := strings.IndexByte(head, ':'); colon > 0 {
		head = head[:colon]
	}
	if knownFileNames[head] {
		return true
	}
	// 目录路径（cmd/、internal/tui/）或带路径分隔符的相对/绝对路径
	if strings.Contains(head, "/") {
		// 排除类似 "gofmt/build/vet" 这种中文/枚举并列斜杠（不含点、无尾斜杠且首段不是常见目录）
		if strings.HasSuffix(head, "/") || strings.Contains(head, ".") ||
			strings.HasPrefix(head, "./") || strings.HasPrefix(head, "../") || strings.HasPrefix(head, "/") ||
			strings.HasPrefix(head, "cmd/") || strings.HasPrefix(head, "internal/") ||
			strings.HasPrefix(head, "docs/") || strings.HasPrefix(head, "scripts/") ||
			strings.HasPrefix(head, "pkg/") || strings.HasPrefix(head, "src/") ||
			strings.HasPrefix(head, "test/") {
			return true
		}
	}
	ext := strings.ToLower(filepath.Ext(head))
	return ext != "" && knownFileExts[ext]
}

// codeStyles 从主题现有令牌派生分类行内码样式；plain 主题全无色，保持纯结构零 SGR。
type codeStyles struct {
	file, cmd, symbol, issue, ok, err lipgloss.Style
}

func codeStylesOf(th theme.Theme) codeStyles {
	inl := func(color string) lipgloss.Style {
		s := lipgloss.NewStyle().Inline(true)
		if color != "" {
			s = s.Foreground(lipgloss.Color(color))
		}
		return s
	}
	// plain 主题或无主题强调色时保持零颜色，守住 plain 纯结构契约。
	if th.Name == "plain" || th.Colors.Accent == "" {
		plain := inl("")
		return codeStyles{file: plain, cmd: plain, symbol: plain, issue: plain, ok: plain, err: plain}
	}
	pick := func(candidates ...string) string {
		for _, c := range candidates {
			if c != "" {
				return c
			}
		}
		return th.Colors.Accent
	}
	return codeStyles{
		file:   inl(pick(th.ToolColors["read_file"], th.StatusChips["model"], th.Colors.Accent)),
		cmd:    inl(pick(th.ToolColors["bash"], th.Colors.Warn, th.Colors.Accent)),
		symbol: inl(pick(th.SyntaxString, th.ToolColors["write_file"], th.Colors.Ok, th.Colors.Accent)),
		issue:  inl(pick(th.ToolColors["edit_file"], th.Colors.Warn, th.Colors.Accent)),
		ok:     inl(pick(th.Colors.Ok, th.Colors.Accent)),
		err:    inl(pick(th.Colors.Err, th.Colors.Accent)),
	}
}

func (c codeStyles) render(raw string) string {
	switch classifyCode(raw) {
	case codeFile:
		return c.file.Render(raw)
	case codeCmd:
		return c.cmd.Render(raw)
	case codeIssue:
		return c.issue.Render(raw)
	case codeOk:
		return c.ok.Render(raw)
	case codeErr:
		return c.err.Render(raw)
	default:
		return c.symbol.Render(raw)
	}
}

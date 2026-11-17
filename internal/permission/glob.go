package permission

import (
	"fmt"
	"path/filepath"
	"strings"
)

// GlobMatch 以 gitignore 风格匹配 path(相对路径用 "/" 分隔):
//   - 含 "/" 的模式对整条路径匹配;"**" 段吞任意层(含零层)
//   - 不含 "/" 的模式对任意段边界后缀命中(gitignore 基名规则:"*.env" 命中 secrets/prod.env)
//   - "*" 段内吞字符不跨段;"?" 单字符;"[abc]"/"[a-z]"/"[!abc]" 字符类
//   - 尾随 "/" 视为目录内容(等价 "dir/**")
func GlobMatch(pattern, path string) bool {
	pattern = strings.TrimPrefix(pattern, "./")
	// 绝对路径两侧都剥掉开头 "/" 再切段,语义不变、段落对齐
	pattern = strings.TrimPrefix(pattern, "/")
	path = strings.TrimPrefix(path, "/")
	if strings.HasSuffix(pattern, "/") {
		pattern += "**"
	}
	patSegs := strings.Split(pattern, "/")
	pathSegs := strings.Split(strings.Trim(path, "/"), "/")
	if strings.Contains(pattern, "/") {
		return matchSegs(patSegs, pathSegs)
	}
	// 无斜杠模式:任意段边界后缀命中
	for i := range pathSegs {
		if matchSegs(patSegs, pathSegs[i:]) {
			return true
		}
	}
	return false
}

// ValidateGlob 校验模式语法:字符类必须闭合。加载配置时把关,
// 不让半残模式(如 "[unclosed")静默变成"永远匹配不到"。
func ValidateGlob(pattern string) error {
	inClass := false
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '[':
			if inClass { // 嵌套 '[' 视为新类开头(gitignore 同款宽松)
				inClass = true
				continue
			}
			inClass = true
			if i+1 < len(pattern) && (pattern[i+1] == '!' || pattern[i+1] == '^') {
				i++
			}
			if i+1 < len(pattern) && pattern[i+1] == ']' { // "[]" 开头是字面 ']'
				i++
			}
		case ']':
			if inClass {
				inClass = false
			}
		case '\\':
			i++
		}
	}
	if inClass {
		return fmt.Errorf("glob 模式 %q 字符类未闭合", pattern)
	}
	return nil
}

// matchSegs 逐段匹配:** 段吞任意层(含零层),其余段一一对应。
func matchSegs(pat, path []string) bool {
	switch {
	case len(pat) == 0:
		return len(path) == 0
	case pat[0] == "**":
		// 末尾 **(如 "dir/**")= 目录内容,要求至少还有一层;
		// 中间 ** 吞 0..n 层("a/**/b" 命中 "a/b")
		if len(pat) == 1 {
			return len(path) > 0
		}
		for i := 0; i <= len(path); i++ {
			if matchSegs(pat[1:], path[i:]) {
				return true
			}
		}
		return false
	case len(path) == 0:
		return false
	default:
		return matchSegment(pat[0], path[0]) && matchSegs(pat[1:], path[1:])
	}
}

// matchSegment 单段匹配:* 吞任意字符(不含 /),? 单字符,[...] 字符类。
// 经典回溯:遇到 * 尝试吞 0..n 个字符。
func matchSegment(pat, s string) bool {
	for {
		if pat == "" {
			return s == ""
		}
		switch pat[0] {
		case '*':
			// 连续 * 合一;* 后为空则必中
			for len(pat) > 0 && pat[0] == '*' {
				pat = pat[1:]
			}
			if pat == "" {
				return true
			}
			for i := 0; i <= len(s); i++ {
				if matchSegment(pat, s[i:]) {
					return true
				}
			}
			return false
		case '?':
			if s == "" {
				return false
			}
			pat, s = pat[1:], s[1:]
		case '[':
			if s == "" {
				return false
			}
			n, ok := matchClass(pat, s[0])
			if !ok {
				return false
			}
			pat, s = pat[n:], s[1:]
		default:
			if s == "" || pat[0] != s[0] {
				return false
			}
			pat, s = pat[1:], s[1:]
		}
	}
}

// matchClass 匹配字符类 pat 开头的 [...] 与字节 c;返回类整体长度与是否命中。
// 语法:[abc] [a-z] [!abc] / [^abc];未闭合时 '[' 按字面处理(语法校验在 ValidateGlob)。
func matchClass(pat string, c byte) (int, bool) {
	i := 1 // 跳过 '['
	negate := false
	if i < len(pat) && (pat[i] == '!' || pat[i] == '^') {
		negate = true
		i++
	}
	if i < len(pat) && pat[i] == ']' { // 开头 ']' 是字面量
		if c == ']' {
			return i + 1, !negate
		}
		i++
	}
	matched := false
	for i < len(pat) && pat[i] != ']' {
		lo := pat[i]
		if pat[i] == '\\' && i+1 < len(pat) { // 类内转义
			i++
			lo = pat[i]
		}
		hi := lo
		if i+2 < len(pat) && pat[i+1] == '-' && pat[i+2] != ']' {
			i += 2
			hi = pat[i]
		}
		if lo <= c && c <= hi {
			matched = true
		}
		i++
	}
	if i >= len(pat) { // 未闭合:按字面 '[' 处理
		return 0, pat != "" && c == '['
	}
	return i + 1, matched != negate
}

// matchProtect 报告写入路径是否命中禁写 glob;返回命中的规则便于报错定位。
// 相对模式对 RelPath 匹配,绝对模式对 AbsPath 匹配;命中任意一条即拒。
func matchProtect(patterns []string, rel, abs string) (string, bool) {
	rel = filepath.ToSlash(rel)
	abs = filepath.ToSlash(abs)
	for _, p := range patterns {
		if filepath.IsAbs(p) {
			if GlobMatch(p, abs) {
				return p, true
			}
			continue
		}
		if GlobMatch(p, rel) {
			return p, true
		}
	}
	return "", false
}

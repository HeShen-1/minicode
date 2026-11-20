// Package syntax 极简词法器(#56):按扩展名白名单(md/go/py/ts)把一行切成
// keyword / string / comment / plain 四类 token。其余扩展名一律 plain。
// 不再拆分下去(白名单四类够用);保留原文逐字,只给 token 分类,着色交给主题。
package syntax

import (
	"path/filepath"
	"strings"
)

// Lang 按文件扩展名返回词法语言;不在白名单返回空串(纯文本)。
func Lang(path string) string {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	switch ext {
	case "md", "go", "py", "ts":
		return ext
	}
	return ""
}

// Token 一段原文 + 它的语义类别(keyword|string|comment|plain)。
type Token struct {
	Text string
	Kind string
}

// Tokens 把一行切成 token。lines 独立处理(不跨行维护块注释状态,够用且无状态)。
func Tokens(line, lang string) []Token {
	switch lang {
	case "md", "go", "py", "ts":
	default:
		lang = "" // 白名单外一律纯文本
	}
	if lang == "" || line == "" {
		return []Token{{Text: line, Kind: "plain"}}
	}
	switch lang {
	case "md":
		return mdTokens(line)
	default:
		return codeTokens(line, lang)
	}
}

func mdTokens(line string) []Token {
	trimmed := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ">") ||
		strings.HasPrefix(trimmed, "```") {
		return []Token{{Text: line, Kind: "keyword"}}
	}
	return splitStrings(line, '`')
}

// codeTokens 通用代码词法:行注释优先,其次字符串,最后关键字。
// 注释标记必须落在字符串之外(评审 #56 修复):URL 字面量 "https://…"
// 里的 "//" 与 py 的整除 "a // b" 都不该把后半行染成注释——py 的行注释
// 只有 "#"。
func codeTokens(line, lang string) []Token {
	markers := []string{"//"}
	if lang == "py" {
		markers = []string{"#"}
	}
	if i := commentCut(line, markers); i >= 0 {
		return append(codeNoComment(line[:i], lang), Token{Text: line[i:], Kind: "comment"})
	}
	return codeNoComment(line, lang)
}

// commentCut 找字符串定界之外第一个行注释标记在原行中的下标;没有返回 -1。
// 定界内的标记不算——先越过 '"'/'\'' 再比对。标记与定界都是 ASCII,逐字节
// 扫描不会劈开多字节 UTF-8(续字节的最高位恒为 1,不与 ASCII 撞)。
func commentCut(line string, markers []string) int {
	best := -1
	inStr := false
	var q byte
	for i := 0; i < len(line); {
		c := line[i]
		switch {
		case inStr:
			if c == '\\' && i+1 < len(line) {
				i += 2 // 转义对:跳过被转义的字符
				continue
			}
			if c == q {
				inStr = false
			}
			i++
		case c == '"' || c == '\'':
			inStr, q = true, c
			i++
		default:
			for _, m := range markers {
				if strings.HasPrefix(line[i:], m) && (best < 0 || i < best) {
					best = i
				}
			}
			i++
		}
	}
	return best
}

func codeNoComment(s, lang string) []Token {
	var out []Token
	for _, t := range splitStrings(s, '"', '\'') {
		if t.Kind == "plain" {
			out = append(out, splitKeywords(t.Text, lang)...)
		} else {
			out = append(out, t)
		}
	}
	return out
}

// splitKeywords 把一段 plain 文本按关键字切成多段(返回 []Token)。
func splitKeywords(s, lang string) []Token {
	words := keywords(lang)
	var out []Token
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			out = append(out, Token{Text: buf.String(), Kind: "plain"})
			buf.Reset()
		}
	}
	for i := 0; i < len(s); {
		matched := ""
		for _, w := range words {
			if strings.HasPrefix(s[i:], w) && (i+len(w) == len(s) || !isIdent(s[i+len(w)])) {
				if len(w) > len(matched) {
					matched = w
				}
			}
		}
		if matched != "" {
			flush()
			out = append(out, Token{Text: matched, Kind: "keyword"})
			i += len(matched)
			continue
		}
		buf.WriteByte(s[i])
		i++
	}
	flush()
	if len(out) == 0 {
		return []Token{{Text: s, Kind: "plain"}}
	}
	return out
}

func keywords(lang string) []string {
	base := []string{"func", "return", "if", "else", "for", "range", "var", "const", "type", "struct",
		"import", "package", "map", "go", "defer", "switch", "case", "default", "break", "continue"}
	switch lang {
	case "py":
		return append(base, "def", "class", "lambda", "with", "as", "in", "not", "and", "or", "None", "True", "False", "from", "pass")
	case "ts":
		return append(base, "function", "let", "class", "interface", "export", "import", "from", "async", "await", "new", "this", "null", "undefined", "true", "false")
	default:
		return base
	}
}

// splitStrings 按引号切字符串;支持同一个主引号与可选次引号,保留定界符。
func splitStrings(s string, quotes ...rune) []Token {
	var out []Token
	var buf strings.Builder
	flush := func(kind string) {
		if buf.Len() > 0 {
			out = append(out, Token{Text: buf.String(), Kind: kind})
			buf.Reset()
		}
	}
	for i := 0; i < len(s); {
		q := rune(s[i])
		isQuote := false
		for _, want := range quotes {
			if q == want {
				isQuote = true
				break
			}
		}
		if !isQuote {
			buf.WriteByte(s[i])
			i++
			continue
		}
		flush("plain")
		start := i
		i++
		for i < len(s) {
			if s[i] == byte(q) {
				i++
				break
			}
			if s[i] == '\\' && i+1 < len(s) {
				i += 2
				continue
			}
			i++
		}
		out = append(out, Token{Text: s[start:i], Kind: "string"})
	}
	flush("plain")
	if len(out) == 0 {
		return []Token{{Text: s, Kind: "plain"}}
	}
	return out
}

func isIdent(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

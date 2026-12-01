package tui

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// pathPattern 匹配常见源码/文本文件路径(含中文),用于工具行/错误行链接化。
// \p{Han} 覆盖全部 CJK 区段(评审修复:此前的字符类把 \\-\x{4e00} 解析成
// 0x5C–U+4E00 区间,只有「一」恰好命中,「演」「文」等全部漏网);
// 显式转义的 \- 是分隔符,不再与邻位组成区间。假名/谚文一并放行。
const pathPattern = `(?:[A-Za-z0-9_./\\\-\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}]+)\.(?:go|md|txt|js|ts|jsx|tsx|py|rb|rs|c|h|cc|java|json|ya?ml|toml|sh|html|css|sql)\b`

// LinkifyPaths 把纯文本里的文件路径包成 OSC 8 超链接;关闭时原样返回。
// 链接开关与基路径由调用方显式传入(#88):组件不读全局,历史 / 管道路径
// 经 cmd/minicode 的同名适配器快照全局后转发——全仓只有这一份实现。
func LinkifyPaths(s, base string, on bool) string {
	if !on || s == "" {
		return s
	}
	// 每次调用现编译:internal/tui 不设任何包级 var(ADR-0001:组件不读全局,
	// 测试不必先复位全局),编译好的 *regexp.Regexp 放不进 const。实测一次
	// 编译 ≈17µs;链接化只在构行时发生(开始 / 完成 / 流式刷新 ≥80ms 节流),
	// 重画用存好的块原文、不再经过这里,且放在提前返回之后——关闭时零开销。
	return linkifyWith(regexp.MustCompile(pathPattern), s, base)
}

// LinkInput 把工具入参里的路径串包成 OSC 8(复制一份,不改原 map)。
func LinkInput(input map[string]any, base string, on bool) map[string]any {
	if !on || len(input) == 0 {
		return input
	}
	// 同 LinkifyPaths:无包级 var 可放缓存的正则,但一个 map 只编译一次,
	// 逐值复用,不让每个键都重编译(见那里的说明)。
	re := regexp.MustCompile(pathPattern)
	out := make(map[string]any, len(input))
	for k, v := range input {
		if s, ok := v.(string); ok {
			out[k] = linkifyWith(re, s, base)
		} else {
			out[k] = v
		}
	}
	return out
}

// linkifyWith 用调用方编译好的路径正则做链接化;空串原样返回(关闭的情形
// 两个入口都已提前返回,这里不再判)。
func linkifyWith(re *regexp.Regexp, s, base string) string {
	if s == "" {
		return s
	}
	return re.ReplaceAllStringFunc(s, func(path string) string {
		target := fileURLForPath(path, base)
		if target == "" {
			return path
		}
		// OSC 8: ESC]8;;<url> ESC\ <可见文本> ESC]8;; ESC\
		return "\x1b]8;;" + target + "\x1b\\" + path + "\x1b]8;;\x1b\\"
	})
}

// fileURLForPath 相对路径按沙箱根解析成绝对 file:// URL,逐段百分号编码
// (空格/中文/特殊字符),保证 kitty/iTerm 可点。
func fileURLForPath(path, base string) string {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(base, path)
	}
	abs = filepath.Clean(abs)
	parts := strings.Split(filepath.ToSlash(abs), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "file://" + strings.Join(parts, "/")
}

// notify.go — 终端标题、BEL 与 OSC 8 文件链接(#46)。
// 三者都是 TTY 专属:非 TTY 一律 no-op,管道/评测输出逐字节不变。
package main

import (
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// notifier 持单一出口与去重状态。标题只在 TTY 设置,退出恢复启动快照。
type notifier struct {
	mu      sync.Mutex
	out     io.Writer
	enabled bool            // TTY && 未整体禁用
	titleOn bool            // [ui].set_title
	bell    string          // "always" | "never"
	initial string          // 启动标题快照(无法读取时为空 → 退出设空)
	titled  bool            // 是否真的设过标题(避免没设就恢复)
	rung    map[string]bool // 同一事件只响一次
}

func newNotifier(out io.Writer, tty bool) *notifier {
	return &notifier{out: out, enabled: tty, bell: "always", rung: make(map[string]bool)}
}

// SetTitle OSC 0:minicode · <model> · <cwd 短形>。启动/热切/会话切换刷新。
func (n *notifier) SetTitle(model, cwd string) {
	if n == nil || !n.enabled || !n.titleOn {
		return
	}
	title := "minicode · " + model + " · " + cwd
	n.mu.Lock()
	defer n.mu.Unlock()
	fmt.Fprintf(n.out, "\x1b]0;%s\x07", title)
	n.titled = true
}

// RestoreTitle 退出恢复到启动快照(无快照设空)。幂等,只在真设过时才写。
func (n *notifier) RestoreTitle() {
	if n == nil || !n.enabled || !n.titleOn {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.titled {
		return
	}
	fmt.Fprintf(n.out, "\x1b]0;%s\x07", n.initial)
	n.titled = false
}

// Bell 响铃一次(key 去重)。回合完成、权限等待超时各用不同 key。
func (n *notifier) Bell(key string) {
	if n == nil || !n.enabled || n.bell == "never" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.rung[key] {
		return
	}
	n.rung[key] = true
	_, _ = io.WriteString(n.out, "\a")
}

// ClearBell 允许同一 key 下次再响(新一轮/新一次权限问询)。
func (n *notifier) ClearBell(key string) {
	if n == nil {
		return
	}
	n.mu.Lock()
	delete(n.rung, key)
	n.mu.Unlock()
}

// ===== OSC 8 文件链接 =====

var (
	hyperlinksOn bool
	linkBase     string
)

// setLinkContext 启动时装配(#46):非 TTY/配置关闭则整段 no-op。
func setLinkContext(base string, on bool) {
	linkBase, hyperlinksOn = base, on
}

// pathPattern 匹配常见源码/文本文件路径(含中文),用于工具行/错误行链接化。
// \p{Han} 覆盖全部 CJK 区段(评审修复:此前的字符类把 \\-\x{4e00} 解析成
// 0x5C–U+4E00 区间,只有「一」恰好命中,「演」「文」等全部漏网);
// 显式转义的 \- 是分隔符,不再与邻位组成区间。假名/谚文一并放行。
var pathPattern = regexp.MustCompile(`(?:[A-Za-z0-9_./\\\-\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}]+)\.(?:go|md|txt|js|ts|jsx|tsx|py|rb|rs|c|h|cc|java|json|ya?ml|toml|sh|html|css|sql)\b`)

// linkifyPaths 把纯文本里的文件路径包成 OSC 8 超链接;关闭时原样返回。
func linkifyPaths(s string) string {
	if !hyperlinksOn || s == "" {
		return s
	}
	return pathPattern.ReplaceAllStringFunc(s, func(path string) string {
		target := fileURLForPath(path)
		if target == "" {
			return path
		}
		// OSC 8: ESC]8;;<url> ESC\ <可见文本> ESC]8;; ESC\
		return "\x1b]8;;" + target + "\x1b\\" + path + "\x1b]8;;\x1b\\"
	})
}

// linkToolInput 把工具入参里的路径串包成 OSC 8(复制一份,不改原 map)。
func linkToolInput(input map[string]any) map[string]any {
	if !hyperlinksOn || len(input) == 0 {
		return input
	}
	out := make(map[string]any, len(input))
	for k, v := range input {
		if s, ok := v.(string); ok {
			out[k] = linkifyPaths(s)
		} else {
			out[k] = v
		}
	}
	return out
}

// fileURLForPath 相对路径按沙箱根解析成绝对 file:// URL,逐段百分号编码
// (空格/中文/特殊字符),保证 kitty/iTerm 可点。
func fileURLForPath(path string) string {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(linkBase, path)
	}
	abs = filepath.Clean(abs)
	parts := strings.Split(filepath.ToSlash(abs), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "file://" + strings.Join(parts, "/")
}

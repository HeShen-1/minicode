package main

import (
	"strings"
	"testing"
)

// ansiStrip 剥 CSI + OSC(评审 P1):OSC 8 链接包裹剥掉、可见文本保留。
// 动机:#46 后工具行普遍带链接,OSC 不剥会泄进查看器与 [ 灌回的 scrollback,
// 宽度计算也会把 URL 字节当可见宽度。
func TestAnsiStripOSC(t *testing.T) {
	link := "\x1b]8;;file:///a/b.go\x1b\\b.go\x1b]8;;\x1b\\"
	if got := ansiStrip(link + " 改好了"); got != "b.go 改好了" {
		t.Fatalf("OSC 8 应剥包裹留正文, got %q", got)
	}
	if got := ansiStrip("\x1b]0;minicode\x07正文"); got != "正文" {
		t.Fatalf("BEL 终界的 OSC 应剥掉, got %q", got)
	}
	if got := ansiStrip("\x1b[31m红\x1b[0m"); got != "红" {
		t.Fatalf("SGR 照旧剥, got %q", got)
	}
	if got := ansiStrip("\x1b]8;;file:///x"); got != "" {
		t.Fatalf("无终界 OSC 应整段丢弃, got %q", got)
	}
	if strings.ContainsAny(ansiStrip(link), "\x1b\x07") {
		t.Fatal("剥完不该残留控制字节")
	}
}

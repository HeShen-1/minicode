//go:build !linux

// 非 Linux 平台的 cbreak 兜底:不支持就返回 nil,REPL 退回逐行 Scanner
// 路径(功能齐全,只是没有 Shift+Tab 换档与 bracketed paste)。
package main

// enableCbreak 恒失败:非 Linux 平台不做 termios 改写。
func enableCbreak(fd uintptr) func() { return nil }

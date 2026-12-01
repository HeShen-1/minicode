package tui

import (
	"strings"
	"testing"
)

// file URL:空格/中文路径逐段百分号编码(#46)。随 fileURLForPath 从
// cmd/minicode/notify_test.go 迁入(#88),期望不变,基路径改显式传入。
func TestFileURLForPath(t *testing.T) {
	got := fileURLForPath("内部/文件 一.go", "/home/river/我的 项目")
	if !strings.Contains(got, "file:///home/river/") || strings.Contains(got, " ") || strings.Contains(got, "我") {
		t.Fatalf("应百分号编码空格/中文, got %q", got)
	}
	if !strings.Contains(got, "%E6%88%91") {
		t.Fatalf("中文应 UTF-8 百分号编码, got %q", got)
	}
	// 绝对路径不重复拼接 base。
	abs := fileURLForPath("/tmp/a b.md", "/home/river/我的 项目")
	if !strings.HasPrefix(abs, "file:///tmp/") || strings.Contains(abs, " ") {
		t.Fatalf("绝对路径, got %q", abs)
	}
}

package main

import (
	"strings"
	"testing"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
)

// 权限模态:标题/命令/原因/diff/三选项/键位提示都在,行数不超过保留区,
// 所有行等宽。
func TestRenderPermissionModal(t *testing.T) {
	th := theme.Spectrum()
	rows := renderPermission(th, 80, permission.Request{
		Tool:    "run_command",
		Command: "rm -rf build",
		Diff:    "-old\n+new",
	}, "危险命令需确认", 0, false)
	if len(rows) > permModalRows {
		t.Fatalf("模态不得超过 %d 行, got %d", permModalRows, len(rows))
	}
	joined := ansiStrip(strings.Join(rows, "\n"))
	for _, want := range []string{"需要确认", "run_command", "rm -rf build", "危险命令需确认", "-old", "+new", "允许一次", "总是允许", "拒绝", "Esc 拒绝"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("模态缺少 %q: %q", want, joined)
		}
	}
	w := uniseg.StringWidth(ansiStrip(rows[0]))
	for i, r := range rows {
		if got := uniseg.StringWidth(ansiStrip(r)); got != w {
			t.Logf("row %d width=%d raw=%q", i, got, ansiStrip(r))
			t.Fatalf("第 %d 行宽 %d ≠ %d: %q", i, got, w, ansiStrip(r))
		}
	}
}

// 文件请求没有命令时显示路径;大文件摘要只占一行。
func TestRenderPermissionFileSummary(t *testing.T) {
	th := theme.Phosphor()
	rows := renderPermission(th, 70, permission.Request{
		Tool:    "write_file",
		RelPath: "docs/a.md",
		Diff:    "(已修改：1200 行 → 1300 行)",
	}, "", 2, false)
	joined := ansiStrip(strings.Join(rows, "\n"))
	if !strings.Contains(joined, "docs/a.md") || !strings.Contains(joined, "1200 行") {
		t.Fatalf("路径与摘要应显示, got %q", joined)
	}
	if strings.Contains(joined, "+") && strings.Contains(joined, "-1") {
		t.Fatalf("摘要模式不该倾倒全文: %q", joined)
	}
}

// default 档不消费 allow_commands:键位提示行改为事先说明 a 仅本次、指路 work。
func TestRenderPermissionAlwaysIgnoredHint(t *testing.T) {
	th := theme.Spectrum()
	req := permission.Request{Tool: "run_command", Command: "ls"}
	joined := ansiStrip(strings.Join(renderPermission(th, 80, req, "需确认", 1, true), "\n"))
	for _, want := range []string{"a 仅本次生效", "Shift+Tab 切 work"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("default 档提示缺少 %q: %q", want, joined)
		}
	}
	plain := ansiStrip(strings.Join(renderPermission(th, 80, req, "需确认", 1, false), "\n"))
	if strings.Contains(plain, "仅本次") {
		t.Fatalf("非 default 档不应出现降级提示: %q", plain)
	}
}

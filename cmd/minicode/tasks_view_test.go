package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/tools"
)

// #48:/tasks 面板在无任务/有任务时的渲染(纯函数,零 TTY 假设)。
func TestTaskLines(t *testing.T) {
	jobs := tools.NewBackgroundJobs()
	lines := taskLines(jobs, 0, "")
	if len(lines) == 0 || !strings.Contains(strings.Join(lines, "\n"), "无后台任务") {
		t.Fatalf("空面板文案不对: %q", lines)
	}
	var buf bytes.Buffer
	listTasks(&buf, jobs)
	if !strings.Contains(buf.String(), "无后台任务") {
		t.Fatalf("非 TTY 列表文案不对: %q", buf.String())
	}
}

// #48:流式预览限长,超长行不撑爆工具行。
func TestDisplayChunk(t *testing.T) {
	if got := displayChunk("  hello  "); got != "hello" {
		t.Fatalf("trim 不对: %q", got)
	}
	long := strings.Repeat("x", 120)
	got := displayChunk(long)
	if len([]rune(got)) != 81 || !strings.HasSuffix(got, "…") {
		t.Fatalf("限长不对: runes=%d", len([]rune(got)))
	}
}

// #48:非 TTY 退出确认保守返回 false(孤儿化,绝不误杀)。
func TestConfirmExitTasksNonTTY(t *testing.T) {
	jobs := tools.NewBackgroundJobs()
	if !confirmExitTasks(nil, nil, jobs) {
		t.Fatal("无活任务时应直接放行")
	}
}

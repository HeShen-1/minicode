package main

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
)

func testToolView(t *testing.T) (*toolView, *transcript) {
	t.Helper()
	withTheme(t, theme.Spectrum())
	trans := newTranscript(&bytes.Buffer{}, 2, 40)
	return newToolView(trans, func() int { return 80 }, "/tmp"), trans
}

func transText(trans *transcript) string {
	trans.mu.Lock()
	defer trans.mu.Unlock()
	var lines []string
	for _, b := range trans.blocks {
		lines = append(lines, b.raw)
	}
	return strings.Join(lines, "\n")
}

// #49:嵌套块生命周期:标题原地更新(轮次→完成)+ 明细子块 + 报告。
func TestTaskProgressNestedLifecycle(t *testing.T) {
	tv, trans := testToolView(t)
	tv.TaskStart(1, "调查 foo 的圈复杂度")
	tv.TaskTurn(1, 1)
	tv.TaskTool(1, "read_file", map[string]any{"command": "cat foo.go"})
	tv.TaskDone(1, "结论:圈复杂度 7", false, false)

	text := transText(trans)
	// 标题块原地更新为收口行;中间态活在明细块里(块模型不堆历史行)。
	if !strings.Contains(text, "└─ turn 1") || !strings.Contains(text, "└─ read_file cat foo.go") {
		t.Fatalf("明细应含 turn + 工具摘要: %s", text)
	}
	if !strings.Contains(text, "task #1 完成 · 报告") || !strings.Contains(text, "结论:圈复杂度 7") {
		t.Fatalf("收口标题 + 报告明细缺失: %s", text)
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 || blocks[0].Name != "task" || len(blocks[0].Details) == 0 {
		t.Fatalf("查看器应能展开任务明细: %+v", blocks)
	}
}

// #49:关掉实时明细后只剩标题/收口,无 turn/tool 明细。
func TestTaskProgressDetailOff(t *testing.T) {
	tv, trans := testToolView(t)
	tv.SetTaskProgress(false)
	tv.TaskStart(2, "x")
	tv.TaskTurn(2, 3)
	tv.TaskTool(2, "grep", map[string]any{"pattern": "x"})
	tv.TaskDone(2, "ok", false, false)
	text := transText(trans)
	if strings.Contains(text, "turn 3") || strings.Contains(text, "grep") {
		t.Fatalf("关闭明细后不该有实时条目: %s", text)
	}
	if !strings.Contains(text, "task #2 完成") {
		t.Fatalf("收口行仍应在: %s", text)
	}
}

// #49:并发 3 个子代理各有独立块组、互不串位(-race 另跑)。
func TestTaskProgressConcurrentIsolation(t *testing.T) {
	tv, trans := testToolView(t)
	var wg sync.WaitGroup
	for i := 1; i <= 3; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			tv.TaskStart(id, fmt.Sprintf("task-%d", id))
			for turn := 1; turn <= 5; turn++ {
				tv.TaskTurn(id, turn)
				tv.TaskTool(id, "echo", map[string]any{"command": fmt.Sprintf("cmd-%d-%d", id, turn)})
			}
			tv.TaskDone(id, fmt.Sprintf("report-%d", id), false, false)
		}(i)
	}
	wg.Wait()
	text := transText(trans)
	for i := 1; i <= 3; i++ {
		if !strings.Contains(text, fmt.Sprintf("task #%d 完成 · 报告", i)) {
			t.Fatalf("task #%d 未收口: %s", i, text)
		}
	}
	if len(tv.ToolBlocks()) != 3 {
		t.Fatalf("应有 3 组块, got %d", len(tv.ToolBlocks()))
	}
}

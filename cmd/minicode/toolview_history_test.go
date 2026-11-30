// toolview_history_test.go — 工具历史的回看证据(#65)。
//
// 这里的测试只断言对外行为(Start/Finish/Toggle/ToolBlocks 与 transcript
// 行),不碰内部快照字段:同一份文件可以直接放到修复前的源码上跑,用来
// 留下「修前失败、修后通过」的证据。
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// #65:read → edit → run 之后,前面的编辑不能被后面的工具顶掉:每条历史
// 各存各的当时快照,命令保留真实退出码与 stdout。
func TestToolViewHistoryKeepsEachEditSnapshot(t *testing.T) {
	withTheme(t, theme.Spectrum())
	base := t.TempDir()
	path := filepath.Join(base, "greet.py")
	if err := os.WriteFile(path, []byte("print(\"helo\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, base)

	edit1 := map[string]any{"path": "greet.py", "old_string": "helo", "new_string": "hello"}
	tv.Start("edit_file", edit1)
	if err := os.WriteFile(path, []byte("print(\"hello\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tv.Finish("edit_file", edit1, "已编辑 greet.py:替换 1 处。", false, time.Millisecond)

	edit2 := map[string]any{"path": "greet.py", "old_string": "hello", "new_string": "hello!"}
	tv.Start("edit_file", edit2)
	if err := os.WriteFile(path, []byte("print(\"hello!\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tv.Finish("edit_file", edit2, "已编辑 greet.py:替换 1 处。", false, time.Millisecond)

	cmd := map[string]any{"command": "python3 greet.py"}
	out := "[exit 0]\nhello!\n"
	tv.Start("run_command", cmd)
	tv.Output("run_command", out)
	tv.Finish("run_command", cmd, out, false, time.Millisecond)

	blocks := tv.ToolBlocks()
	if len(blocks) != 3 {
		t.Fatalf("三次工具都应留史, got %d", len(blocks))
	}
	if blocks[0].OldText != "print(\"helo\")\n" || blocks[0].NewText != "print(\"hello\")\n" {
		t.Fatalf("第一次编辑应保留当时快照, got old=%q new=%q", blocks[0].OldText, blocks[0].NewText)
	}
	if blocks[1].OldText != "print(\"hello\")\n" || blocks[1].NewText != "print(\"hello!\")\n" {
		t.Fatalf("第二次编辑应接上一次快照, got old=%q new=%q", blocks[1].OldText, blocks[1].NewText)
	}
	if blocks[2].Path != "" || blocks[2].Name != "run_command" {
		t.Fatalf("命令块信息错误: %+v", blocks[2])
	}
	cmdDetail := tui.Strip(strings.Join(blocks[2].Details, "\n"))
	if !strings.Contains(cmdDetail, "[exit 0]") || !strings.Contains(cmdDetail, "hello!") {
		t.Fatalf("命令明细应含退出码与真实 stdout, got %q", cmdDetail)
	}
	if !strings.Contains(tui.Strip(tr.lines[2]), "exit 0") {
		t.Fatalf("命令完成行应显示真实退出码, got %q", tui.Strip(tr.lines[2]))
	}
}

// #65 复核:已有文件超过 toolSnapshotMax 时旧内容根本没采样,不能把 ""
// 当空文件——否则一次改一行会被写成整文件新增。没有可信快照就只给可
// 识别的降级说明,diff 原文不进历史。
func TestToolViewOversizeEditDoesNotFabricateWholeFileDiff(t *testing.T) {
	withTheme(t, theme.Spectrum())
	base := t.TempDir()
	path := filepath.Join(base, "big.txt")
	if err := os.WriteFile(path, []byte("needle\n"+strings.Repeat("x", toolSnapshotMax)), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, base)

	input := map[string]any{"path": "big.txt", "old_string": "needle", "new_string": "thread"}
	if !tv.Start("edit_file", input) {
		t.Fatal("edit_file 应启用实时行")
	}
	if err := os.WriteFile(path, []byte("thread\n"+strings.Repeat("x", toolSnapshotMax)), 0o644); err != nil {
		t.Fatal(err)
	}
	if !tv.Finish("edit_file", input, "已编辑 big.txt:替换 1 处。", false, time.Millisecond) {
		t.Fatal("应命中原行")
	}
	if !strings.Contains(tui.Strip(tr.lines[0]), "▸") {
		t.Fatalf("降级说明可展开,行尾应有箭头, got %q", tui.Strip(tr.lines[0]))
	}
	tv.Toggle()
	joined := tui.Strip(strings.Join(tr.lines, "\n"))
	if !strings.Contains(joined, "未生成 diff") {
		t.Fatalf("展开应是降级说明, got %.160q", joined)
	}
	if strings.Contains(joined, "+xxxx") || strings.Contains(joined, "+thread") || strings.Contains(joined, "-needle") {
		t.Fatalf("未取得旧快照时不能伪造整文件 diff, got %.160q", joined)
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 {
		t.Fatalf("应留一条历史, got %d", len(blocks))
	}
	if blocks[0].OldText != "" || blocks[0].NewText != "" {
		t.Fatalf("不可信快照不该进入 diff 历史: old=%d 字节 new=%d 字节",
			len(blocks[0].OldText), len(blocks[0].NewText))
	}
}

// 真实空文件/新建文件的写入仍应有可信 diff(空 → 内容),不能被大文件的
// 降级逻辑误伤。
func TestToolViewRealEmptyAndNewFileStillDiff(t *testing.T) {
	withTheme(t, theme.Spectrum())
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "empty.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"empty.txt", "new.txt"} {
		t.Run(path, func(t *testing.T) {
			var buf bytes.Buffer
			tr := newTranscript(&buf, 2, 21)
			tv := newToolView(tr, func() int { return 80 }, base)
			input := map[string]any{"path": path, "content": "hello\n"}
			if !tv.Start("write_file", input) {
				t.Fatal("write_file 应启用实时行")
			}
			if !tv.Finish("write_file", input, "已写入", false, time.Millisecond) {
				t.Fatal("应命中原行")
			}
			blocks := tv.ToolBlocks()
			if len(blocks) != 1 || blocks[0].OldText != "" || blocks[0].NewText != "hello\n" {
				t.Fatalf("diff 两侧应是空 → 内容, got %+v", blocks)
			}
			tv.Toggle()
			joined := tui.Strip(strings.Join(tr.lines, "\n"))
			if !strings.Contains(joined, "+hello") || strings.Contains(joined, "未生成 diff") {
				t.Fatalf("展开应显示新增行, got %q", joined)
			}
		})
	}
}

// /new 或主题重印会重建 transcript:历史必须同步清空,不能指向不存在的
// 块;最近一次工具连同它的快照文本一起放掉。重置时还在跑的工具,收口
// 要返回 false,让调用方补打历史行——那一行不会从新账本里消失。
func TestToolViewResetHistoryDropsLastTool(t *testing.T) {
	withTheme(t, theme.Spectrum())
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "a.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, base)
	input := map[string]any{"path": "a.txt", "content": "new\n"}
	tv.Start("write_file", input)
	tv.Finish("write_file", input, "已写入", false, time.Millisecond)
	if len(tv.ToolBlocks()) != 1 || tv.cur == nil {
		t.Fatal("准备条件:应有一条历史和最近一次工具")
	}

	cmd := map[string]any{"command": "python3 greet.py"}
	tv.Start("run_command", cmd) // 仍在运行
	tr.reset()
	tv.ResetHistory()
	if got := tv.ToolBlocks(); len(got) != 0 {
		t.Fatalf("ResetHistory 后不应再有历史, got %d", len(got))
	}
	if tv.cur != nil {
		t.Fatal("ResetHistory 后不应再留着最近一次工具及其快照")
	}
	if tv.Finish("run_command", cmd, "[exit 0]", false, time.Millisecond) {
		t.Fatal("账本已重建:Finish 不该再认领不存在的运行行")
	}
	tv.Toggle() // 不得到已清空的 transcript 里插明细
	if len(tr.blocks) != 0 {
		t.Fatalf("重置后 Ctrl-O 不该插入旧明细, got %d 块", len(tr.blocks))
	}
}

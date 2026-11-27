package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 实时工具行:开始就落运行行,完成原地改写同一行(不新增行);
// Ctrl-O 展开/收起最近一次输出。
func TestToolViewLiveRowAndToggle(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())

	if !tv.Start("grep", map[string]any{"pattern": "func "}) {
		t.Fatal("非 plain alt-screen 应启用实时行")
	}
	if len(tr.lines) != 1 {
		t.Fatalf("开始即落一行, got %d", len(tr.lines))
	}
	if !strings.Contains(ansiStrip(tr.lines[0]), "运行中") {
		t.Fatalf("运行行应标注运行中, got %q", ansiStrip(tr.lines[0]))
	}

	tv.Output("grep", "a.go:1:func main\nb.go:2:func helper")
	tv.Finish("grep", map[string]any{"pattern": "func "}, "a.go:1:fun", false, 12*time.Millisecond)
	if len(tr.lines) != 1 {
		t.Fatalf("完成必须原地改写, got %d 行", len(tr.lines))
	}
	if !strings.Contains(ansiStrip(tr.lines[0]), "▸") {
		t.Fatalf("可展开行尾应有 ▸, got %q", ansiStrip(tr.lines[0]))
	}

	tv.Toggle()
	if len(tr.lines) <= 1 {
		t.Fatal("展开应插入明细行")
	}
	if !strings.Contains(ansiStrip(tr.lines[0]), "▾") {
		t.Fatalf("展开后箭头应变 ▾, got %q", ansiStrip(tr.lines[0]))
	}
	joined := ansiStrip(strings.Join(tr.lines, "\n"))
	if !strings.Contains(joined, "└─") || !strings.Contains(joined, "func helper") {
		t.Fatalf("展开应有树轨与完整输出, got %q", joined)
	}

	tv.Toggle()
	if len(tr.lines) != 1 {
		t.Fatalf("收起应删回一行, got %d", len(tr.lines))
	}
}

// write_file 展开显示 diff;plain / 无 alt-screen 不启用实时行。
func TestToolViewWriteDiff(t *testing.T) {
	withTheme(t, theme.Spectrum())
	base := t.TempDir()
	path := filepath.Join(base, "a.txt")
	if err := os.WriteFile(path, []byte("old line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, base)

	input := map[string]any{"path": "a.txt", "content": "new line\n"}
	if !tv.Start("write_file", input) {
		t.Fatal("write_file 应启用实时行")
	}
	if !tv.Finish("write_file", input, "已写入", false, time.Millisecond) {
		t.Fatal("应命中原行")
	}
	tv.Toggle()
	joined := ansiStrip(strings.Join(tr.lines, "\n"))
	if !strings.Contains(joined, "-old line") || !strings.Contains(joined, "+new line") {
		t.Fatalf("展开应是统一 diff, got %q", joined)
	}
}

// #65:完成工具的明细要按块 ID 留史,后面的调用不能把前面编辑的 diff
// 顶掉;多次编辑各存各的当时快照,命令保留真实退出码与 stdout。
func TestToolViewHistoryRetainsEachSnapshot(t *testing.T) {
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
	cmdDetail := ansiStrip(strings.Join(blocks[2].Details, "\n"))
	if !strings.Contains(cmdDetail, "[exit 0]") || !strings.Contains(cmdDetail, "hello!") {
		t.Fatalf("命令明细应含退出码与真实 stdout, got %q", cmdDetail)
	}
	if !strings.Contains(ansiStrip(tr.lines[2]), "exit 0") {
		t.Fatalf("命令完成行应显示真实退出码, got %q", ansiStrip(tr.lines[2]))
	}
}

// 没有可展开内容(空输出/拒绝)就不进历史、不挂箭头;查看器不能给假提示。
func TestToolViewEmptyOutputHasNoHistory(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())

	tv.Start("grep", map[string]any{"pattern": "x"})
	tv.Finish("grep", map[string]any{"pattern": "x"}, "", false, time.Millisecond)
	if strings.Contains(ansiStrip(tr.lines[0]), "▸") {
		t.Fatalf("空输出不该有展开箭头, got %q", ansiStrip(tr.lines[0]))
	}
	if got := tv.ToolBlocks(); len(got) != 0 {
		t.Fatalf("空输出不该进历史, got %d", len(got))
	}
}

// 超长输出只留明细上限,避免一次工具把查看器刷爆。
func TestToolViewLongOutputIsCapped(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())

	var out strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&out, "line %d\n", i)
	}
	tv.Start("grep", map[string]any{"pattern": "x"})
	tv.Output("grep", out.String())
	tv.Finish("grep", map[string]any{"pattern": "x"}, "line 0", false, time.Millisecond)

	blocks := tv.ToolBlocks()
	if len(blocks) != 1 {
		t.Fatalf("应留一条历史, got %d", len(blocks))
	}
	if len(blocks[0].Details) != toolDetailMaxLines+1 {
		t.Fatalf("明细应截到 %d 行 + 省略号, got %d", toolDetailMaxLines, len(blocks[0].Details))
	}
	if !strings.Contains(ansiStrip(blocks[0].Details[len(blocks[0].Details)-1]), "…") {
		t.Fatalf("末行应是省略号, got %q", ansiStrip(blocks[0].Details[len(blocks[0].Details)-1]))
	}
}

// 内存边界:历史条数封顶,被淘汰的旧行同时收回行尾箭头。
func TestToolViewHistoryEvictsOldestAndDropsArrow(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())

	for i := 0; i < toolHistoryMax+3; i++ {
		input := map[string]any{"pattern": fmt.Sprintf("p%d", i)}
		tv.Start("grep", input)
		tv.Output("grep", fmt.Sprintf("hit-%d\n", i))
		tv.Finish("grep", input, fmt.Sprintf("hit-%d", i), false, time.Millisecond)
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != toolHistoryMax {
		t.Fatalf("历史应封顶 %d, got %d", toolHistoryMax, len(blocks))
	}
	if blocks[0].Name != "grep" || !strings.Contains(ansiStrip(strings.Join(blocks[0].Details, "")), "hit-3") {
		t.Fatalf("应淘汰最旧三条, got first=%+v", blocks[0])
	}
	if strings.Contains(ansiStrip(tr.lines[0]), "▸") {
		t.Fatalf("被淘汰的旧行不该还挂箭头, got %q", ansiStrip(tr.lines[0]))
	}
	if !strings.Contains(ansiStrip(tr.lines[len(tr.lines)-1]), "▸") {
		t.Fatalf("仍在历史里的新行应保留箭头, got %q", ansiStrip(tr.lines[len(tr.lines)-1]))
	}
}

// 大文件快照超历史预算时丢原文保明细:查看器仍可展开,但 d 要如实降级。
func TestToolViewHistoryDropsOversizeSnapshot(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())

	big := strings.Repeat("x", toolHistorySnapshot)
	cur := &liveTool{id: 7, name: "edit_file", oldText: big, curText: big, oldKnown: true, newKnown: true}
	tv.rememberLocked(cur, "  ✔ edit_file(a.txt)", []string{"  └─ -old", "     +new"})
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 {
		t.Fatalf("明细应留史, got %d", len(blocks))
	}
	if blocks[0].OldText != "" || blocks[0].NewText != "" {
		t.Fatal("超预算快照应丢弃,不该常驻原文")
	}
	if blocks[0].DiffAvailable || !strings.Contains(blocks[0].DiffNote, "回看预算") {
		t.Fatalf("超预算快照应标记无全屏 diff, got %+v", blocks[0])
	}
	if len(blocks[0].Details) == 0 {
		t.Fatal("快照丢弃后仍应保留可展开明细")
	}
}

// #65 复核:已有文件超过 toolSnapshotMax 时旧内容根本没采样,不能把 ""
// 当空文件,否则一次改一行会被渲染成整文件新增。此时不读回整文件,
// 只给可识别的降级说明。
func TestToolViewLargeExistingFileEditDegradesWithoutWholeFileDiff(t *testing.T) {
	withTheme(t, theme.Spectrum())
	base := t.TempDir()
	path := filepath.Join(base, "big.txt")
	oldContent := "needle\n" + strings.Repeat("x", toolSnapshotMax)
	if err := os.WriteFile(path, []byte(oldContent), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, base)

	input := map[string]any{"path": "big.txt", "old_string": "needle", "new_string": "thread"}
	if !tv.Start("edit_file", input) {
		t.Fatal("edit_file 应启用实时行")
	}
	if tv.cur.oldKnown {
		t.Fatal("超过快照上限的文件不应取得旧内容")
	}
	if err := os.WriteFile(path, []byte("thread\n"+strings.Repeat("x", toolSnapshotMax)), 0o644); err != nil {
		t.Fatal(err)
	}
	if !tv.Finish("edit_file", input, "已编辑 big.txt:替换 1 处。", false, time.Millisecond) {
		t.Fatal("应命中原行")
	}
	if tv.cur.curText != "" {
		t.Fatal("旧快照不可信时不该读回整文件")
	}
	line := ansiStrip(tr.lines[0])
	if !strings.Contains(line, "▸") {
		t.Fatalf("降级说明可展开,行尾应保留箭头, got %q", line)
	}
	tv.Toggle()
	joined := ansiStrip(strings.Join(tr.lines, "\n"))
	if !strings.Contains(joined, "仅预览") {
		t.Fatalf("展开应是降级说明, got %q", joined)
	}
	if strings.Contains(joined, "thread") || strings.Contains(joined, "+xxxx") {
		t.Fatalf("未取得旧快照时不能伪造整文件新增 diff, got %q", joined)
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 {
		t.Fatalf("应留一条历史, got %d", len(blocks))
	}
	if blocks[0].DiffAvailable || blocks[0].OldText != "" || blocks[0].NewText != "" {
		t.Fatalf("不可信快照不该进入 diff 历史: %+v", blocks[0])
	}
	if !strings.Contains(blocks[0].DiffNote, "编辑前快照不可用") {
		t.Fatalf("历史应带降级原因, got %q", blocks[0].DiffNote)
	}
}

// 真实空文件/新建文件的写入仍应有可信 diff(空 → 内容),不能被降级逻辑误伤。
func TestToolViewEmptyAndNewFileStillDiff(t *testing.T) {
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
			if !tv.cur.oldKnown {
				t.Fatal("空文件/新建文件应视为可信的空旧内容")
			}
			if !tv.Finish("write_file", input, "已写入", false, time.Millisecond) {
				t.Fatal("应命中原行")
			}
			blocks := tv.ToolBlocks()
			if len(blocks) != 1 || !blocks[0].DiffAvailable {
				t.Fatalf("空文件/新建文件应可全屏 diff, got %+v", blocks)
			}
			if blocks[0].OldText != "" || blocks[0].NewText != "hello\n" {
				t.Fatalf("diff 两侧应是空 → 内容, got old=%q new=%q", blocks[0].OldText, blocks[0].NewText)
			}
			tv.Toggle()
			joined := ansiStrip(strings.Join(tr.lines, "\n"))
			if !strings.Contains(joined, "+hello") {
				t.Fatalf("展开应显示新增行, got %q", joined)
			}
		})
	}
}

// /new 或主题重印会重建 transcript:历史必须同步清空,不能指向不存在的块。
func TestToolViewResetHistory(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())
	input := map[string]any{"pattern": "x"}
	tv.Start("grep", input)
	tv.Output("grep", "hit")
	tv.Finish("grep", input, "hit", false, time.Millisecond)
	if len(tv.ToolBlocks()) != 1 {
		t.Fatal("准备条件:应有一条历史")
	}
	tv.ResetHistory()
	if got := tv.ToolBlocks(); len(got) != 0 {
		t.Fatalf("ResetHistory 后不应再有历史, got %d", len(got))
	}
}

// 失败命令仍保留真实退出码与 stderr/stdout 供回看,但行是失败字形。
func TestToolViewFailedCommandKeepsOutput(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())
	input := map[string]any{"command": "python3 greet.py"}
	out := "[exit 2]\nTraceback\n[stderr]\nboom\n"
	tv.Start("run_command", input)
	tv.Output("run_command", out)
	tv.Finish("run_command", input, out, true, time.Millisecond)

	if !strings.Contains(ansiStrip(tr.lines[0]), statusTheme.ToolGlyphErr) {
		t.Fatalf("失败命令应是失败字形, got %q", ansiStrip(tr.lines[0]))
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 {
		t.Fatalf("失败命令的明细也应留史, got %d", len(blocks))
	}
	joined := ansiStrip(strings.Join(blocks[0].Details, "\n"))
	if !strings.Contains(joined, "[exit 2]") || !strings.Contains(joined, "boom") {
		t.Fatalf("失败命令明细应保留真实输出, got %q", joined)
	}
}

func TestToolViewDisabledForPlain(t *testing.T) {
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())
	if tv.Start("grep", map[string]any{"pattern": "x"}) {
		t.Fatal("plain 主题不得启用实时行")
	}
	if len(tr.lines) != 0 {
		t.Fatalf("plain 不应写任何行, got %d", len(tr.lines))
	}
}

// 用户拒绝不是「成功」:工具行要落失败字形,且不能给出文件已变的 diff。
func TestToolViewDeniedWriteHasNoDiff(t *testing.T) {
	withTheme(t, theme.Spectrum())
	base := t.TempDir()
	path := filepath.Join(base, "a.txt")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, base)
	input := map[string]any{"path": "a.txt", "content": "new\n"}
	tv.Start("write_file", input)
	tv.Finish("write_file", input, "用户拒绝写入该文件。", false, time.Millisecond)
	line := ansiStrip(tr.lines[0])
	if strings.Contains(line, "▸") {
		t.Fatalf("拒绝后不该有可展开 diff, got %q", line)
	}
	if !strings.Contains(line, statusTheme.ToolGlyphErr) {
		t.Fatalf("拒绝应显示失败字形, got %q", line)
	}
	if got := tv.ToolBlocks(); len(got) != 0 {
		t.Fatalf("拒绝没有可展开明细,不该进历史, got %d", len(got))
	}
}

// 运行行没有耗时:模板尾部不能留悬空分隔符。
func TestRenderToolRunningNoDanglingDuration(t *testing.T) {
	withTheme(t, theme.Spectrum())
	line := ansiStrip(theme.Spectrum().RenderToolRunning("run_command", map[string]any{"command": "ls"}))
	if !strings.Contains(line, "运行中") {
		t.Fatalf("运行行应标注运行中, got %q", line)
	}
	if strings.HasSuffix(strings.TrimRight(line, " "), "·") {
		t.Fatalf("运行行尾部不该留悬空 ·, got %q", line)
	}
}

// OSC 8 开启时数据链保持原始(评审修复):链接化只在渲染边界做——
// snapshot 的 os.Stat / captureNew 的读回 / diff 复读都拿原始 path,
// 入参 map 被转义序列污染会让 write/edit 的 diff 全显示为「整文件新增」。
func TestToolViewHyperlinksKeepRawInput(t *testing.T) {
	setLinkContext(t.TempDir(), true) // 链接化开:污染才会显形
	defer setLinkContext("", false)
	withTheme(t, theme.Spectrum())
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "a.go"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, base)

	input := map[string]any{"path": "a.go", "content": "new\n"}
	if !tv.Start("write_file", input) {
		t.Fatal("write_file 应启用实时行")
	}
	if got := tv.cur.input["path"]; got != "a.go" {
		t.Fatalf("存档的入参必须是原始 path, got %v", got)
	}
	if !tv.Finish("write_file", input, "已写入", false, time.Millisecond) {
		t.Fatal("应命中原行")
	}
	tv.Toggle()
	detail := ansiStrip(strings.Join(tr.lines[1:], "\n"))
	if !strings.Contains(detail, "-old") || !strings.Contains(detail, "+new") {
		t.Fatalf("diff 应含旧/新两側, got %q", detail)
	}
	// 展开明细来自原文 diff,不应混入任何转义序列。
	for _, l := range tr.lines[1:] {
		if strings.Contains(l, "\x1b]8;;") {
			t.Fatalf("diff 明细被 OSC 8 污染: %q", l)
		}
	}
	// 渲染边界照常链接:完成行的 path 是可点链接。
	if !strings.Contains(tr.lines[0], "\x1b]8;;") {
		t.Fatalf("完成行 path 应包 OSC 8, got %q", tr.lines[0])
	}
}

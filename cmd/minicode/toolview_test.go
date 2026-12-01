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
	"github.com/HeShen-1/minicode/internal/tui"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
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
	if !strings.Contains(tui.Strip(tr.lines[0]), "运行中") {
		t.Fatalf("运行行应标注运行中, got %q", tui.Strip(tr.lines[0]))
	}

	tv.Output("grep", "a.go:1:func main\nb.go:2:func helper")
	tv.Finish("grep", map[string]any{"pattern": "func "}, "a.go:1:fun", false, 12*time.Millisecond)
	if len(tr.lines) != 1 {
		t.Fatalf("完成必须原地改写, got %d 行", len(tr.lines))
	}
	if !strings.Contains(tui.Strip(tr.lines[0]), "▸") {
		t.Fatalf("可展开行尾应有 ▸, got %q", tui.Strip(tr.lines[0]))
	}

	tv.Toggle()
	if len(tr.lines) <= 1 {
		t.Fatal("展开应插入明细行")
	}
	if !strings.Contains(tui.Strip(tr.lines[0]), "▾") {
		t.Fatalf("展开后箭头应变 ▾, got %q", tui.Strip(tr.lines[0]))
	}
	joined := tui.Strip(strings.Join(tr.lines, "\n"))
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
	joined := tui.Strip(strings.Join(tr.lines, "\n"))
	if !strings.Contains(joined, "-old line") || !strings.Contains(joined, "+new line") {
		t.Fatalf("展开应是统一 diff, got %q", joined)
	}
}

// #97:语法着色文件的工具卡与历史沿用 #56 的逐字节明细样式。
func TestToolViewGoDiffPreservesLegacyBytes(t *testing.T) {
	th := theme.Spectrum()
	withTheme(t, th)
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())

	const source = "var x = 1"
	input := map[string]any{"path": "sample.go", "content": source + "\n"}
	if !tv.Start("write_file", input) || !tv.Finish("write_file", input, "已写入", false, time.Millisecond) {
		t.Fatal("write_file 应收口并保存明细")
	}
	want := fgStyle(th.DiffAdd).Render("+" + th.HighlightSyntax(source, "go"))
	for _, block := range tv.ToolBlocks() {
		if block.Path == "sample.go" && strings.Contains(strings.Join(block.Details, "\n"), want) {
			tv.Toggle()
			if !strings.Contains(strings.Join(tr.lines, "\n"), want) {
				t.Fatalf("expanded Go diff lost legacy bytes %q", want)
			}
			return
		}
	}
	t.Fatalf("Go diff history lost legacy bytes %q", want)
}

// 没有可展开内容(空输出/拒绝)就不进历史、不挂箭头;查看器不能给假提示。
func TestToolViewEmptyOutputHasNoHistory(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())

	tv.Start("grep", map[string]any{"pattern": "x"})
	tv.Finish("grep", map[string]any{"pattern": "x"}, "", false, time.Millisecond)
	if strings.Contains(tui.Strip(tr.lines[0]), "▸") {
		t.Fatalf("空输出不该有展开箭头, got %q", tui.Strip(tr.lines[0]))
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
	// 工具卡明细的上限住在组件里(toolcard.detailMaxLines,#87 定 30 行);这里
	// 用字面量钉住边界——30 行 + 一行省略号——不借宿主的 shell 输出上限,
	// 两者只是恰好同值。
	if len(blocks[0].Details) != 30+1 {
		t.Fatalf("明细应截到 30 行 + 省略号, got %d", len(blocks[0].Details))
	}
	if !strings.Contains(tui.Strip(blocks[0].Details[len(blocks[0].Details)-1]), "…") {
		t.Fatalf("末行应是省略号, got %q", tui.Strip(blocks[0].Details[len(blocks[0].Details)-1]))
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
	if blocks[0].Name != "grep" || !strings.Contains(tui.Strip(strings.Join(blocks[0].Details, "")), "hit-3") {
		t.Fatalf("应淘汰最旧三条, got first=%+v", blocks[0])
	}
	if strings.Contains(tui.Strip(tr.lines[0]), "▸") {
		t.Fatalf("被淘汰的旧行不该还挂箭头, got %q", tui.Strip(tr.lines[0]))
	}
	if !strings.Contains(tui.Strip(tr.lines[len(tr.lines)-1]), "▸") {
		t.Fatalf("仍在历史里的新行应保留箭头, got %q", tui.Strip(tr.lines[len(tr.lines)-1]))
	}
}

// 大文件快照超历史预算时丢原文保明细:查看器仍可展开,但 d 要如实降级。
func TestToolViewHistoryDropsOversizeSnapshot(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 21)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())

	big := strings.Repeat("x", toolHistorySnapshot)
	cur := &liveTool{id: 7, State: toolcard.State{Name: "edit_file",
		Diff: toolcard.Diff{Old: big, New: big, OldKnown: true, NewKnown: true}}}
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

// #65 复核(白盒):已有文件超过 toolSnapshotMax 时不采样旧内容、不读回
// 整文件,历史条目如实标记「无完整 diff」。对外行为见
// TestToolViewOversizeEditDoesNotFabricateWholeFileDiff。
func TestToolViewOversizeEditSkipsSnapshotAndReadBack(t *testing.T) {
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
	if tv.cur.Diff.OldKnown {
		t.Fatal("超过快照上限的文件不应取得旧内容")
	}
	if err := os.WriteFile(path, []byte("thread\n"+strings.Repeat("x", toolSnapshotMax)), 0o644); err != nil {
		t.Fatal(err)
	}
	if !tv.Finish("edit_file", input, "已编辑 big.txt:替换 1 处。", false, time.Millisecond) {
		t.Fatal("应命中原行")
	}
	if tv.cur.Diff.New != "" || tv.cur.Diff.NewKnown {
		t.Fatalf("旧快照不可信时不该读回整文件: New=%d 字节 NewKnown=%v", len(tv.cur.Diff.New), tv.cur.Diff.NewKnown)
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 {
		t.Fatalf("应留一条历史, got %d", len(blocks))
	}
	if blocks[0].DiffAvailable || !strings.Contains(blocks[0].DiffNote, "编辑前快照不可用") {
		t.Fatalf("历史应带降级原因, got %+v", blocks[0])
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

	if !strings.Contains(tui.Strip(tr.lines[0]), statusTheme.ToolGlyphErr) {
		t.Fatalf("失败命令应是失败字形, got %q", tui.Strip(tr.lines[0]))
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 {
		t.Fatalf("失败命令的明细也应留史, got %d", len(blocks))
	}
	joined := tui.Strip(strings.Join(blocks[0].Details, "\n"))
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
	line := tui.Strip(tr.lines[0])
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
	line := tui.Strip(theme.Spectrum().RenderToolRunning("run_command", map[string]any{"command": "ls"}))
	if !strings.Contains(line, "运行中") {
		t.Fatalf("运行行应标注运行中, got %q", line)
	}
	if strings.HasSuffix(strings.TrimRight(line, " "), "·") {
		t.Fatalf("运行行尾部不该留悬空 ·, got %q", line)
	}
}

// 流式改写的运行行(#48)没有耗时:模板尾部的分隔符与只剩 SGR 的空耗时都要
// 收掉(#85)——之前 raw 行尾是 "chunk\x1b[m · \x1b[…m\x1b[m"。
func TestStreamAtNoDanglingSeparator(t *testing.T) {
	in := map[string]any{"command": "tail -f x"}
	cases := []struct {
		name string
		th   theme.Theme
		want string
	}{
		{"phosphor", theme.Phosphor(), "│ TOOL │ ·· bash(tail -f x) → chunk line"},
		{"paperwhite", theme.Paperwhite(), "  … bash(tail -f x) → chunk line"},
		{"spectrum", theme.Spectrum(), "  ◐ bash(tail -f x) → chunk line"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withTheme(t, c.th)
			f := newAltFixture(t)
			tv := newToolView(f.tr, func() int { return 80 }, t.TempDir())
			tv.Start("run_command", in)
			tv.mu.Lock()
			id := tv.cur.id
			tv.mu.Unlock()
			tv.StreamAt(id, "run_command", in, "chunk line")
			raw := f.tr.blocks[len(f.tr.blocks)-1].raw
			if !strings.HasSuffix(raw, "chunk line\x1b[m") {
				t.Errorf("#85: raw 行应以 chunk + 复位收尾, got %q", raw)
			}
			if got := tui.Strip(raw); got != c.want {
				t.Errorf("#85:\n got %q\nwant %q", got, c.want)
			}
		})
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
	if got := tv.cur.Input["path"]; got != "a.go" {
		t.Fatalf("存档的入参必须是原始 path, got %v", got)
	}
	if !tv.Finish("write_file", input, "已写入", false, time.Millisecond) {
		t.Fatal("应命中原行")
	}
	tv.Toggle()
	detail := tui.Strip(strings.Join(tr.lines[1:], "\n"))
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

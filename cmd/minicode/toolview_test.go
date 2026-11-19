package main

import (
	"bytes"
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

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/theme"
)

func inlineWrite(t *testing.T, tv *toolView, path, content string) {
	t.Helper()
	input := map[string]any{"path": path, "content": content}
	if !tv.Start("write_file", input) || !tv.Finish("write_file", input, "已写入", false, time.Millisecond) {
		t.Fatal("write_file did not complete in fixed layout")
	}
}

func TestInlineDiffLifecycle(t *testing.T) {
	withTheme(t, theme.Spectrum())
	width := 80
	tr := newTranscript(io.Discard, 2, 21)
	tv := newToolView(tr, func() int { return width }, t.TempDir())
	tv.setInlineDiffLines(config.DefaultInlineDiffLines)
	code := "// inline probe " + strings.Repeat("中👩‍💻", 80) + "\n" + strings.Repeat("var next = 1\n", 39)
	inlineWrite(t, tv, "sample.go", code)
	titleID := tv.cur.id
	title := ansi.Strip(tr.lines[0])
	if !strings.Contains(title, "已写入 · +40 -0 · 1ms ▸") || len(tr.lines) != 7 {
		t.Fatalf("finish yielded %q across %d ledger rows", title, len(tr.lines))
	}
	if !strings.Contains(ansi.Strip(tr.view(width)[1]), "│ +// inline probe") {
		t.Fatal("wide preview lost its number gutter")
	}

	width = 27
	tr.reflow(width, 2, 21)
	for _, row := range tr.view(width) {
		if ansi.StringWidth(row) > width || strings.Contains(ansi.Strip(row), "│") {
			t.Fatalf("narrow preview wrapped or kept its gutter: %q", row)
		}
	}
	if len(tr.lines) != 7 || !strings.Contains(ansi.Strip(strings.Join(tr.view(width), "\n")), "+// inline probe") {
		t.Fatal("resize changed the child count or lost the first change")
	}

	width = 80
	tr.reflow(width, 2, 21)
	tv.Toggle()
	if len(tr.lines) != 32 || !strings.HasSuffix(ansi.Strip(tr.lines[0]), "▾") {
		t.Fatalf("expanded title/length: %q (%d rows)", tr.lines[0], len(tr.lines))
	}
	history := tv.ToolBlocks()
	folded := buildTranscriptRows(tr, history, nil, 80)
	expanded := buildTranscriptRows(tr, history, map[blockID]bool{titleID: true}, 80)
	if len(folded) != 1 || !strings.Contains(ansi.Strip(folded[0].text), "▸") ||
		!strings.Contains(ansi.Strip(folded[0].text), "+40 -0") ||
		strings.Count(transcriptMarkdown(expanded), "inline probe") != 1 ||
		!history[0].DiffAvailable {
		t.Fatalf("viewer did not derive a single tool card from the title: %v, %v", folded, history)
	}
	tv.Toggle()
	if len(tr.lines) != 7 {
		t.Fatalf("collapse left manual rows: %d", len(tr.lines))
	}
	tv.Toggle()
	if !tv.Start("grep", map[string]any{"pattern": "x"}) {
		t.Fatal("next tool did not start")
	}
	if len(tr.lines) != 8 || !strings.HasSuffix(ansi.Strip(tr.lines[0]), "▸") ||
		!strings.Contains(ansi.Strip(tr.lines[1]), "inline probe") {
		t.Fatalf("next tool did not restore preview: %q", tr.lines)
	}

	in := map[string]any{"pattern": "x"}
	for i := range toolHistoryMax {
		if i > 0 {
			tv.Start("grep", in)
		}
		tv.Output("grep", "match")
		tv.Finish("grep", in, "match", false, time.Millisecond)
	}
	if len(tr.lines) != toolHistoryMax+1 || strings.HasSuffix(ansi.Strip(tr.lines[0]), "▸") ||
		!strings.Contains(ansi.Strip(tr.lines[0]), "+40 -0") {
		t.Fatalf("eviction should remove children and keep only the summary: %q, %d rows", tr.lines[0], len(tr.lines))
	}
	tr.reset()
	tv.ResetHistory()
	if len(tr.lines) != 0 || len(tv.ToolBlocks()) != 0 {
		t.Fatal("reset kept stale tool blocks")
	}
}

func TestInlineDiffZeroAndTrust(t *testing.T) {
	withTheme(t, theme.Phosphor())
	tr := newTranscript(io.Discard, 2, 21)
	tv := newToolView(tr, nil, t.TempDir())
	tv.setInlineDiffLines(0)
	inlineWrite(t, tv, "large.txt", strings.Repeat("x", 600<<10))
	if len(tr.lines) != 1 || !strings.Contains(ansi.Strip(tr.lines[0]), "+1 -0") ||
		!tv.ToolBlocks()[0].DiffAvailable {
		t.Fatal("disabled preview should retain summary and the trusted full-screen snapshot")
	}
	tv.Toggle()
	if len(tr.lines) == 1 {
		t.Fatal("disabled preview must still allow manual detail")
	}
	tv.Toggle()
	if len(tr.lines) != 1 {
		t.Fatal("manual detail should collapse to a single title")
	}

	tv.setInlineDiffLines(6)
	if err := os.WriteFile(filepath.Join(tv.base, "lf.txt"), []byte("line"), 0o600); err != nil {
		t.Fatal(err)
	}
	inlineWrite(t, tv, "lf.txt", "line\n")
	inlineWrite(t, tv, "too-many-lines.txt", strings.Repeat("x\n", 4001))
	inlineWrite(t, tv, "too-many-bytes.txt", strings.Repeat("x", toolSnapshotMax+1))
	if len(tr.lines) != 4 || strings.Contains(ansi.Strip(strings.Join(tr.lines, "\n")), "+0 -0") {
		t.Fatalf("LF-only or oversize change emitted preview or misleading counts: %q", tr.lines)
	}
	history := tv.ToolBlocks()
	if !history[1].DiffAvailable || history[2].DiffAvailable || history[3].DiffAvailable {
		t.Fatal("full-screen access did not follow snapshot and comparison trust")
	}
}

func TestCaptureInlineDiffSnapshots(t *testing.T) {
	phase := os.Getenv("MINICODE_CAPTURE")
	if phase != "before" && phase != "after" {
		t.Skip("set MINICODE_CAPTURE=before|after to emit ANSI snapshots")
	}
	for _, tc := range []struct {
		name    string
		th      theme.Theme
		width   int
		fixed   bool
		preview bool
	}{
		{"spectrum-80", theme.Spectrum(), 80, true, true},
		{"spectrum-52", theme.Spectrum(), 52, true, true},
		{"phosphor-80", theme.Phosphor(), 80, true, true},
		{"paperwhite-80", theme.Paperwhite(), 80, false, false},
		{"plain-80", theme.Plain(), 80, true, false},
		{"spectrum-short", theme.Spectrum(), 80, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTheme(t, tc.th)
			oldTTY := statusTTY
			statusTTY = true
			t.Cleanup(func() { statusTTY = oldTTY })
			var buf bytes.Buffer
			tr := newTranscript(io.Discard, 2, 20)
			log := tr
			if !tc.fixed {
				tr = nil
			}
			tv := newToolView(tr, func() int { return tc.width }, t.TempDir())
			tv.setInlineDiffLines(config.DefaultInlineDiffLines)
			chrome := &replChrome{w: &buf, tool: tv}
			source := "package sample\nvar old = 1\n" + strings.Repeat("// "+strings.Repeat("宽👩‍💻", 30)+"\n", 7)
			write := map[string]any{"path": "sample.go", "content": source}
			chrome.ToolStarted("write_file", write)
			p := filepath.Join(tv.base, "sample.go")
			if err := os.WriteFile(p, []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
			chrome.ToolCalled("write_file", write, "已写入", false, time.Millisecond)
			edit := map[string]any{"path": "sample.go", "old_string": "var old = 1", "new_string": "var old = 42"}
			chrome.ToolStarted("edit_file", edit)
			if err := os.WriteFile(p, []byte(strings.Replace(source, "var old = 1", "var old = 42", 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			chrome.ToolCalled("edit_file", edit, "替换 1 处 ·", false, 12*time.Millisecond)
			if tc.preview {
				for _, row := range log.view(tc.width - 1) {
					fmt.Fprintln(&buf, row)
				}
			}
			frame := ansi.Strip(buf.String())
			if strings.Contains(frame, "+9 -0") != tc.preview || strings.Contains(frame, "+1 -1") != tc.preview ||
				strings.Contains(frame, "└─") != tc.preview || strings.Contains(frame, "│ +") != (tc.preview && tc.width >= 80) {
				t.Fatalf("golden frame violates layout or expected summary:\n%s", frame)
			}
			dir := filepath.Join("..", "..", "test", "results")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "capture-"+phase+"-inline-"+tc.name+".ansi"), buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		})
	}
}

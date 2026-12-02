package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

func TestInlineDiffKeepsScrollbackAnchor(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var out bytes.Buffer
	tr := newTranscript(&out, 2, 11)
	tv := newToolView(tr, nil, t.TempDir())
	tv.setInlineDiffLines(6)
	for i := range 24 {
		tr.addLine(fmt.Sprintf("memo %02d", i), 79)
	}
	in := map[string]any{"path": "sample.txt", "content": strings.Repeat("x\n", 40)}
	tv.Start("write_file", in)
	tr.scrollLines(-10)
	want := tr.view(79)[0]
	out.Reset()
	for _, step := range []struct {
		name string
		run  func()
	}{
		{"finish", func() { tv.Finish("write_file", in, "ok", false, time.Millisecond) }},
		{"expanded", tv.Toggle},
		{"collapsed", tv.Toggle},
	} {
		step.run()
		if top := tr.view(79)[0]; top != want || out.Len() != 0 {
			t.Fatalf("%s: top %q (wanted %q), wrote %d bytes while scrolling", step.name, top, want, out.Len())
		}
	}
}

func TestInlineDiffHistoryFollowsShortScreenTitle(t *testing.T) {
	th := theme.Spectrum()
	withTheme(t, th)
	tty := statusTTY
	statusTTY = true
	t.Cleanup(func() { statusTTY = tty })

	var out bytes.Buffer
	tr := newTranscript(&out, 2, 27)
	tv := newToolView(tr, nil, t.TempDir())
	tv.setInlineDiffLines(6)
	chrome := replChrome{w: dynamicWriter{get: tr.writer}, tool: tv}
	in := map[string]any{"path": "during-resize.go", "content": "package sample\n"}
	chrome.ToolStarted("write_file", in)
	tv.SetTranscript(nil)
	out.Reset()
	chrome.ToolCalled("write_file", in, "ok", false, time.Millisecond)
	want := th.RenderToolLine("write_file", linkToolInput(in), "ok", false, time.Millisecond) + "\n"
	if out.String() != want {
		t.Fatalf("short-screen title changed bytes: %q != %q", out.String(), want)
	}
	tv.SetTranscript(tr)
	tools := tv.ToolBlocks()
	if len(tools) != 1 || !tools[0].DiffAvailable {
		t.Fatalf("lost trusted snapshot: %+v", tools)
	}
	id := tools[0].ID
	rows := buildTranscriptRows(tr, tools, map[blockID]bool{id: true}, 80)
	if len(rows) < 2 || rows[0].block != id || !strings.Contains(ansi.Strip(rows[0].text), "+1 -0") ||
		!strings.Contains(transcriptMarkdown(rows), "+package sample") {
		t.Fatalf("visible viewer title does not own the trusted diff: %+v", rows)
	}
}

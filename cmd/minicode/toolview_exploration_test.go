package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

type explorationFixture struct {
	tv *toolView
	tr *transcript
}

func newExplorationFixture(t *testing.T, out io.Writer) explorationFixture {
	t.Helper()
	withTheme(t, theme.Eclipse())
	tr := newTranscript(out, 1, 12)
	tr.setAnchored(true)
	tv := newToolView(tr, nil, t.TempDir())
	tv.groupExploration = true
	return explorationFixture{tv, tr}
}

func (f explorationFixture) finish(name, preview, output string, failed bool) {
	f.tv.Output(name, output)
	f.tv.Finish(name, nil, preview, failed, time.Millisecond)
}

func (f explorationFixture) call(name string, input map[string]any, output string, failed bool) {
	f.tv.Start(name, input)
	f.finish(name, output, output, failed)
}

func (f explorationFixture) frame(width int) string {
	f.tr.mu.Lock()
	defer f.tr.mu.Unlock()
	return tui.Strip(strings.Join(f.tr.flatRowsLocked(width), "\n"))
}

func (f explorationFixture) viewer(expanded map[blockID]bool) []transcriptRow {
	snap, tools := f.tv.viewerSnapshot(f.tr)
	return buildTranscriptRows(snap, tools, expanded, 120)
}

func TestExplorationReadDenialUsesCallbackOrError(t *testing.T) {
	for _, tc := range []struct {
		name     string
		callback bool
		failed   bool
	}{
		{name: "successful content"},
		{name: "permission callback", callback: true},
		{name: "tool error", failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExplorationFixture(t, io.Discard)
			f.call("glob", map[string]any{"pattern": "docs/*.md"}, "docs/guide.md", false)
			f.tv.Start("read_file", map[string]any{"path": "docs/guide.md"})
			id := f.tv.cur.id
			if tc.callback {
				f.tv.PermissionAsked(permission.Request{Tool: "read_file"})
				f.tv.PermissionResolved(false)
			}
			const preview = "用户拒绝是本节的例子。"
			f.finish("read_file", preview, preview+"\nBODY_MARKER", tc.failed)
			closed, open := transcriptMarkdown(f.viewer(nil)), transcriptMarkdown(f.viewer(map[blockID]bool{id: true}))
			if tc.callback || tc.failed {
				if !strings.Contains(f.frame(79), "1 成功 · 1 失败") ||
					strings.Contains(closed, "▸ ✖ read_file") || strings.Contains(open, "BODY_MARKER") {
					t.Fatalf("拒绝显示或明细异常：\n%s\n%s", f.frame(79), open)
				}
				return
			}
			if !strings.Contains(f.frame(79), "2 项 · 2 成功") || !strings.Contains(closed, "▸ ✔ read_file") ||
				strings.Contains(closed, "BODY_MARKER") || !strings.Contains(open, "BODY_MARKER") {
				t.Fatalf("成功读取的正文无法展开：\n%s\n%s", closed, open)
			}
		})
	}
}

func TestExplorationStartsInPlaceAndCollapsesSuccess(t *testing.T) {
	f := newExplorationFixture(t, io.Discard)
	glob := map[string]any{"pattern": "docs/*.md"}
	f.tv.Start("glob", glob)
	first := f.tv.cur.id
	if got := f.frame(79); got != "  ◐ glob(docs/*.md) → 运行中…" {
		t.Fatal(got)
	}
	f.finish("glob", "docs/guide.md", "docs/guide.md", false)
	f.tv.Start("grep", map[string]any{"pattern": "Draft:", "path": "docs/"})
	if got := f.frame(79); got != "  ◐ 探索 2 项 · 1 成功 · 1 运行中\n  └─ ◐ grep(Draft:, path=docs/) → 运行中…" ||
		f.tr.blocks[0].id != first || !f.tr.blocks[1].explorationHidden {
		t.Fatal(got)
	}
	f.finish("grep", "无匹配", "无匹配", false)
	if got := f.frame(79); got != "  ✔ 探索 2 项 · 2 成功" {
		t.Fatal(got)
	}
	f.call("read_file", map[string]any{"path": "docs/guide.md"}, "BODY", false)
	want := "  ✔ 探索 3 项 · 3 成功"
	if got := f.frame(79); got != want {
		t.Fatal(got)
	}
	f.tv.endExploration()
	f.tv.Toggle()
	if got := f.frame(79); got != want {
		t.Fatal(got)
	}
}

func TestExplorationFailureAndViewerKeepActualOrder(t *testing.T) {
	f := newExplorationFixture(t, io.Discard)
	prevLinks, prevBase := hyperlinksOn, linkBase
	hyperlinksOn, linkBase = true, t.TempDir()
	t.Cleanup(func() { hyperlinksOn, linkBase = prevLinks, prevBase })
	first := map[string]any{"pattern": "Draft:", "path": "docs/drafts/"}
	f.call("grep", first, "错误: 路径不存在或不可读: docs/drafts/", true)
	f.tr.addLine("ASYNC NOTICE", 79)
	f.tv.Start("read_file", map[string]any{"path": "docs/guide.md", "offset": 1, "limit": 2})
	page1 := f.tv.cur.id
	if got := f.frame(79); !strings.Contains(got, "1 失败 · 1 运行中\n  ├─ ✖ grep") ||
		!strings.Contains(got, "  └─ ◐ read_file") {
		t.Fatal(got)
	}
	f.finish("read_file", "# 页面 A", "# 页面 A", false)
	f.call("read_file", map[string]any{"path": "docs/guide.md", "offset": 3, "limit": 2}, "# 页面 B", false)
	page2 := f.tv.cur.id
	path := "docs/archive/终端布局说明-不存在的文件.md"
	f.tv.Start("read_file", map[string]any{"path": path})
	full := "错误: 文件不存在或不可读: " + path
	f.finish("read_file", "错误: 文件不", full, true)
	got := f.frame(200)
	if !strings.Contains(got, "探索 4 项 · 2 成功 · 2 失败\n  ├─ ✖ grep") ||
		!strings.Contains(got, "└─ ✖ read_file("+path+") → "+full) || strings.Contains(got, "docs/guide.md") ||
		!strings.HasSuffix(got, "ASYNC NOTICE") {
		t.Fatal(got)
	}
	narrow := f.frame(35)
	if !strings.Contains(narrow, "\n  │") {
		t.Fatal(narrow)
	}
	for _, line := range strings.Split(narrow, "\n") {
		if tui.TerminalWidth(line) > 35 {
			t.Fatalf("line exceeds viewport: %q", line)
		}
	}
	collapsed := f.viewer(nil)
	flat := transcriptMarkdown(collapsed)
	if len(collapsed) != 5 || !strings.Contains(flat, "ASYNC NOTICE\n▸ ✔ read_file") ||
		!strings.Contains(flat, "offset=1, limit=2") || !strings.Contains(flat, "offset=3, limit=2") ||
		strings.ContainsAny(flat, "\x1b") || strings.Contains(flat, "页面 A") ||
		len(searchTranscriptRows(collapsed, "offset=3")) != 1 {
		t.Fatal(flat)
	}
	for id, want := range map[blockID]string{page1: "页面 A", page2: "页面 B"} {
		rows := f.viewer(map[blockID]bool{id: true})
		dump := strings.TrimPrefix(scrollbackDumpSeq(rows), "\x1b[r")
		if strings.Contains(dump, "\x1b") || strings.Count(dump, "页面 ") != 1 ||
			len(searchTranscriptRows(rows, want)) != 1 || !strings.Contains(dump, want) {
			t.Fatal(dump)
		}
	}
}

func TestExplorationBoundariesAndEligibility(t *testing.T) {
	for _, tc := range []string{"response", "non exploration", "off", "line frame", "plain", "no transcript", "reset"} {
		t.Run(tc, func(t *testing.T) {
			f := newExplorationFixture(t, io.Discard)
			if tc == "off" {
				f.tv.groupExploration = false
			}
			if tc == "line frame" {
				withTheme(t, theme.Eclipse().Overlay(theme.Theme{InputFrame: "none"}))
			}
			if tc == "plain" {
				withTheme(t, theme.Plain())
			}
			if tc == "no transcript" {
				f.tv.SetTranscript(nil)
			}
			f.call("glob", map[string]any{"pattern": "*.md"}, "README.md", false)
			switch tc {
			case "response":
				replChrome{w: io.Discard, tool: f.tv}.TurnStats(2, 3, 1, 2)
			case "non exploration":
				f.call("edit_file", map[string]any{"path": "go.mod"}, "", true)
			case "reset":
				f.tr.reset()
				f.tv.ResetHistory()
			}
			f.call("grep", map[string]any{"pattern": "abc"}, "无匹配", false)
			if got := f.frame(79); strings.Contains(got, "探索") || strings.Contains(got, "运行中") {
				t.Fatal(got)
			}
			if tc == "response" || tc == "off" {
				f.tv.Toggle()
				if got := f.frame(79); !strings.Contains(got, "└─ 无匹配") {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestExplorationResizeDetachesRunningCall(t *testing.T) {
	for _, completed := range []int{1, 2} {
		for _, riseBeforeFinish := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/%t", completed, riseBeforeFinish), func(t *testing.T) {
				f := newExplorationFixture(t, io.Discard)
				c := replChrome{w: f.tr.writer(), tool: f.tv}
				for range completed {
					f.call("glob", map[string]any{"pattern": "*.md"}, "README.md", false)
				}
				args := map[string]any{"path": "page.md", "offset": 3, "limit": 2}
				c.ToolStarted("read_file", args)
				f.tr.setAnchored(false)
				f.tv.SetTranscript(nil)
				if riseBeforeFinish {
					f.tr.setAnchored(true)
					f.tv.SetTranscript(f.tr)
				}
				c.ToolOutput("read_file", "AFTER RESIZE")
				c.ToolCalled("read_file", args, "AFTER RESIZE", false, time.Millisecond)
				if !riseBeforeFinish {
					f.tr.setAnchored(true)
					f.tv.SetTranscript(f.tr)
				}
				f.call("grep", map[string]any{"pattern": "fresh"}, "无匹配", false)
				got := f.frame(79)
				if strings.Contains(got, "运行中") || strings.Count(got, "read_file(page.md)") != 1 ||
					strings.Count(got, "探索 2 项") != completed-1 || !strings.Contains(got, "grep(fresh)") {
					t.Fatal(got)
				}
				rows := f.viewer(map[blockID]bool{})
				if strings.Count(transcriptMarkdown(rows), "offset=3, limit=2") != 1 ||
					len(searchTranscriptRows(rows, "grep(fresh)")) != 1 {
					t.Fatal(transcriptMarkdown(rows))
				}
			})
		}
	}
}

func TestExplorationLookbackAndHistoryEviction(t *testing.T) {
	for _, byBytes := range []bool{false, true} {
		t.Run(fmt.Sprint(byBytes), func(t *testing.T) {
			var out bytes.Buffer
			f := newExplorationFixture(t, &out)
			for i := range 35 {
				f.tr.addLine(fmt.Sprintf("old line %d", i), 79)
			}
			long := strings.Repeat("x", toolHistoryLineMax+400)
			f.tv.Start("read_file", map[string]any{"path": "first.md", "offset": 7, "limit": 40})
			f.finish("read_file", "short preview", strings.Repeat(long+"\n", 40), false)
			first := f.tv.cur.id
			if h := f.tv.ToolBlocks(); len(h) != 1 || len(h[0].Details) != 31 ||
				len(h[0].Details[0]) > toolHistoryLineMax+len("…") {
				t.Fatal("existing detail limits were not applied")
			}
			f.tr.scrollLines(-12)
			top := f.tr.view(79)[0]
			out.Reset()
			if byBytes {
				// 由命令/diff 共用的预算逼出淘汰，与条数条件独立。
				f.tv.histBytes = toolHistoryBytes
			}
			newCalls := 1
			if !byBytes {
				newCalls = toolHistoryMax
			}
			for range newCalls {
				f.call("grep", map[string]any{"pattern": "repeat"}, "无匹配", false)
			}
			if out.Len() != 0 || f.tr.view(79)[0] != top {
				t.Fatal("background update moved or painted the PageUp viewport")
			}
			f.tr.reflow(35, 1, 12)
			if f.tr.view(35)[0] != top {
				t.Fatal("narrow resize lost the PageUp anchor")
			}
			rows := f.viewer(map[blockID]bool{first: true})
			plain := transcriptMarkdown(rows)
			if strings.Contains(plain, "▸ ✔ read_file") || strings.Contains(plain, "▾ ✔ read_file") ||
				strings.Count(plain, "offset=7, limit=40") != 1 ||
				strings.Count(plain, "grep(repeat)") != newCalls {
				t.Fatal(plain)
			}
			if got := f.frame(79); !strings.Contains(got, fmt.Sprintf("探索 %d 项 · %d 成功", newCalls+1, newCalls+1)) ||
				strings.Contains(got, "read_file(first.md)") {
				t.Fatal(got)
			}
		})
	}
}

package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui"
)

type tailFixture struct {
	tv    *toolView
	h     *commandHooks
	in    map[string]any
	write func(tools.CommandStream, []byte)
}

func startTail(t *testing.T, out io.Writer, lines int) *tailFixture {
	t.Helper()
	withTheme(t, theme.Eclipse())
	tr := newTranscript(out, 1, 10)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())
	tv.commandTailLines = lines
	in := map[string]any{"command": "make check"}
	tv.Start("run_command", in)
	h := newCommandHooks(tv, nil)
	h.Started(1, "make check")
	cb := h.BindCommandBytes(1)
	h.ProcessStarted(1)
	t.Cleanup(func() { h.ForegroundEnded(1) })
	return &tailFixture{tv, h, in, cb}
}

func (f *tailFixture) finish(preview string, failed bool) {
	f.h.ForegroundEnded(1)
	f.tv.Output("run_command", preview)
	f.tv.Finish("run_command", f.in, preview, failed, 2*time.Second)
}

func tailFrame(tr *transcript) string {
	return strings.TrimRight(tui.Strip(strings.Join(tr.view(80), "\n")), "\n")
}

func TestTailGoldenFrames(t *testing.T) {
	for _, tc := range []struct {
		name, output, preview, want string
		budget                      int
	}{
		{"success", "hello\n", "[exit 0]\nhello", "  ✔ bash(make check) → exit 0 · 2.0s ▸", 4},
		{"silent", "", "[exit 0]", "  ✔ bash(make check) → exit 0 · 2.0s ▸", 4},
		{"failure", "one\n2\n3\n4\n5\n6\nlast", "[exit 9]\nHEAD", "  ✖ bash(make check) → exit 9 · 2.0s ▸\n  └─ 2\n  │  3\n  │  4\n  │  5\n  │  6\n  │  last", 4},
		{"disabled", "hello\n", "[exit 0]\nhello", "  ✔ bash(make check) → exit 0 · hello · 2.0s ▸", 0},
		{"interrupted", "one\ntwo", "(命令已被用户中断)", "  ✖ bash(make check) → (命令已被用户中断) · 2.0s ▸\n  └─ one\n  │  two", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startTail(t, io.Discard, tc.budget)
			if f.write != nil {
				f.write(tools.CommandStderr, []byte(tc.output))
				f.tv.Toggle()
			}
			f.finish(tc.preview, tc.name == "interrupted")
			if got := tailFrame(f.tv.trans); got != tc.want {
				t.Fatalf("frame:\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

func TestTailRunningGoldenAndRecovery(t *testing.T) {
	f := startTail(t, io.Discard, 4)
	f.write(tools.CommandStdout, []byte("1\n2\n3\n4\n5\n"))
	f.h.ForegroundEnded(1) // 固定时钟绘制黄金帧。
	f.tv.cur.RunningElapsed = 1500 * time.Millisecond
	f.tv.paintTailLocked(f.tv.cur)
	title := "  ◐ bash(make check) → 运行中… · 1.5s"
	if got := tailFrame(f.tv.trans); got != title+" ▾\n  └─ 2\n  │  3\n  │  4\n  │  5" {
		t.Fatal(got)
	}
	f.tv.Toggle()
	if got := tailFrame(f.tv.trans); got != title+" ▸" {
		t.Fatal(got)
	}
	f.write(tools.CommandStdout, []byte("six\rsealed"))
	f.tv.Toggle()
	if got := tailFrame(f.tv.trans); !strings.HasSuffix(got, "  │  sealed") || strings.Contains(got, "  └─ 2") {
		t.Fatal(got)
	}
}

func TestTailAdmissionAndDenial(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		th            theme.Theme
		fixed         bool
		lines         int
	}{
		{"task", "make check", theme.Eclipse(), true, 4}, {"run_command", "different", theme.Eclipse(), true, 4},
		{"run_command", "make check", theme.Plain(), true, 4}, {"run_command", "make check", theme.Eclipse().Overlay(theme.Theme{InputFrame: "none"}), true, 4},
		{"run_command", "make check", theme.Eclipse(), false, 4}, {"run_command", "make check", theme.Eclipse(), true, 0},
	} {
		withTheme(t, tc.th)
		tv := newToolView(nil, nil, "")
		if tc.fixed {
			tv.trans = newTranscript(io.Discard, 1, 15)
		}
		tv.commandTailLines = tc.lines
		tv.Start(tc.name, map[string]any{"command": "make check"})
		h := newCommandHooks(tv, nil)
		h.Started(1, tc.command)
		if h.BindCommandBytes(1) != nil {
			t.Fatalf("admitted %+v", tc)
		}
	}
	withTheme(t, theme.Eclipse())
	tv := newToolView(newTranscript(io.Discard, 1, 15), nil, "")
	tv.commandTailLines = 4
	in := map[string]any{"command": "make check"}
	tv.Start("run_command", in)
	tv.Finish("run_command", in, "用户拒绝执行该命令。", false, time.Second)
	if got := tailFrame(tv.trans); got != "  ✖ bash(make check) → 用户拒绝执行该命令。" || len(tv.trans.blocks) != 1 {
		t.Fatal(got)
	}
}

func TestTailLookbackClamp(t *testing.T) {
	for _, history := range []int{3, 15} {
		var out bytes.Buffer
		f := startTail(t, &out, 4)
		f.h.ForegroundEnded(1)
		tr := f.tv.trans
		for i := range history {
			tr.addLine(fmt.Sprint(i), 80)
		}
		f.write(tools.CommandStdout, []byte("a\nb\nc\nd"))
		f.tv.paintTailLocked(f.tv.cur)
		tr.reflow(80, 1, 5)
		tr.scrollLines(-1)
		anchor := tr.view(80)[0]
		out.Reset()
		f.tv.paintTailLocked(f.tv.cur)
		if out.Len() != 0 || tr.view(80)[0] != anchor {
			t.Fatal("equal-height refresh changed viewport")
		}
		// 收口移除尾盒:较短账本被钳到底,较长账本仍能保住历史锚点。
		if history == 15 {
			tr.scrollLines(-2)
			anchor = tr.view(80)[0]
		}
		f.finish("[exit 0]", false)
		if history == 3 {
			repaint := out.String()
			out.Reset()
			tr.repaint(80)
			if tr.offset != 0 || repaint == "" || out.String() != repaint {
				t.Fatalf("clamp: offset=%d bytes=%d", tr.offset, out.Len())
			}
		} else if tr.offset == 0 || out.Len() != 0 || tr.view(80)[0] != anchor || tailFrame(tr) != "7\n8\n9\n10\n11" {
			t.Fatalf("lookback: %q", tr.view(80))
		}
	}
}

func TestTailFailureDetailsAndEviction(t *testing.T) {
	f := startTail(t, io.Discard, 4)
	for i := range 100 {
		f.write(tools.CommandStderr, []byte(fmt.Sprintf("real-%02d\n", i)))
	}
	f.finish("[exit 2]\nmodel head only", false)
	tv := f.tv
	if len(tv.trans.blocks) != 7 || !strings.Contains(tailFrame(tv.trans), "real-99") {
		t.Fatal(tailFrame(tv.trans))
	}
	tv.Toggle()
	if len(tv.trans.blocks) != 31 || !strings.Contains(tv.trans.lines[1], "real-70") {
		t.Fatal(tv.trans.lines)
	}
	rows := func(open bool) string {
		return transcriptMarkdown(buildTranscriptRows(tv.trans, tv.ToolBlocks(), map[blockID]bool{tv.cur.id: open}, 80))
	}
	if strings.Contains(rows(false), "real-") || strings.Count(rows(true), "real-99") != 1 {
		t.Fatal(rows(true))
	}
	tv.Start("read_file", nil)
	if len(tv.trans.blocks) != 8 || strings.Contains(tailFrame(tv.trans), "real-70") {
		t.Fatal(tv.trans.lines)
	}
	for range toolHistoryMax {
		tv.Start("read_file", nil)
		tv.Output("read_file", "read")
		tv.Finish("read_file", nil, "done", false, time.Second)
	}
	if strings.Contains(strings.Join(tv.trans.lines, " "), "real-") || strings.Contains(tv.trans.lines[0], "▸") {
		t.Fatal("evicted tail still visible")
	}
}

func TestTailBackgroundOrder(t *testing.T) {
	for _, early := range []bool{true, false} {
		for _, code := range []int{0, 7} {
			f := startTail(t, io.Discard, 4)
			f.write(tools.CommandStdout, []byte("first\n"))
			f.h.Backgrounded(1, 5)
			f.write(tools.CommandStderr, []byte("late"))
			if strings.Contains(tailFrame(f.tv.trans), "first") {
				t.Fatal("handoff leaked body")
			}
			if early {
				f.h.Finished(1, 5, code)
			}
			f.tv.Output("run_command", "handoff")
			f.tv.Finish("run_command", f.in, "已转后台任务 #5", false, time.Second)
			if !early {
				f.tv.Start("read_file", nil)
				f.h.Finished(1, 5, code)
			}
			got := tailFrame(f.tv.trans)
			if !strings.Contains(got, fmt.Sprintf("后台 #5 完成 → exit %d", code)) || strings.Contains(got, "late") != (code != 0) || len(f.h.binds) != 0 {
				t.Fatal(got)
			}
		}
	}
}

func TestTailConcurrentTimerAndToggle(t *testing.T) {
	f := startTail(t, io.Discard, 4)
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 100 {
			f.write(tools.CommandStdout, []byte("a\n"))
			time.Sleep(time.Millisecond)
		}
	})
	wg.Go(func() {
		for range 100 {
			f.tv.Toggle()
			time.Sleep(time.Millisecond)
		}
	})
	wg.Wait()
	f.finish("[exit 0]", false)
	time.Sleep(2 * streamThrottle)
	if len(f.tv.trans.lines) != 1 || len(f.h.binds) != 0 {
		t.Fatal(f.tv.trans.lines)
	}
}

func TestTailBoundTranscriptAndBudget(t *testing.T) {
	for _, evict := range []bool{false, true} {
		f := startTail(t, io.Discard, 4)
		f.h.Backgrounded(1, 3)
		f.tv.Output("run_command", "handoff")
		f.tv.Finish("run_command", f.in, "handoff", false, time.Second)
		old := f.tv.trans
		original := f.tv.cur
		if evict {
			f.tv.Start("read_file", nil)
			f.tv.histBytes += toolHistoryBytes
			f.tv.Output("read_file", "content")
			f.tv.Finish("read_file", nil, "done", false, time.Second)
		} else {
			f.tv.ResetHistory()
			f.tv.SetTranscript(newTranscript(io.Discard, 1, 10))
			f.tv.Start("read_file", nil) // 新记录本内块号与旧卡相同。
		}
		f.write(tools.CommandStdout, []byte("stale"))
		before := strings.Join(f.tv.trans.lines, "\n")
		bytesBefore, countBefore := f.tv.histBytes, len(f.tv.history)
		f.h.Finished(1, 3, 3)
		got := strings.Join(f.tv.trans.lines, "\n")
		if evict {
			if !strings.Contains(old.lines[0], "exit 3") || strings.Contains(old.lines[0], "▸") ||
				f.tv.histBytes != bytesBefore || len(f.tv.history) != countBefore || original.tail.buffer != nil || len(original.tail.final) != 0 {
				t.Fatalf("evicted card restored data or lost status: %s", got)
			}
		} else if got != before || strings.Contains(old.lines[0], "exit 3") {
			t.Fatalf("stale callback updated a cleared session: %s", got)
		}
		if strings.Contains(strings.Join(old.lines, "\n"), "stale") {
			t.Fatal("evicted output returned")
		}
	}
}

func TestTailNarrowTitleAndBodyReflow(t *testing.T) {
	f := startTail(t, io.Discard, 4)
	f.h.ForegroundEnded(1)
	command := "qa " + strings.Repeat("👩‍💻1️⃣中\t", 20)
	f.tv.cur.Input = map[string]any{"command": command}
	f.write(tools.CommandStderr, []byte(strings.Repeat("👩‍💻1️⃣中", 15)))
	f.finish("[exit 3]", false)
	for _, width := range []int{80, 40, 52, 240} {
		f.tv.trans.reflow(width, 1, 10)
		rows := f.tv.trans.view(width)
		if !strings.HasSuffix(tui.Strip(rows[0]), "▸") || !strings.Contains(tui.Strip(rows[1]), "└─") {
			t.Fatal(rows)
		}
		for _, row := range rows {
			if tui.TerminalWidth(row) >= width {
				t.Fatalf("row wrapped at %d: %q", width, row)
			}
		}
	}
}

func TestTailStartFailure(t *testing.T) {
	withTheme(t, theme.Eclipse())
	tv := newToolView(newTranscript(io.Discard, 1, 10), nil, "")
	tv.commandTailLines = 4
	in := map[string]any{"command": "ls"}
	tv.Start("run_command", in)
	h := newCommandHooks(tv, nil)
	h.Started(1, "ls")
	if h.BindCommandBytes(1) == nil {
		t.Fatal("expected a provisional binding")
	}
	h.ForegroundEnded(1)
	tv.Finish("run_command", in, "错误: 命令无法启动", true, time.Second)
	if len(h.binds) != 0 || tv.cur.CommandTail || len(tv.trans.blocks) != 1 {
		t.Fatal(tailFrame(tv.trans))
	}
}

func TestTailExcludedChildDrainsLegacyPreview(t *testing.T) {
	withTheme(t, theme.Eclipse())
	tv := newToolView(newTranscript(io.Discard, 1, 10), nil, "")
	tv.commandTailLines = 4
	tv.Start("task", map[string]any{"prompt": "inspect"})
	h := newCommandHooks(tv, nil)
	h.Started(1, "cat sample.txt")
	if h.BindCommandBytes(1) != nil {
		t.Fatal("child attached tail")
	}
	h.Chunk(1, "child preview")
	h.ForegroundEnded(1)
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(tailFrame(tv.trans), "child preview") {
		if time.Now().After(deadline) {
			t.Fatal("lost scheduled child preview after foreground exit")
		}
		time.Sleep(time.Millisecond)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.binds) != 0 {
		t.Fatal("legacy timer leaked binding")
	}
}

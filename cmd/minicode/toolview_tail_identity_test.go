package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tools"
)

func TestTailReceiptFollowsToolStart(t *testing.T) {
	for _, first := range []string{"", "first diagnostic"} {
		for _, earlyRestore := range []bool{false, true} {
			t.Run(fmt.Sprintf("first=%q/restore-before-result=%v", first, earlyRestore), func(t *testing.T) {
				f := startTail(t, io.Discard, 4)
				f.write(tools.CommandStderr, []byte(first))
				f.finish("[exit 7]", false)
				owner := f.tv.cur
				tr := f.tv.trans
				chrome := replChrome{tool: f.tv, w: tr.writer()}
				title, originalOutput := tr.lines[0], owner.Output
				f.tv.SetTranscript(nil)
				// 两次连命令参数也相同，不能把名称或参数相等当成同一次调用。
				chrome.ToolStarted("run_command", f.in)
				if earlyRestore {
					f.tv.SetTranscript(tr)
				}
				const marker = "output of second invocation"
				chrome.ToolOutput("run_command", "[exit 0]\n"+marker)
				chrome.ToolCalled("run_command", f.in, "[exit 0]", false, time.Second)
				f.tv.SetTranscript(tr)
				if tr.lines[0] != title || owner.Output != originalOutput {
					t.Fatalf("first card changed: %q, %q", tr.lines[0], owner.Output)
				}
				snap, history := f.tv.viewerSnapshot(tr)
				state := transcriptViewState{rows: buildTranscriptRows(snap, history, map[blockID]bool{owner.id: true}, 100)}
				state.search(marker)
				md := transcriptMarkdown(state.rows)
				if len(state.hits) != 0 || strings.Contains(md, marker) ||
					(first != "" && strings.Count(md, first) != 1) || strings.Count(md, "exit 7") != 1 {
					t.Fatal(md)
				}
			})
		}
	}
}

func TestResetDiscardsStartingAndRunningObservers(t *testing.T) {
	for _, started := range []bool{false, true} {
		withTheme(t, theme.Spectrum())
		tr := newTranscript(io.Discard, 1, 8)
		tv := newToolView(tr, nil, t.TempDir())
		tv.commandTailLines = 4
		in := map[string]any{"command": "make check"}
		tv.Start("run_command", in)
		h := newCommandHooks(tv, nil)
		h.Started(1, "make check")
		tail := h.binds[1].tail
		write := h.BindCommandBytes(1)
		if started {
			h.ProcessStarted(1)
		}
		tv.ResetHistory()
		tv.SetTranscript(newTranscript(io.Discard, 1, 8))
		tv.Start("run_command", in)
		if !started {
			h.ProcessStarted(1)
		}
		write(tools.CommandStderr, []byte("stale"))
		h.ForegroundEnded(1)
		if tail.buffer != nil || tv.cur.tail != nil || strings.Contains(tailFrame(tv.trans), "stale") {
			t.Fatalf("observer crossed reset, process already started=%v", started)
		}
	}
}

func TestScrollbackReleasesObserverWhileBackgroundOutputSurvives(t *testing.T) {
	screen, src := newScrollRepl(t, &syncBuf{})
	src.SetFixedSize(80, 24)
	screen.start()
	tv := screen.tool
	tv.commandTailLines = 4
	h := newCommandHooks(tv, nil)
	runner := tools.NewCommandRunner(tools.WithCommandTimeout(100*time.Millisecond), tools.WithCommandHooks(h))
	h.bgNotify = newBgNotifier(runner, true)
	dir := t.TempDir()
	script := "echo before; while [ ! -f release ]; do sleep .01; done; echo after-out; echo after-error >&2; exit 4"
	if err := os.WriteFile(filepath.Join(dir, "job.sh"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	in := map[string]any{"command": "sh job.sh"}
	release := filepath.Join(dir, "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0600) })
	tv.Start("run_command", in)
	handoff, failed := runner.NewTool(dir, permission.NewGate(permission.ModeYolo, permission.Rules{}, nil, nil)).Run(context.Background(), in)
	if failed || !strings.Contains(handoff, "已转后台任务 #1") {
		t.Fatal(handoff)
	}
	tv.Output("run_command", handoff)
	tv.Finish("run_command", in, handoff, false, time.Second)
	old := tv.cur
	binding := h.binds[1]
	// 让待退出任务离开 cur，仅由历史和字节回调持有它的显示缓存。
	tv.Start("read_file", nil)
	screen.leaveAlt()
	if screen.trans != nil {
		t.Fatal("scrollback did not leave fixed layout")
	}
	if runner.Background().Live() != 1 || binding.card != nil {
		t.Error("running background job still owns a discarded card or was stopped")
	}
	newTr := newTranscript(io.Discard, 1, 8)
	tv.SetTranscript(newTr)
	tv.Start("run_command", in)
	newTitle := tailFrame(newTr)
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		h.mu.Lock()
		done := len(h.binds) == 0
		h.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background command did not exit")
		}
		time.Sleep(time.Millisecond)
	}
	output, failed := runner.NewOutputTool().Run(context.Background(), map[string]any{"id": 1})
	if failed || !strings.Contains(output, "已完成 exit 4") || !strings.Contains(output, "before\nafter-out\n") || !strings.Contains(output, "[stderr]\nafter-error") {
		t.Fatalf("lost task output: %s", output)
	}
	if msg, ok := h.bgNotify.take(); !ok || !strings.Contains(msg, "后台任务 #1") || !strings.Contains(msg, output) {
		t.Fatalf("lost completion notification: %s", msg)
	}
	if old.tail.buffer != nil || tailFrame(newTr) != newTitle || strings.Contains(tailFrame(old.trans), "after-error") {
		t.Fatal("stale display cache or terminal update")
	}
}

func TestResetDetachesEvictedBackgroundCard(t *testing.T) {
	f := startTail(t, io.Discard, 4)
	old := f.tv.cur
	old.trans.addLine("keep the discarded transcript intact", 80)
	job := f.h.binds[1]
	var bell strings.Builder
	f.h.nt = newNotifier(&bell, true)
	f.h.Backgrounded(1, 41)
	const handoff = "已转后台任务 #41"
	f.tv.Output("run_command", handoff)
	f.tv.Finish("run_command", f.in, handoff, false, time.Second)
	for range toolHistoryMax {
		f.tv.Start("read_file", nil)
		f.tv.Output("read_file", "detail")
		f.tv.Finish("read_file", nil, "done", false, time.Second)
	}
	if old.tail.buffer != nil || job.bgID != 41 || len(f.tv.history) != toolHistoryMax {
		t.Fatal("expected an evicted card with a pending job")
	}
	before := strings.Join(old.trans.lines, "\n")
	f.tv.SetTranscript(nil)
	f.tv.ResetHistory()
	if job.card != nil {
		t.Error("pending job retained the evicted card after reset")
	}
	replacement := newTranscript(io.Discard, 1, 8)
	f.tv.SetTranscript(replacement)
	f.tv.Start("run_command", f.in)
	newTitle := tailFrame(replacement)
	f.write(tools.CommandStdout, []byte("obsolete output"))
	f.h.Finished(1, 41, 7)
	if f.h.binds[1] != nil || bell.String() != "\a" || tailFrame(replacement) != newTitle ||
		strings.Join(old.trans.lines, "\n") != before {
		t.Fatal("late exit changed the transcript or lost its notification")
	}
}

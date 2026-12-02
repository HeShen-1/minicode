package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/charmbracelet/colorprofile"
)

func TestTailExitAcrossLineModeMigration(t *testing.T) {
	for _, order := range []string{"before-block", "before-restore", "after-restore"} {
		t.Run(order, func(t *testing.T) {
			f := startTail(t, io.Discard, 4)
			tr := f.tv.trans
			f.tv.SetTranscript(nil)
			f.h.Backgrounded(1, 1)
			const handoff = "已转后台任务 #1"
			f.tv.Output("run_command", handoff)
			if f.tv.Finish("run_command", f.in, handoff, false, time.Second) {
				t.Fatal("expected line mode")
			}
			exit := func() {
				f.write(tools.CommandStderr, []byte("late diagnostic\n"))
				f.h.Finished(1, 1, 4)
			}
			if order == "before-block" {
				exit()
			}
			if !f.tv.bindLineModeCompletion(tr.writer(), "run_command", handoff) {
				t.Fatal("missing migrated title")
			}
			if order == "before-restore" {
				exit()
			}
			f.tv.SetTranscript(tr)
			if order == "after-restore" {
				exit()
			}
			if got := tailFrame(tr); strings.Count(got, "exit 4") != 1 || strings.Count(got, "late diagnostic") != 1 || strings.Contains(got, handoff) {
				t.Fatal(got)
			}
		})
	}
}

func TestTailFailureStreamSelection(t *testing.T) {
	for _, order := range []string{"stderr-first", "stdout-first", "stdout-only"} {
		t.Run(order, func(t *testing.T) {
			f := startTail(t, io.Discard, 4)
			stderr := func() { f.write(tools.CommandStderr, []byte("diagnostic\ndiagnostic\n")) }
			if order == "stderr-first" {
				stderr()
			}
			for i := range 100 {
				f.write(tools.CommandStdout, []byte(fmt.Sprintf("out-%02d\n", i)))
			}
			if order == "stdout-first" {
				stderr()
			}
			f.h.ForegroundEnded(1)
			f.tv.paintTailLocked(f.tv.cur)
			running := tailFrame(f.tv.trans)
			if strings.Contains(running, "diagnostic") != (order == "stdout-first") {
				t.Fatal(running)
			}
			f.finish("[exit 7]\nmodel head", false)
			inline := tailFrame(f.tv.trans)
			outCount := 4
			if order == "stdout-only" {
				outCount = 6
			}
			if strings.Count(inline, "diagnostic") != 6-outCount || strings.Count(inline, "out-") != outCount || !strings.Contains(inline, "out-99") {
				t.Fatal(inline)
			}
			hist := f.tv.ToolBlocks()
			if len(hist) != 1 || len(hist[0].Details) != 30 {
				t.Fatalf("history: %+v", hist)
			}
			detail := strings.Join(hist[0].Details, "\n")
			if strings.Count(detail, "diagnostic") != 6-outCount || !strings.Contains(detail, "out-99") || strings.Contains(detail, "model head") {
				t.Fatal(detail)
			}
		})
	}
}

func TestTailSilentNonzeroHasOnlyStatus(t *testing.T) {
	for _, bg := range []bool{false, true} {
		f := startTail(t, io.Discard, 4)
		if bg {
			f.h.Backgrounded(1, 5)
			f.tv.Output("run_command", "已转后台任务 #5")
			f.tv.Finish("run_command", f.in, "已转后台任务 #5", false, time.Second)
			f.h.Finished(1, 5, 7)
		} else {
			f.finish("[exit 7]", false)
		}
		tr := f.tv.trans
		rows := buildTranscriptRows(tr, f.tv.ToolBlocks(), map[blockID]bool{f.tv.cur.id: true}, 80)
		if got := transcriptMarkdown(rows); strings.Count(got, "exit 7") != 1 || strings.Contains(tailFrame(tr), "▸") || len(f.tv.ToolBlocks()) != 0 {
			t.Fatalf("background=%v: %q", bg, got)
		}
	}
}

func TestTailViewerOwnsScreenDuringBackgroundExit(t *testing.T) {
	var raw bytes.Buffer
	screen := newScreenProfile(&raw, colorprofile.TrueColor)
	f := startTail(t, screen.writer(), 4)
	f.h.Backgrounded(1, 1)
	f.tv.Output("run_command", "已转后台任务 #1")
	f.tv.Finish("run_command", f.in, "已转后台任务 #1", false, time.Second)
	src := newDispatchSrc()
	done := make(chan struct{})
	go func() {
		runTranscriptViewer(screen, src, f.tv.trans, f.tv)
		close(done)
	}()
	defer func() {
		src.dispatch([]inputEvent{{Kind: evEcho, Text: "q"}})
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("viewer did not close")
		}
	}()
	capture := func() string {
		screen.mu.Lock()
		defer screen.mu.Unlock()
		return raw.String()
	}
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(capture(), "Enter/Space") {
		if time.Now().After(deadline) {
			t.Fatal("viewer did not open")
		}
		time.Sleep(time.Millisecond)
	}
	before := capture()
	f.write(tools.CommandStderr, []byte("late diagnostic\n"))
	f.h.Finished(1, 1, 4)
	if capture() != before {
		t.Error("background exit wrote into the fullscreen viewer")
	}
	rows := buildTranscriptRows(f.tv.trans, f.tv.ToolBlocks(), map[blockID]bool{f.tv.cur.id: true}, 80)
	if got := transcriptMarkdown(rows); !strings.Contains(got, "exit 4") || strings.Count(got, "late diagnostic") != 1 {
		t.Fatal(got)
	}
}

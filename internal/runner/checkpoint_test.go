package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
)

type scriptedStep struct {
	calls  []llm.ToolCall
	answer string
	onCall func()
}

func scriptedModel(steps ...scriptedStep) runnerModel {
	idx := 0
	return runnerModel{stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
		if idx >= len(steps) {
			return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}}
		}
		step := steps[idx]
		idx++
		if step.onCall != nil {
			step.onCall()
		}
		if len(step.calls) > 0 {
			evs := make([]llm.StreamEvent, 0, len(step.calls)+1)
			for _, c := range step.calls {
				evs = append(evs, llm.StreamEvent{Kind: llm.EventToolCall, Call: c})
			}
			evs = append(evs, llm.StreamEvent{Kind: llm.EventDone, StopReason: "tool_calls"})
			return evs
		}
		return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: step.answer}, {Kind: llm.EventDone, StopReason: "stop"}}
	}}
}

func newCheckpointEngine(t *testing.T, base string, mode permission.Mode, model llm.LanguageModel) (*Engine, *sessions.Recorder) {
	t.Helper()
	rec := sessions.New(t.TempDir())
	t.Cleanup(rec.Close)
	return New(config.RuntimeConfig{Base: base, Mode: mode}, model, rec), rec
}

func readSessionAudit(t *testing.T, rec *sessions.Recorder, sessionID string) sessions.AuditReport {
	t.Helper()
	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatalf("open session log: %v", err)
	}
	defer f.Close()
	report, err := sessions.ReadAudit(f, sessionID, 0)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	return report
}

func TestCheckpointModifyAndCreateUndoRestoresBytesModeAndRemovesNewFile(t *testing.T) {
	base := t.TempDir()
	existing := filepath.Join(base, "script.sh")
	origBody := []byte("#!/bin/sh\necho old\n")
	if err := os.WriteFile(existing, origBody, 0o750); err != nil {
		t.Fatal(err)
	}
	// 显式 Chmod 绕过进程 umask，确保测试断言真实权限位还原。
	if err := os.Chmod(existing, 0o750); err != nil {
		t.Fatal(err)
	}

	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{
			{ID: "c1", Name: "write_file", Input: map[string]any{"path": "script.sh", "content": "#!/bin/sh\necho new\n"}},
			{ID: "c2", Name: "write_file", Input: map[string]any{"path": "nested/created.txt", "content": "fresh file\n"}},
		}},
		scriptedStep{answer: "updated both"},
	)
	engine, rec := newCheckpointEngine(t, base, permission.ModeWork, model)

	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "update files"}, nil, nil)
	if res.Outcome != TurnOK || engine.UndoCount() != 1 {
		t.Fatalf("RunTurn = %+v, UndoCount = %d", res, engine.UndoCount())
	}

	undoRes, err := engine.UndoLastTurn(context.Background())
	if err != nil {
		t.Fatalf("UndoLastTurn: %v", err)
	}
	if undoRes.Turn != 1 || undoRes.Remaining != 0 || undoRes.HadCommands {
		t.Fatalf("unexpected UndoResult: %+v", undoRes)
	}
	if !slices.Equal(undoRes.Restored, []string{"script.sh"}) || !slices.Equal(undoRes.Removed, []string{"nested/created.txt"}) {
		t.Fatalf("restored=%v removed=%v", undoRes.Restored, undoRes.Removed)
	}
	gotBody, err := os.ReadFile(existing)
	if err != nil || !bytes.Equal(gotBody, origBody) {
		t.Fatalf("restored content = %q (%v), want %q", gotBody, err, origBody)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(existing)
		if err != nil || info.Mode().Perm() != 0o750 {
			t.Fatalf("restored mode = %o (%v), want 0750", info.Mode().Perm(), err)
		}
	}
	if _, err := os.Lstat(filepath.Join(base, "nested/created.txt")); !os.IsNotExist(err) {
		t.Fatalf("created file was not removed: %v", err)
	}
	if info, err := os.Stat(filepath.Join(base, "nested")); err != nil || !info.IsDir() {
		t.Fatalf("parent directory must be preserved: info=%v err=%v", info, err)
	}

	report := readSessionAudit(t, rec, res.SessionID)
	if len(report.Undos) != 1 || report.Undos[0].Outcome != "ok" || report.Undos[0].TargetTurn != 1 ||
		!slices.Equal(report.Undos[0].Restored, []string{"script.sh"}) || !slices.Equal(report.Undos[0].Removed, []string{"nested/created.txt"}) {
		t.Fatalf("unexpected undo audit: %+v", report.Undos)
	}
	if _, err := engine.UndoLastTurn(context.Background()); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("second UndoLastTurn = %v, want ErrNothingToUndo", err)
	}
}

func TestCheckpointMultiEditSameFilePreservesOriginalAndLIFOMultiTurn(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "notes.txt")
	if err := os.WriteFile(path, []byte("v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	model := scriptedModel(
		// Turn 1: read + two sequential edits to the same file, plus create+edit new file.
		scriptedStep{calls: []llm.ToolCall{{ID: "t1-r", Name: "read_file", Input: map[string]any{"path": "notes.txt"}}}},
		scriptedStep{calls: []llm.ToolCall{{ID: "t1-e1", Name: "edit_file", Input: map[string]any{"path": "notes.txt", "old_string": "v0", "new_string": "v1"}}}},
		scriptedStep{calls: []llm.ToolCall{{ID: "t1-e2", Name: "edit_file", Input: map[string]any{"path": "notes.txt", "old_string": "v1", "new_string": "v2"}}}},
		scriptedStep{calls: []llm.ToolCall{{ID: "t1-w1", Name: "write_file", Input: map[string]any{"path": "temp.txt", "content": "a"}}}},
		scriptedStep{calls: []llm.ToolCall{{ID: "t1-w2", Name: "write_file", Input: map[string]any{"path": "temp.txt", "content": "b"}}}},
		scriptedStep{answer: "turn 1 done"},
		// Turn 2: edit notes.txt again from v2 to v3.
		scriptedStep{calls: []llm.ToolCall{{ID: "t2-e1", Name: "edit_file", Input: map[string]any{"path": "notes.txt", "old_string": "v2", "new_string": "v3"}}}},
		scriptedStep{answer: "turn 2 done"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)

	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "turn 1"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("turn 1 failed: %+v", r)
	}
	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "turn 2"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("turn 2 failed: %+v", r)
	}
	if engine.UndoCount() != 2 {
		t.Fatalf("UndoCount = %d, want 2", engine.UndoCount())
	}

	// First undo pops turn 2 -> v2.
	u1, err := engine.UndoLastTurn(context.Background())
	if err != nil || u1.Turn != 2 || u1.Remaining != 1 {
		t.Fatalf("undo turn 2 = (%+v, %v)", u1, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "v2\n" {
		t.Fatalf("after first undo notes.txt = %q, want v2\\n", got)
	}

	// Second undo pops turn 1 -> original v0 and removes temp.txt.
	u2, err := engine.UndoLastTurn(context.Background())
	if err != nil || u2.Turn != 1 || u2.Remaining != 0 {
		t.Fatalf("undo turn 1 = (%+v, %v)", u2, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "v0\n" {
		t.Fatalf("after second undo notes.txt = %q, want v0\\n", got)
	}
	if _, err := os.Lstat(filepath.Join(base, "temp.txt")); !os.IsNotExist(err) {
		t.Fatalf("temp.txt should have been removed: %v", err)
	}
}

func TestCheckpointTwoPhaseConflictAbortsWithoutPartialMutation(t *testing.T) {
	cases := []struct {
		name       string
		tamper     func(t *testing.T, base, target string)
		wantReason string
		cleanup    func(base, target string)
	}{
		{
			name: "external edit",
			tamper: func(t *testing.T, _, target string) {
				if err := os.WriteFile(target, []byte("externally edited"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantReason: "modified externally",
		},
		{
			name: "external delete",
			tamper: func(t *testing.T, _, target string) {
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
			},
			wantReason: "file removed externally",
		},
		{
			name: "symlink replacement",
			tamper: func(t *testing.T, _, target string) {
				outside := filepath.Join(t.TempDir(), "outside.txt")
				if err := os.WriteFile(outside, []byte("after-b"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, target); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			},
			wantReason: "replaced by symlink",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			fileA := filepath.Join(base, "a.txt")
			fileB := filepath.Join(base, "b.txt")
			if err := os.WriteFile(fileA, []byte("before-a"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(fileB, []byte("before-b"), 0o644); err != nil {
				t.Fatal(err)
			}

			model := scriptedModel(
				scriptedStep{calls: []llm.ToolCall{
					{ID: "w-a", Name: "write_file", Input: map[string]any{"path": "a.txt", "content": "after-a"}},
					{ID: "w-b", Name: "write_file", Input: map[string]any{"path": "b.txt", "content": "after-b"}},
				}},
				scriptedStep{answer: "done"},
			)
			engine, rec := newCheckpointEngine(t, base, permission.ModeWork, model)
			turnRes := engine.RunTurn(context.Background(), TurnRequest{Prompt: "edit a and b"}, nil, nil)
			if turnRes.Outcome != TurnOK {
				t.Fatalf("RunTurn failed: %+v", turnRes)
			}

			tc.tamper(t, base, fileB)

			undoRes, err := engine.UndoLastTurn(context.Background())
			if !errors.Is(err, ErrUndoConflict) {
				t.Fatalf("UndoLastTurn err = %v, want ErrUndoConflict", err)
			}
			if len(undoRes.Conflicts) != 1 || undoRes.Conflicts[0].Path != "b.txt" || undoRes.Conflicts[0].Reason != tc.wantReason {
				t.Fatalf("Conflicts = %+v, want b.txt (%s)", undoRes.Conflicts, tc.wantReason)
			}
			// 严格两阶段保证：a.txt 未被部分回滚，且检查点保留在栈顶。
			if gotA, _ := os.ReadFile(fileA); string(gotA) != "after-a" {
				t.Fatalf("partial mutation leaked into clean file a.txt: got %q, want after-a", gotA)
			}
			if engine.UndoCount() != 1 {
				t.Fatalf("checkpoint must remain on stack after conflict, UndoCount = %d", engine.UndoCount())
			}

			report := readSessionAudit(t, rec, turnRes.SessionID)
			if len(report.Undos) != 1 || report.Undos[0].Outcome != "conflict" || len(report.Undos[0].Conflicts) != 1 ||
				!strings.Contains(report.Undos[0].Conflicts[0], "b.txt") {
				t.Fatalf("conflict audit missing or malformed: %+v", report.Undos)
			}
		})
	}
}

func TestCheckpointOversizedFileRefusesRollbackHonestly(t *testing.T) {
	base := t.TempDir()
	small := filepath.Join(base, "small.txt")
	big := filepath.Join(base, "big.txt")
	if err := os.WriteFile(small, []byte("small-before"), 0o644); err != nil {
		t.Fatal(err)
	}
	oversized := bytes.Repeat([]byte("A"), maxCheckpointFileBytes+16)
	if err := os.WriteFile(big, oversized, 0o644); err != nil {
		t.Fatal(err)
	}

	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{
			{ID: "w-s", Name: "write_file", Input: map[string]any{"path": "small.txt", "content": "small-after"}},
			{ID: "w-b", Name: "write_file", Input: map[string]any{"path": "big.txt", "content": "shrunk"}},
		}},
		scriptedStep{answer: "done"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)
	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "write both"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", r)
	}

	undoRes, err := engine.UndoLastTurn(context.Background())
	if !errors.Is(err, ErrUndoConflict) {
		t.Fatalf("UndoLastTurn err = %v, want ErrUndoConflict", err)
	}
	if len(undoRes.Conflicts) != 1 || undoRes.Conflicts[0].Path != "big.txt" || !strings.Contains(undoRes.Conflicts[0].Reason, "size limit") {
		t.Fatalf("expected oversized conflict on big.txt, got %+v", undoRes.Conflicts)
	}
	if got, _ := os.ReadFile(small); string(got) != "small-after" {
		t.Fatalf("small.txt must remain untouched when sibling is oversized, got %q", got)
	}

	// 新建文件超过 2 MiB 时同样标记 Oversized 并诚实拒绝回滚。
	base2 := t.TempDir()
	bigContent := strings.Repeat("B", maxCheckpointFileBytes+32)
	model2 := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w-big-new", Name: "write_file", Input: map[string]any{"path": "new-big.txt", "content": bigContent}}}},
		scriptedStep{answer: "done"},
	)
	engine2, _ := newCheckpointEngine(t, base2, permission.ModeWork, model2)
	if r := engine2.RunTurn(context.Background(), TurnRequest{Prompt: "write huge new"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn(new huge) failed: %+v", r)
	}
	if undoRes2, err := engine2.UndoLastTurn(context.Background()); !errors.Is(err, ErrUndoConflict) || len(undoRes2.Conflicts) != 1 || undoRes2.Conflicts[0].Path != "new-big.txt" {
		t.Fatalf("expected oversized conflict on new-big.txt, got res=%+v err=%v", undoRes2, err)
	}
}

func TestCheckpointHadCommandsWarningAndDeniedCommandExcluded(t *testing.T) {
	base := t.TempDir()
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{
			{ID: "w1", Name: "write_file", Input: map[string]any{"path": "a.txt", "content": "hello"}},
			{ID: "cmd1", Name: "run_command", Input: map[string]any{"command": "echo hi"}},
		}},
		scriptedStep{answer: "ran command"},
	)
	engine, rec := newCheckpointEngine(t, base, permission.ModeYolo, model)
	turnRes := engine.RunTurn(context.Background(), TurnRequest{Prompt: "write and run"}, nil, nil)
	if turnRes.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", turnRes)
	}

	undoRes, err := engine.UndoLastTurn(context.Background())
	if err != nil {
		t.Fatalf("UndoLastTurn: %v", err)
	}
	if !undoRes.HadCommands {
		t.Fatalf("expected HadCommands=true, got %+v", undoRes)
	}
	report := readSessionAudit(t, rec, turnRes.SessionID)
	if len(report.Undos) != 1 || !report.Undos[0].HadCommands {
		t.Fatalf("audit did not record HadCommands=true: %+v", report.Undos)
	}

	// 交互拒绝的 run_command 不得误报 HadCommands；被拒绝的 write_file 不得伪造检查点。
	base2 := t.TempDir()
	model2 := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{
			{ID: "w-ok", Name: "write_file", Input: map[string]any{"path": "ok.txt", "content": "kept"}},
			{ID: "c-deny", Name: "run_command", Input: map[string]any{"command": "touch side-effect"}},
		}},
		scriptedStep{answer: "cmd denied"},
	)
	engine2, _ := newCheckpointEngine(t, base2, permission.ModeDefault, model2)
	denyPrompt := func(context.Context, permission.PromptRequest) (permission.AskResponse, error) {
		return permission.AskResponse{Decision: permission.OutcomeDeny}, nil
	}
	if r := engine2.RunTurn(context.Background(), TurnRequest{Prompt: "write ok + denied cmd"}, denyPrompt, nil); r.Outcome != TurnOK {
		t.Fatalf("interactive turn failed: %+v", r)
	}
	if u2, err := engine2.UndoLastTurn(context.Background()); err != nil || u2.HadCommands {
		t.Fatalf("denied run_command must not set HadCommands=true: res=%+v err=%v", u2, err)
	}

	base3 := t.TempDir()
	model3 := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{
			{ID: "w-plan-deny", Name: "write_file", Input: map[string]any{"path": "blocked.txt", "content": "nope"}},
		}},
		scriptedStep{answer: "plan denied"},
	)
	engine3, _ := newCheckpointEngine(t, base3, permission.ModePlan, model3)
	if r := engine3.RunTurn(context.Background(), TurnRequest{Prompt: "plan deny write"}, denyPrompt, nil); r.Outcome != TurnOK {
		t.Fatalf("plan turn failed: %+v", r)
	}
	if engine3.UndoCount() != 0 {
		t.Fatalf("denied write in plan mode must not push checkpoint, UndoCount = %d", engine3.UndoCount())
	}
}

func TestCheckpointResetAndResumeClearStack(t *testing.T) {
	base := t.TempDir()
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Input: map[string]any{"path": "a.txt", "content": "one"}}}},
		scriptedStep{answer: "done 1"},
		scriptedStep{calls: []llm.ToolCall{{ID: "w2", Name: "write_file", Input: map[string]any{"path": "b.txt", "content": "two"}}}},
		scriptedStep{answer: "done 2"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)

	first := engine.RunTurn(context.Background(), TurnRequest{Prompt: "turn 1"}, nil, nil)
	if first.Outcome != TurnOK || engine.UndoCount() != 1 {
		t.Fatalf("turn 1: %+v count=%d", first, engine.UndoCount())
	}
	engine.Reset()
	if engine.UndoCount() != 0 {
		t.Fatalf("Reset must clear checkpoint stack, got %d", engine.UndoCount())
	}
	if _, err := engine.UndoLastTurn(context.Background()); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("after Reset UndoLastTurn = %v, want ErrNothingToUndo", err)
	}

	second := engine.RunTurn(context.Background(), TurnRequest{Prompt: "turn 2"}, nil, nil)
	if second.Outcome != TurnOK || engine.UndoCount() != 1 {
		t.Fatalf("turn 2: %+v count=%d", second, engine.UndoCount())
	}
	if _, err := engine.Resume(first.SessionID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if engine.UndoCount() != 0 {
		t.Fatalf("Resume must clear checkpoint stack, got %d", engine.UndoCount())
	}
	if _, err := engine.UndoLastTurn(context.Background()); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("after Resume UndoLastTurn = %v, want ErrNothingToUndo", err)
	}
}

func TestCheckpointReadTrackerInvalidatedAfterUndo(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "app.go")
	if err := os.WriteFile(file, []byte("package app\nconst V = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var secondEditOut string
	model := scriptedModel(
		// Turn 1: read_file then edit_file.
		scriptedStep{calls: []llm.ToolCall{{ID: "r1", Name: "read_file", Input: map[string]any{"path": "app.go"}}}},
		scriptedStep{calls: []llm.ToolCall{{ID: "e1", Name: "edit_file", Input: map[string]any{"path": "app.go", "old_string": "V = 1", "new_string": "V = 2"}}}},
		scriptedStep{answer: "edited to 2"},
		// Turn 2 (after undo): try edit_file WITHOUT fresh read_file — must fail!
		scriptedStep{calls: []llm.ToolCall{{ID: "e2", Name: "edit_file", Input: map[string]any{"path": "app.go", "old_string": "V = 1", "new_string": "V = 3"}}}},
		scriptedStep{answer: "edit blocked"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)

	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "edit v1->v2"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("turn 1 failed: %+v", r)
	}
	if _, err := engine.UndoLastTurn(context.Background()); err != nil {
		t.Fatalf("UndoLastTurn: %v", err)
	}

	var editFailed bool
	r2 := engine.RunTurn(context.Background(), TurnRequest{Prompt: "edit without reread"}, nil, func(ev Event) {
		if ev.Kind == EventToolFinish && ev.Tool != nil && ev.Tool.CallID == "e2" {
			editFailed = ev.Tool.Status == sessions.ToolFailed
			secondEditOut = ev.Tool.Text
		}
	})
	if r2.Outcome != TurnOK || !editFailed || !strings.Contains(secondEditOut, "read_file") {
		t.Fatalf("edit after undo without fresh read must fail asking for read_file: outcome=%v failed=%v out=%q", r2.Outcome, editFailed, secondEditOut)
	}
	if got, _ := os.ReadFile(file); !strings.Contains(string(got), "V = 1") {
		t.Fatalf("file should remain V = 1 after blocked edit, got %q", got)
	}
}

func TestCheckpointInterruptedTurnAndTurnLimitEviction(t *testing.T) {
	base := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 中断发生在写文件之后：仍应保留该轮检查点，允许 /undo 恢复。
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Input: map[string]any{"path": "partial.txt", "content": "partial"}}}},
		scriptedStep{onCall: cancel, answer: "interrupted"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)
	res := engine.RunTurn(ctx, TurnRequest{Prompt: "write then cancel"}, nil, nil)
	if res.Outcome != TurnInterrupted {
		t.Fatalf("expected TurnInterrupted, got %+v", res)
	}
	if engine.UndoCount() != 1 {
		t.Fatalf("interrupted turn after write must still push checkpoint, got %d", engine.UndoCount())
	}
	if _, err := engine.UndoLastTurn(context.Background()); err != nil {
		t.Fatalf("UndoLastTurn after interrupted turn: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(base, "partial.txt")); !os.IsNotExist(err) {
		t.Fatalf("partial.txt should be removed after undo: %v", err)
	}

	// 超过 maxCheckpointTurns (20) 时淘汰最旧检查点。
	steps := make([]scriptedStep, 0, (maxCheckpointTurns+3)*2)
	for i := 1; i <= maxCheckpointTurns+3; i++ {
		steps = append(steps,
			scriptedStep{calls: []llm.ToolCall{{ID: fmt.Sprintf("w-%d", i), Name: "write_file", Input: map[string]any{"path": fmt.Sprintf("f%02d.txt", i), "content": fmt.Sprintf("turn-%d", i)}}}},
			scriptedStep{answer: "ok"},
		)
	}
	engine2, _ := newCheckpointEngine(t, t.TempDir(), permission.ModeWork, scriptedModel(steps...))
	for i := 0; i < maxCheckpointTurns+3; i++ {
		if r := engine2.RunTurn(context.Background(), TurnRequest{Prompt: fmt.Sprintf("t%d", i+1)}, nil, nil); r.Outcome != TurnOK {
			t.Fatalf("turn %d failed: %+v", i+1, r)
		}
	}
	if engine2.UndoCount() != maxCheckpointTurns {
		t.Fatalf("UndoCount = %d, want capped at %d", engine2.UndoCount(), maxCheckpointTurns)
	}
}

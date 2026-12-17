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
	"github.com/HeShen-1/minicode/internal/tools"
)

func TestCheckpointPlanModeBlockedAndPreservesStack(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "a.txt")
	if err := os.WriteFile(path, []byte("before"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Input: map[string]any{"path": "a.txt", "content": "after"}}}},
		scriptedStep{answer: "done"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)
	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "edit"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", r)
	}

	engine.SetMode(permission.ModePlan)
	if _, err := engine.UndoLastTurn(context.Background()); !errors.Is(err, ErrUndoReadOnlyMode) {
		t.Fatalf("UndoLastTurn in plan mode = %v, want ErrUndoReadOnlyMode", err)
	}
	if engine.UndoCount() != 1 {
		t.Fatalf("plan mode rejection must keep checkpoint on stack, got %d", engine.UndoCount())
	}
	if got, _ := os.ReadFile(path); string(got) != "after" {
		t.Fatalf("plan mode undo mutated file: %q", got)
	}

	// 切回 work 档后仍可正常回滚。
	engine.SetMode(permission.ModeWork)
	if _, err := engine.UndoLastTurn(context.Background()); err != nil {
		t.Fatalf("UndoLastTurn after switching back to work failed: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "before" {
		t.Fatalf("file not restored after leaving plan mode: %q", got)
	}
}

func TestCheckpointExternalChmodTriggersConflict(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits not applicable on Windows")
	}
	base := t.TempDir()
	aPath := filepath.Join(base, "a.txt")
	bPath := filepath.Join(base, "b.txt")
	if err := os.WriteFile(aPath, []byte("a0"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte("b0"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{
			{ID: "wa", Name: "write_file", Input: map[string]any{"path": "a.txt", "content": "a1"}},
			{ID: "wb", Name: "write_file", Input: map[string]any{"path": "b.txt", "content": "b1"}},
		}},
		scriptedStep{answer: "done"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)
	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "edit both"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", r)
	}

	if err := os.Chmod(bPath, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := engine.UndoLastTurn(context.Background())
	if !errors.Is(err, ErrUndoConflict) {
		t.Fatalf("UndoLastTurn after external chmod err = %v, want ErrUndoConflict", err)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0].Path != "b.txt" || res.Conflicts[0].Reason != conflictReasonPermChanged {
		t.Fatalf("unexpected conflicts: %+v", res.Conflicts)
	}
	if gotA, _ := os.ReadFile(aPath); string(gotA) != "a1" {
		t.Fatalf("a.txt must remain untouched on chmod conflict, got %q", gotA)
	}
}

func TestCheckpointIntermediateSymlinkAndWorkspaceRootSwapRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires POSIX")
	}
	base := t.TempDir()
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Input: map[string]any{"path": "sub/file.txt", "content": "hello"}}}},
		scriptedStep{answer: "created"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)
	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "create nested"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", r)
	}

	// 将中间目录 sub 替换为指向工作区内另一目录（内含完全同名同内容文件）的符号链接，
	// 逐段 Lstat 必须拦截，绝不穿越符号链接删除目标文件。
	decoyDir := filepath.Join(base, "decoy")
	if err := os.MkdirAll(decoyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	decoyFile := filepath.Join(decoyDir, "file.txt")
	if err := os.WriteFile(decoyFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(base, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("decoy", filepath.Join(base, "sub")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	res, err := engine.UndoLastTurn(context.Background())
	if !errors.Is(err, ErrUndoConflict) {
		t.Fatalf("UndoLastTurn through intermediate symlink err = %v, want ErrUndoConflict", err)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0].Reason != conflictReasonSymlinkParent {
		t.Fatalf("expected intermediate symlink conflict, got %+v", res.Conflicts)
	}
	if _, err := os.Stat(decoyFile); err != nil {
		t.Fatalf("decoy file behind symlink must NOT be deleted: %v", err)
	}

	// 验证根目录本身被调包也会触发 workspace root changed 冲突。
	parent := t.TempDir()
	ws := filepath.Join(parent, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	engine2, _ := newCheckpointEngine(t, ws, permission.ModeWork, scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Input: map[string]any{"path": "x.txt", "content": "1"}}}},
		scriptedStep{answer: "ok"},
	))
	if r := engine2.RunTurn(context.Background(), TurnRequest{Prompt: "create x"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", r)
	}
	if err := os.Rename(ws, filepath.Join(parent, "ws-old")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "x.txt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := engine2.UndoLastTurn(context.Background())
	if !errors.Is(err, ErrUndoConflict) || len(res2.Conflicts) != 1 || res2.Conflicts[0].Reason != conflictReasonWorkspaceChanged {
		t.Fatalf("expected workspace root changed conflict, got res=%+v err=%v", res2, err)
	}
}

func TestUnlinkRegularFileRefusesEmptyDirectory(t *testing.T) {
	base := t.TempDir()
	dirPath := filepath.Join(base, "swapped-empty-dir")
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := unlinkRegularFile(root, "swapped-empty-dir"); err == nil {
		t.Fatal("unlinkRegularFile must refuse to remove an empty directory")
	}
	if info, err := os.Stat(dirPath); err != nil || !info.IsDir() {
		t.Fatalf("empty directory was removed or damaged: info=%v err=%v", info, err)
	}
}

func TestCheckpointPartialPhase2FailureRetainsOnlyRemainingAndRetriesCleanly(t *testing.T) {
	base := t.TempDir()
	for name, body := range map[string]string{"a.txt": "a0", "b.txt": "b0", "c.txt": "c0"} {
		if err := os.WriteFile(filepath.Join(base, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{
			{ID: "ra", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
			{ID: "rb", Name: "read_file", Input: map[string]any{"path": "b.txt"}},
		}},
		scriptedStep{calls: []llm.ToolCall{
			{ID: "wa", Name: "write_file", Input: map[string]any{"path": "a.txt", "content": "a1"}},
			{ID: "wb", Name: "write_file", Input: map[string]any{"path": "b.txt", "content": "b1"}},
			{ID: "wc", Name: "write_file", Input: map[string]any{"path": "c.txt", "content": "c1"}},
		}},
		scriptedStep{answer: "done"},
	)
	engine, rec := newCheckpointEngine(t, base, permission.ModeWork, model)
	turnRes := engine.RunTurn(context.Background(), TurnRequest{Prompt: "write three"}, nil, nil)
	if turnRes.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", turnRes)
	}

	// 注入阶段二在 b.txt 失败（a.txt 已先恢复完成）。
	engine.undoApplyHook = func(rel string, _ *fileSnapshot) error {
		if rel == "b.txt" {
			return ErrUndoConflict
		}
		return nil
	}
	res1, err := engine.UndoLastTurn(context.Background())
	if !errors.Is(err, ErrUndoPartialFailure) {
		t.Fatalf("expected ErrUndoPartialFailure, got err=%v res=%+v", err, res1)
	}
	if !slices.Equal(res1.Restored, []string{"a.txt"}) {
		t.Fatalf("res1.Restored = %v, want [a.txt]", res1.Restored)
	}
	if len(res1.Conflicts) != 2 || res1.Conflicts[0].Path != "b.txt" || res1.Conflicts[1].Path != "c.txt" {
		t.Fatalf("res1.Conflicts = %+v, want b.txt and c.txt", res1.Conflicts)
	}
	if engine.UndoCount() != 1 {
		t.Fatalf("partial failure must retain remaining entries on stack, UndoCount = %d", engine.UndoCount())
	}
	// 已完成的 a.txt 必须从 ReadTracker 摘除。
	absA, _ := tools.ResolveIn(base, "a.txt")
	if engine.reads.Seen(absA) {
		t.Fatal("ReadTracker must forget already-restored a.txt after partial failure")
	}

	// 即使用户此时改动了已完成的 a.txt，再次 /undo 也只重试剩余的 b.txt 和 c.txt，绝不碰 a.txt！
	if err := os.WriteFile(filepath.Join(base, "a.txt"), []byte("user-kept-a"), 0o644); err != nil {
		t.Fatal(err)
	}
	engine.undoApplyHook = nil
	res2, err := engine.UndoLastTurn(context.Background())
	if err != nil {
		t.Fatalf("retry UndoLastTurn failed: %v", err)
	}
	if !slices.Equal(res2.Restored, []string{"b.txt", "c.txt"}) || res2.Remaining != 0 {
		t.Fatalf("retry should only restore remaining [b.txt c.txt], got %+v", res2)
	}
	if gotA, _ := os.ReadFile(filepath.Join(base, "a.txt")); string(gotA) != "user-kept-a" {
		t.Fatalf("retry touched already-completed a.txt: %q", gotA)
	}
	if gotB, _ := os.ReadFile(filepath.Join(base, "b.txt")); string(gotB) != "b0" {
		t.Fatalf("b.txt = %q, want b0", gotB)
	}
	if gotC, _ := os.ReadFile(filepath.Join(base, "c.txt")); string(gotC) != "c0" {
		t.Fatalf("c.txt = %q, want c0", gotC)
	}

	report := readSessionAudit(t, rec, turnRes.SessionID)
	if len(report.Undos) != 2 || report.Undos[0].Outcome != "failed" || !slices.Equal(report.Undos[0].Restored, []string{"a.txt"}) || report.Undos[1].Outcome != "ok" {
		t.Fatalf("unexpected undo audits after partial failure + retry: %+v", report.Undos)
	}
}

func TestCheckpointABANoOpZeroByteCapAndMemoryBudgetDistinct(t *testing.T) {
	// 1) A → B → A 同轮回到原态时自动消除空转检查点条目。
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "aba.txt"), []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Input: map[string]any{"path": "aba.txt", "content": "B"}}}},
		scriptedStep{calls: []llm.ToolCall{{ID: "w2", Name: "write_file", Input: map[string]any{"path": "aba.txt", "content": "A"}}}},
		scriptedStep{answer: "reverted myself"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)
	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "A->B->A"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", r)
	}
	if engine.UndoCount() != 0 {
		t.Fatalf("A->B->A no-op must drop checkpoint entry, UndoCount = %d", engine.UndoCount())
	}

	// 2) 零字节文件超过 maxCheckpointFilesPerTurn (256) 时停止增长并报告文件数上限，而非单文件大小上限。
	baseCap := t.TempDir()
	capRootInfo, err := os.Stat(baseCap)
	if err != nil {
		t.Fatal(err)
	}
	engineCap, _ := newCheckpointEngine(t, baseCap, permission.ModeWork, scriptedModel())
	tr := &turn{engine: engineCap, checkpoint: newTurnCheckpoint(1)}
	for i := 0; i < maxCheckpointFilesPerTurn+5; i++ {
		tr.recordWriteSnapshot(tools.WriteSnapshot{
			Base:      baseCap,
			RootInfo:  capRootInfo,
			RelPath:   fmt.Sprintf("empty-%03d.txt", i),
			Existed:   false,
			After:     nil,
			AfterMode: 0o644,
		})
	}
	if len(tr.checkpoint.files) != maxCheckpointFilesPerTurn {
		t.Fatalf("checkpoint files grew past cap: got %d, want %d", len(tr.checkpoint.files), maxCheckpointFilesPerTurn)
	}
	engineCap.pushCheckpoint(tr.checkpoint)
	if res, err := engineCap.UndoLastTurn(context.Background()); !errors.Is(err, ErrUndoConflict) || len(res.Conflicts) != 1 || res.Conflicts[0].Reason != conflictReasonFileCountLimit {
		t.Fatalf("expected file count limit conflict, got res=%+v err=%v", res, err)
	}

	// 3) 单轮总内存预算（32 MiB）溢出与单文件上限（2 MiB）区分上报。
	baseMem := t.TempDir()
	memRootInfo, err := os.Stat(baseMem)
	if err != nil {
		t.Fatal(err)
	}
	engineMem, _ := newCheckpointEngine(t, baseMem, permission.ModeWork, scriptedModel())
	trMem := &turn{engine: engineMem, checkpoint: newTurnCheckpoint(1)}
	chunk := bytes.Repeat([]byte("X"), maxCheckpointFileBytes) // 恰好 2 MiB，未超单文件上限
	for i := 0; i < 17; i++ {
		name := fmt.Sprintf("chunk-%02d.bin", i)
		if err := os.WriteFile(filepath.Join(baseMem, name), []byte("small-after"), 0o644); err != nil {
			t.Fatal(err)
		}
		trMem.recordWriteSnapshot(tools.WriteSnapshot{
			Base:      baseMem,
			RootInfo:  memRootInfo,
			RelPath:   name,
			Existed:   true,
			Mode:      0o644,
			Before:    chunk,
			After:     []byte("small-after"),
			AfterMode: 0o644,
		})
	}
	engineMem.pushCheckpoint(trMem.checkpoint)
	resMem, err := engineMem.UndoLastTurn(context.Background())
	if !errors.Is(err, ErrUndoConflict) || len(resMem.Conflicts) != 1 || resMem.Conflicts[0].Reason != conflictReasonMemoryBudget {
		t.Fatalf("expected memory budget conflict distinct from file size limit, got res=%+v err=%v", resMem, err)
	}
}

func TestResumeAfterUndoDoesNotResurrectReadTrackerGuard(t *testing.T) {
	base := t.TempDir()
	sessRoot := t.TempDir()
	file := filepath.Join(base, "service.go")
	if err := os.WriteFile(file, []byte("package s\nconst X = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec1 := sessions.New(sessRoot)
	defer rec1.Close()
	engine1 := New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork}, scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "r1", Name: "read_file", Input: map[string]any{"path": "service.go"}}}},
		scriptedStep{calls: []llm.ToolCall{{ID: "e1", Name: "edit_file", Input: map[string]any{"path": "service.go", "old_string": "X = 1", "new_string": "X = 2"}}}},
		scriptedStep{answer: "edited"},
	), rec1)

	turn1 := engine1.RunTurn(context.Background(), TurnRequest{Prompt: "edit X"}, nil, nil)
	if turn1.Outcome != TurnOK {
		t.Fatalf("turn1 failed: %+v", turn1)
	}
	if _, err := engine1.UndoLastTurn(context.Background()); err != nil {
		t.Fatalf("UndoLastTurn: %v", err)
	}
	rec1.Close()

	// 新引擎 Resume 同一会话后，直接 edit_file（未重新 read_file）必须被拒！
	var editFailed bool
	var editText string
	rec2 := sessions.New(sessRoot)
	defer rec2.Close()
	engine2 := New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork}, scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "e2", Name: "edit_file", Input: map[string]any{"path": "service.go", "old_string": "X = 1", "new_string": "X = 3"}}}},
		scriptedStep{answer: "blocked"},
	), rec2)
	if _, err := engine2.Resume(turn1.SessionID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if r := engine2.RunTurn(context.Background(), TurnRequest{Prompt: "edit without reread after resume"}, nil, func(ev Event) {
		if ev.Kind == EventToolFinish && ev.Tool != nil && ev.Tool.CallID == "e2" {
			editFailed = ev.Tool.Status == sessions.ToolFailed
			editText = ev.Tool.Text
		}
	}); r.Outcome != TurnOK {
		t.Fatalf("resumed turn failed: %+v", r)
	}
	if !editFailed || !strings.Contains(editText, "read_file") {
		t.Fatalf("Resume after undo resurrected stale read guard: failed=%v out=%q", editFailed, editText)
	}
}

func TestCheckpointRootIdentityFailClosedAndTurnMismatch(t *testing.T) {
	// 1) RootInfo 为 nil 时必须 fail-closed 拒绝回滚，不得跳过根目录校验。
	base := t.TempDir()
	path := filepath.Join(base, "f.txt")
	if err := os.WriteFile(path, []byte("after"), 0o644); err != nil {
		t.Fatal(err)
	}
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, scriptedModel())
	tr := &turn{engine: engine, checkpoint: newTurnCheckpoint(1)}
	tr.recordWriteSnapshot(tools.WriteSnapshot{
		Base:      base,
		RootInfo:  nil,
		RelPath:   "f.txt",
		Existed:   false,
		After:     []byte("after"),
		AfterMode: 0o644,
	})
	engine.pushCheckpoint(tr.checkpoint)
	if res, err := engine.UndoLastTurn(context.Background()); !errors.Is(err, ErrUndoConflict) || len(res.Conflicts) != 1 || res.Conflicts[0].Reason != conflictReasonWorkspaceChanged {
		t.Fatalf("missing RootInfo must fail closed: res=%+v err=%v", res, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("f.txt must remain untouched when RootInfo is missing: %v", err)
	}

	// 2) 同轮两次写入观察到不同根目录身份时，必须标记 rootMismatch 并拒绝回滚。
	otherDir := t.TempDir()
	infoA, err := os.Stat(base)
	if err != nil {
		t.Fatal(err)
	}
	infoB, err := os.Stat(otherDir)
	if err != nil {
		t.Fatal(err)
	}
	engine2, _ := newCheckpointEngine(t, base, permission.ModeWork, scriptedModel())
	tr2 := &turn{engine: engine2, checkpoint: newTurnCheckpoint(1)}
	tr2.recordWriteSnapshot(tools.WriteSnapshot{Base: base, RootInfo: infoA, RelPath: "f.txt", Existed: false, After: []byte("after"), AfterMode: 0o644})
	tr2.recordWriteSnapshot(tools.WriteSnapshot{Base: base, RootInfo: infoB, RelPath: "g.txt", Existed: false, After: []byte("g"), AfterMode: 0o644})
	engine2.pushCheckpoint(tr2.checkpoint)
	if res, err := engine2.UndoLastTurn(context.Background()); !errors.Is(err, ErrUndoConflict) || len(res.Conflicts) != 1 || res.Conflicts[0].Reason != conflictReasonWorkspaceChanged {
		t.Fatalf("mismatched RootInfo across writes must fail closed: res=%+v err=%v", res, err)
	}
}

func TestCheckpointWriteContinuityDetectsExternalInterferenceMidTurn(t *testing.T) {
	// 场景：同轮先新建 B -> 外部进程替换为 C -> 工具再写 C（或 D），连续性校验必须拒绝覆盖/删除 C！
	base := t.TempDir()
	file := filepath.Join(base, "race.txt")
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Input: map[string]any{"path": "race.txt", "content": "B"}}}},
		scriptedStep{
			onCall: func() {
				if err := os.WriteFile(file, []byte("C-external"), 0o644); err != nil {
					t.Errorf("external tamper failed: %v", err)
				}
			},
			calls: []llm.ToolCall{{ID: "w2", Name: "write_file", Input: map[string]any{"path": "race.txt", "content": "C-external"}}},
		},
		scriptedStep{answer: "done"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)
	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "create B then write C"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", r)
	}
	res, err := engine.UndoLastTurn(context.Background())
	if !errors.Is(err, ErrUndoConflict) || len(res.Conflicts) != 1 || res.Conflicts[0].Reason != conflictReasonModified {
		t.Fatalf("broken write continuity (create B -> external C -> write C) must conflict: res=%+v err=%v", res, err)
	}
	if got, _ := os.ReadFile(file); string(got) != "C-external" {
		t.Fatalf("external file C-external was deleted or overwritten: got %q", got)
	}

	// 正向对照：正常连续写 A->B 后再做一次空转 B->B，/undo 仍正常恢复 A。
	base2 := t.TempDir()
	file2 := filepath.Join(base2, "ok.txt")
	if err := os.WriteFile(file2, []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}
	model2 := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Input: map[string]any{"path": "ok.txt", "content": "B"}}}},
		scriptedStep{calls: []llm.ToolCall{{ID: "w2", Name: "write_file", Input: map[string]any{"path": "ok.txt", "content": "B"}}}},
		scriptedStep{answer: "done"},
	)
	engine2, _ := newCheckpointEngine(t, base2, permission.ModeWork, model2)
	if r := engine2.RunTurn(context.Background(), TurnRequest{Prompt: "A->B->B"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", r)
	}
	if _, err := engine2.UndoLastTurn(context.Background()); err != nil {
		t.Fatalf("UndoLastTurn after benign no-op B->B failed: %v", err)
	}
	if got, _ := os.ReadFile(file2); string(got) != "A" {
		t.Fatalf("ok.txt = %q, want A", got)
	}
}

func TestCheckpointSwappedTempFileIsNotDeleted(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "target.txt")
	if err := os.WriteFile(path, []byte("before"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Input: map[string]any{"path": "target.txt", "content": "after"}}}},
		scriptedStep{answer: "done"},
	)
	engine, _ := newCheckpointEngine(t, base, permission.ModeWork, model)
	if r := engine.RunTurn(context.Background(), TurnRequest{Prompt: "edit"}, nil, nil); r.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", r)
	}

	var swappedTmp string
	engine.undoTmpHook = func(dir *os.Root, tmp string) {
		swappedTmp = tmp
		// 先建新文件再 Rename 覆盖 tmp，保证得到不同的 inode 且模拟真实外部原子调包。
		_ = dir.WriteFile("external-src", []byte("external-swapped-file"), 0o644)
		_ = dir.Rename("external-src", tmp)
	}
	_, err := engine.UndoLastTurn(context.Background())
	if !errors.Is(err, ErrUndoConflict) {
		t.Fatalf("swapped tmp must return ErrUndoConflict, got %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "after" {
		t.Fatalf("target.txt must remain untouched when tmp is swapped, got %q", got)
	}
	if swappedTmp == "" {
		t.Fatal("undoTmpHook was not invoked")
	}
	if gotTmp, err := os.ReadFile(filepath.Join(base, swappedTmp)); err != nil || string(gotTmp) != "external-swapped-file" {
		t.Fatalf("swapped external file at %q must NOT be deleted by defer: data=%q err=%v", swappedTmp, gotTmp, err)
	}
}

func TestCheckpointRestoresZeroModeAndSanitizesFirstEntryIOError(t *testing.T) {
	if runtime.GOOS != "windows" {
		base := t.TempDir()
		target := filepath.Join(base, "locked.txt")
		if err := os.WriteFile(target, []byte("after"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(target, 0o600) })

		root, err := os.OpenRoot(base)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		expected, err := root.Lstat("locked.txt")
		if err != nil {
			t.Fatal(err)
		}
		entry := &fileSnapshot{
			rel:     "locked.txt",
			existed: true,
			mode:    0o000,
			before:  []byte("secret-zero-mode"),
		}
		if err := applySnapshotRestore(root, "locked.txt", entry, expected, nil); err != nil {
			t.Fatalf("applySnapshotRestore(0000): %v", err)
		}
		info, err := os.Stat(target)
		if err != nil || info.Mode().Perm() != 0o000 {
			t.Fatalf("restored mode = %o (%v), want 0000", info.Mode().Perm(), err)
		}
	}

	// 首条 I/O 报错时对路径与错误文本中的控制/换行符做净化，防止注入伪造日志行。
	base2 := t.TempDir()
	evilName := "evil\n\x1b[31m.txt"
	evilPath := filepath.Join(base2, evilName)
	if err := os.WriteFile(evilPath, []byte("after"), 0o644); err != nil {
		t.Skipf("filesystem rejects control-char filename: %v", err)
	}
	rootInfo, err := os.Stat(base2)
	if err != nil {
		t.Fatal(err)
	}
	engine, _ := newCheckpointEngine(t, base2, permission.ModeWork, scriptedModel())
	tr := &turn{engine: engine, checkpoint: newTurnCheckpoint(1)}
	tr.recordWriteSnapshot(tools.WriteSnapshot{
		Base:      base2,
		RootInfo:  rootInfo,
		RelPath:   evilName,
		Existed:   true,
		Mode:      0o644,
		Before:    []byte("before"),
		After:     []byte("after"),
		AfterMode: 0o644,
	})
	engine.pushCheckpoint(tr.checkpoint)
	engine.undoApplyHook = func(_ string, _ *fileSnapshot) error {
		return errors.New("disk\n\x1b[31merr")
	}
	_, err = engine.UndoLastTurn(context.Background())
	if err == nil {
		t.Fatal("expected first-entry I/O error")
	}
	if strings.ContainsAny(err.Error(), "\n\r\x1b") {
		t.Fatalf("first-entry I/O error leaked control/newline chars: %q", err.Error())
	}
}

func TestResumeSymlinkAliasAndDoubleResumeAfterDanglingCallDoNotResurrectReads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink alias test requires POSIX")
	}
	base := t.TempDir()
	sessRoot := t.TempDir()
	realDir := filepath.Join(base, "realdir")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(realDir, "mod.go")
	if err := os.WriteFile(realFile, []byte("package m\nconst K = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("realdir", filepath.Join(base, "dirlink")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	// Turn 1: 通过符号链接别名 dirlink/mod.go 读取并修改 realdir/mod.go，
	// 随后模拟崩溃/中断在会话末尾留下真实的悬空 tool_call（无匹配 tool_result），再执行 /undo 写入 audit_undo。
	rec1 := sessions.New(sessRoot)
	defer rec1.Close()
	engine1 := New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork}, scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "r1", Name: "read_file", Input: map[string]any{"path": "dirlink/mod.go"}}}},
		scriptedStep{calls: []llm.ToolCall{{ID: "e1", Name: "edit_file", Input: map[string]any{"path": "realdir/mod.go", "old_string": "K = 1", "new_string": "K = 2"}}}},
		scriptedStep{answer: "edited"},
	), rec1)
	turn1 := engine1.RunTurn(context.Background(), TurnRequest{Prompt: "read via link, edit real"}, nil, nil)
	if turn1.Outcome != TurnOK {
		t.Fatalf("expected TurnOK, got %+v", turn1)
	}
	// 追加真实的悬空 assistant tool_call（没有对应 tool_result），使首次 ResumeAdopted 必须裁剪并写入 restore。
	rec1.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockToolCall, ID: "dangling-call", Name: "read_file", Input: map[string]any{"path": "dirlink/mod.go"}},
	}})
	if _, err := engine1.UndoLastTurn(context.Background()); err != nil {
		t.Fatalf("UndoLastTurn: %v", err)
	}
	sessPath := rec1.Path()
	rec1.Close()

	beforeResume, err := os.ReadFile(sessPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(beforeResume), `"type":"restore"`) {
		t.Fatalf("session must not contain restore before first Resume")
	}

	// 第一次 Resume：裁剪真实悬空 tool_call 并落盘 restore 事件，同时首轮就不得复活旧读授权。
	rec2 := sessions.New(sessRoot)
	engine2 := New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork}, scriptedModel(), rec2)
	if _, err := engine2.Resume(turn1.SessionID); err != nil {
		t.Fatalf("first Resume: %v", err)
	}
	absReal, _ := tools.ResolveIn(base, "realdir/mod.go")
	if engine2.reads.Seen(absReal) {
		t.Fatal("first Resume after trimming dangling call resurrected read guard via symlink alias")
	}
	rec2.Close()

	afterFirstResume, err := os.ReadFile(sessPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterFirstResume), `"type":"restore"`) {
		t.Fatalf("first Resume did not trim dangling call and emit restore event:\n%s", afterFirstResume)
	}

	// 第二次 Resume（经过 restore 事件后）：仍不得复活回滚前的旧读授权！
	rec3 := sessions.New(sessRoot)
	defer rec3.Close()
	var editFailed bool
	var editText string
	engine3 := New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork}, scriptedModel(
		scriptedStep{calls: []llm.ToolCall{{ID: "e3", Name: "edit_file", Input: map[string]any{"path": "realdir/mod.go", "old_string": "K = 1", "new_string": "K = 9"}}}},
		scriptedStep{answer: "blocked"},
	), rec3)
	if _, err := engine3.Resume(turn1.SessionID); err != nil {
		t.Fatalf("second Resume: %v", err)
	}
	if engine3.reads.Seen(absReal) {
		t.Fatal("second Resume after restore resurrected pre-undo read guard")
	}
	if r := engine3.RunTurn(context.Background(), TurnRequest{Prompt: "edit after double resume"}, nil, func(ev Event) {
		if ev.Kind == EventToolFinish && ev.Tool != nil && ev.Tool.CallID == "e3" {
			editFailed = ev.Tool.Status == sessions.ToolFailed
			editText = ev.Tool.Text
		}
	}); r.Outcome != TurnOK {
		t.Fatalf("turn after double resume failed: %+v", r)
	}
	if !editFailed || !strings.Contains(editText, "read_file") {
		t.Fatalf("edit after double resume must require fresh read_file: failed=%v out=%q", editFailed, editText)
	}
}

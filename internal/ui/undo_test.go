package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestSlashUndoExecutionArgsBusyGuardAndConflictWrapping(t *testing.T) {
	calls := 0
	var nextOut string
	var nextErr error
	hooks := HostHooks{
		OnUndo: func(context.Context) (string, error) {
			calls++
			return nextOut, nextErr
		},
	}
	m := newInteractTestModel([]string{"a.txt"}, hooks, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	// 1) 多余参数响亮报错，不触发宿主钩子。
	badArgOut := pumpTestCmd(t, m, m.handleSlash("/undo extra"))
	if calls != 0 || !strings.Contains(badArgOut, "Usage: /undo") {
		t.Fatalf("/undo extra = (calls=%d out=%q), want Usage error", calls, badArgOut)
	}

	// 2) 回合运行中受忙时守卫拦截，不触发回滚。
	m.running = true
	busyOut := pumpTestCmd(t, m, m.handleSlash("/undo"))
	if calls != 0 || !strings.Contains(busyOut, m.msg.SlashBusyBlocked) {
		t.Fatalf("/undo while running = (calls=%d out=%q), want busy blocked", calls, busyOut)
	}
	m.running = false

	// 3) 正常执行成功并失效 @ 文件缓存。
	m.atPicker.loaded = true
	nextOut = "Undid turn 1 · 0 undoable turn(s) remaining\n  restored: a.txt"
	okOut := pumpTestCmd(t, m, m.handleSlash("/undo"))
	if calls != 1 || !strings.Contains(okOut, "Undid turn 1") || !strings.Contains(okOut, "a.txt") {
		t.Fatalf("/undo ok = (calls=%d out=%q)", calls, okOut)
	}
	if m.atPicker.loaded {
		t.Fatal("/undo success must invalidate @ file picker cache")
	}

	// 4) 冲突报错多行保留全部冲突路径（不被单行裁剪截断）。
	nextOut = ""
	nextErr = errors.New("Undo aborted (no files modified) — conflicts in turn 2:\n  first-long-path/module_alpha.go (modified externally)\n  second-long-path/module_beta.go (replaced by symlink)")
	conflictOut := pumpTestCmd(t, m, m.handleSlash("/undo"))
	for _, want := range []string{"no files modified", "module_alpha.go", "module_beta.go", "replaced by symlink"} {
		if !strings.Contains(conflictOut, want) {
			t.Fatalf("conflict output truncated or missing %q:\n%s", want, conflictOut)
		}
	}

	// 5) 斜杠菜单输入 /un 选中 /undo，按 Enter 立即触发。
	nextErr = nil
	nextOut = "Nothing to undo in this session."
	m.input.SetValue("/un")
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited(m.input.Value())
	pickerOut := pumpTestCmd(t, m, m.UpdateAndRunEnterForTest(t))
	if calls != 3 || !strings.Contains(pickerOut, "Nothing to undo") {
		t.Fatalf("slash picker /un Enter = (calls=%d out=%q)", calls, pickerOut)
	}

	// 6) 未注入 OnUndo 时给出明确宿主不可用警告。
	noHook := newInteractTestModel(nil, HostHooks{}, nil)
	noHookOut := pumpTestCmd(t, noHook, noHook.handleSlash("/undo"))
	if !strings.Contains(noHookOut, "/undo") {
		t.Fatalf("/undo without hook = %q", noHookOut)
	}
}

func TestSlashUndoLateEscDoesNotMaskResultAndPartialFailureRefreshesFiles(t *testing.T) {
	// 1) /undo 已经完成（含 run_command 副作用提醒）时即使 Esc 晚到，也必须如实展示结果而非吞成 TurnInterrupted。
	m := newInteractTestModel([]string{"a.txt"}, HostHooks{
		OnUndo: func(context.Context) (string, error) {
			return "Undid turn 1 · 0 undoable turn(s) remaining\n  restored: a.txt\n  Note: shell command side effects from run_command were not rolled back.", nil
		},
	}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.atPicker.loaded = true

	cmd := m.handleSlash("/undo")
	resMsg := cmd()
	m.cancelActiveHook() // 模拟结果到达前用户晚按了 Esc
	_, follow := m.Update(resMsg)
	out := pumpTestCmd(t, m, follow)
	if strings.Contains(out, m.msg.TurnInterrupted) || !strings.Contains(out, "Undid turn 1") || !strings.Contains(out, "run_command") {
		t.Fatalf("late Esc masked completed /undo result: %q", out)
	}
	if m.atPicker.loaded {
		t.Fatal("completed /undo with late Esc must still invalidate @ file cache")
	}

	// 2) /undo 部分失败（err != nil 且非取消）同样必须刷新 @ 文件缓存，且晚到 Esc 不得吞掉部分失败详情。
	m2 := newInteractTestModel([]string{"a.txt", "b.txt"}, HostHooks{
		OnUndo: func(context.Context) (string, error) {
			return "", errors.New("Undo partially failed in turn 2 (some files were already modified):\n  restored: a.txt\n  b.txt (modified externally)")
		},
	}, nil)
	m2.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m2.atPicker.loaded = true

	cmd2 := m2.handleSlash("/undo")
	resMsg2 := cmd2()
	m2.cancelActiveHook()
	_, follow2 := m2.Update(resMsg2)
	out2 := pumpTestCmd(t, m2, follow2)
	if strings.Contains(out2, m2.msg.TurnInterrupted) || !strings.Contains(out2, "partially failed") || !strings.Contains(out2, "restored: a.txt") {
		t.Fatalf("late Esc masked partial /undo failure: %q", out2)
	}
	if m2.atPicker.loaded {
		t.Fatal("partial /undo failure must invalidate @ file cache")
	}

	// 3) 真正取消（context.Canceled）时仍正常打印 TurnInterrupted。
	m3 := newInteractTestModel([]string{"a.txt"}, HostHooks{
		OnUndo: func(context.Context) (string, error) {
			return "", context.Canceled
		},
	}, nil)
	cmd3 := m3.handleSlash("/undo")
	resMsg3 := cmd3()
	m3.cancelActiveHook()
	_, follow3 := m3.Update(resMsg3)
	out3 := pumpTestCmd(t, m3, follow3)
	if !strings.Contains(out3, m3.msg.TurnInterrupted) {
		t.Fatalf("genuine canceled /undo should print TurnInterrupted, got %q", out3)
	}
}

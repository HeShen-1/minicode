package main

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

type undoHostModel struct {
	steps [][]llm.StreamEvent
	idx   int
}

func (m *undoHostModel) Generate(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (llm.Result, error) {
	return llm.Result{}, nil
}

func (m *undoHostModel) GenerateStream(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	var evs []llm.StreamEvent
	if m.idx < len(m.steps) {
		evs = m.steps[m.idx]
		m.idx++
	} else {
		evs = []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "ok"}, {Kind: llm.EventDone, StopReason: "stop"}}
	}
	return func(yield func(llm.StreamEvent) bool) {
		for _, ev := range evs {
			if !yield(ev) {
				return
			}
		}
	}, nil
}

func TestUIHostUndoEmptyConflictSuccessAndCommandsWarning(t *testing.T) {
	base := t.TempDir()
	aPath := filepath.Join(base, "a.txt")
	if err := os.WriteFile(aPath, []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}

	model := &undoHostModel{
		steps: [][]llm.StreamEvent{
			{
				{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "w1", Name: "write_file", Input: map[string]any{"path": "a.txt", "content": "v1"}}},
				{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "w2", Name: "write_file", Input: map[string]any{"path": "new.txt", "content": "fresh"}}},
				{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "c1", Name: "run_command", Input: map[string]any{"command": "echo side-effect"}}},
				{Kind: llm.EventDone, StopReason: "tool_calls"},
			},
			{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}},
		},
	}
	rec := sessions.New(t.TempDir())
	defer rec.Close()
	engine := runner.New(config.RuntimeConfig{Base: base, Mode: permission.ModeYolo}, model, rec)

	hostEN := uiHost{engine: engine, base: base, lang: i18n.LangEN}
	hostZH := uiHost{engine: engine, base: base, lang: i18n.LangZH}

	// 1) 空栈返回清晰的 EN/ZH 提示。
	if out, err := hostEN.undo(context.Background()); err != nil || !strings.Contains(out, "Nothing to undo") {
		t.Fatalf("empty EN undo = (%q, %v)", out, err)
	}
	if out, err := hostZH.undo(context.Background()); err != nil || !strings.Contains(out, "没有可回滚") {
		t.Fatalf("empty ZH undo = (%q, %v)", out, err)
	}

	// 2) 执行一轮写文件 + 命令后，先外部篡改触发冲突。
	if res := engine.RunTurn(context.Background(), runner.TurnRequest{Prompt: "edit"}, nil, nil); res.Outcome != runner.TurnOK {
		t.Fatalf("RunTurn failed: %+v", res)
	}
	if err := os.WriteFile(aPath, []byte("external"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := hostEN.undo(context.Background()); err == nil || !strings.Contains(err.Error(), "no files modified") || !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("conflict EN undo err = %v", err)
	}
	if _, err := hostZH.undo(context.Background()); err == nil || !strings.Contains(err.Error(), "未修改任何文件") || !strings.Contains(err.Error(), "a.txt") || !strings.Contains(err.Error(), "外部修改") {
		t.Fatalf("conflict ZH undo err = %v", err)
	}

	// 3) 恢复 a.txt 为回滚前预期状态后，/undo 成功并报告恢复/删除路径、剩余轮数及 run_command 副作用提醒。
	if err := os.WriteFile(aPath, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := hostEN.undo(context.Background())
	if err != nil {
		t.Fatalf("undo EN failed: %v", err)
	}
	for _, want := range []string{"Undid turn 1", "0 undoable turn(s) remaining", "a.txt", "new.txt", "run_command"} {
		if !strings.Contains(out, want) {
			t.Fatalf("undo summary missing %q:\n%s", want, out)
		}
	}
	if got, _ := os.ReadFile(aPath); string(got) != "orig" {
		t.Fatalf("a.txt not restored: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(base, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("new.txt not removed: %v", err)
	}

	// 4) plan 只读模式下拒绝 /undo 并返回清晰双语提示。
	engine.SetMode(permission.ModePlan)
	if _, err := hostEN.undo(context.Background()); err == nil || !strings.Contains(err.Error(), "plan") {
		t.Fatalf("plan mode EN undo err = %v", err)
	}
	if _, err := hostZH.undo(context.Background()); err == nil || !strings.Contains(err.Error(), "plan") || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("plan mode ZH undo err = %v", err)
	}

	// 5) 阶段二部分失败格式化必须如实列出已完成项、失败项与 run_command 提醒，净化路径且绝不声称「未修改任何文件」。
	partialRes := runner.UndoResult{
		Turn:        3,
		Restored:    []string{"done\x1b[31m.txt"},
		Removed:     []string{"gone.txt"},
		Conflicts:   []runner.UndoConflict{{Path: "fail.txt", Reason: "modified externally"}, {Path: "rest.txt", Reason: "not applied after earlier failure"}},
		HadCommands: true,
	}
	partialEN := formatUndoPartialFailure(partialRes, i18n.LangEN)
	if strings.Contains(partialEN, "no files modified") || strings.Contains(partialEN, "\x1b") {
		t.Fatalf("partial EN must not claim no files modified or leak ANSI:\n%q", partialEN)
	}
	for _, want := range []string{"partially failed", "done.txt", "gone.txt", "fail.txt", "rest.txt", "run_command"} {
		if !strings.Contains(partialEN, want) {
			t.Fatalf("partial EN missing %q:\n%s", want, partialEN)
		}
	}
	partialZH := formatUndoPartialFailure(partialRes, i18n.LangZH)
	if strings.Contains(partialZH, "未修改任何文件") {
		t.Fatalf("partial ZH must not falsely claim 未修改任何文件:\n%s", partialZH)
	}
	for _, want := range []string{"中途失败", "done.txt", "gone.txt", "fail.txt", "run_command"} {
		if !strings.Contains(partialZH, want) {
			t.Fatalf("partial ZH missing %q:\n%s", want, partialZH)
		}
	}
}

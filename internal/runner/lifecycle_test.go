package runner

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
)

func TestRunnerRetainsReadsAndEmitsSemanticDiffs(t *testing.T) {
	base, root := t.TempDir(), t.TempDir()
	path := filepath.Join(base, "sample.txt")
	if err := os.WriteFile(path, []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	action := func(name string, args map[string]any) runnerModel {
		return runnerModel{stream: func(_ context.Context, msgs []llm.Message) []llm.StreamEvent {
			if msgs[len(msgs)-1].Blocks[0].Type == llm.BlockToolResult {
				return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "Done"}, {Kind: llm.EventDone}}
			}
			return []llm.StreamEvent{
				{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: name, Name: name, Input: args}},
				{Kind: llm.EventDone, StopReason: "tool_use"},
			}
		}}
	}
	cfg := config.RuntimeConfig{Base: base, Mode: permission.ModeDefault, Selection: config.Selection{Model: "first"}}
	rec := sessions.New(root)
	defer rec.Close()
	engine := New(cfg, action("read_file", map[string]any{"path": "sample.txt"}), rec)

	checkTool := func(e *Engine, name, start, deleted, added string, want sessions.ToolTerminalStatus) {
		t.Helper()
		var events []Event
		res := e.RunTurn(t.Context(), TurnRequest{Prompt: "run " + name}, nil, func(event Event) {
			if event.Tool != nil {
				events = append(events, event)
			}
			// 事件回调内可以读取宿主状态。
			_ = e.SessionID()
			_ = e.Mode()
		})
		if res.Err != nil || len(events) != 2 || events[0].Tool.Text != start || events[1].Tool.Status != want {
			t.Fatalf("unexpected %s result: %+v, %+v", name, res, events)
		}
		finish := events[1].Tool
		if want == sessions.ToolFailed && finish.Text == "" {
			t.Fatalf("expected an error preview for %s", name)
		}
		if added == "" {
			return
		}
		if finish.Diff == nil || finish.Diff.Path != "sample.txt" ||
			finish.Diff.Stats.Added != 1 || finish.Diff.Stats.Removed != 1 {
			t.Fatalf("expected semantic diff, got %+v", finish)
		}
		var changed []string
		for _, line := range finish.Diff.Lines {
			if line.Kind == '-' || line.Kind == '+' {
				changed = append(changed, string(line.Kind)+line.Text)
			}
		}
		if !reflect.DeepEqual(changed, []string{"-" + deleted, "+" + added}) {
			t.Fatalf("unexpected diff order or content: %v", changed)
		}
	}

	checkTool(engine, "read_file", "sample.txt", "", "", sessions.ToolOK)
	cfg.Selection.Model = "next"
	edit := action("edit_file", map[string]any{"path": "sample.txt", "old_string": "before", "new_string": "after"})
	engine.SetModel(cfg, edit)
	if engine.ModelName() != "next" {
		t.Fatalf("active model was not updated: %s", engine.ModelName())
	}
	checkTool(engine, "edit_file", "sample.txt", "before", "after", sessions.ToolOK)

	engine.SetModel(cfg, action("read_file", map[string]any{"path": "sample.txt"}))
	checkTool(engine, "read_file", "sample.txt", "", "", sessions.ToolOK)
	rec.Close()
	fromDisk := sessions.New(root)
	defer fromDisk.Close()
	engine = New(cfg, action("edit_file", map[string]any{"path": "sample.txt", "old_string": "after", "new_string": "resumed"}), fromDisk)
	if n, err := engine.Resume("latest"); err != nil || n != 12 {
		t.Fatalf("resume count = %d, err = %v", n, err)
	}
	checkTool(engine, "edit_file", "sample.txt", "after", "resumed", sessions.ToolOK)
	engine.Reset()
	engine.SetModel(cfg, action("edit_file", map[string]any{"path": "sample.txt", "old_string": "resumed", "new_string": "unexpected"}))
	checkTool(engine, "edit_file", "sample.txt", "", "", sessions.ToolFailed)
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "resumed\n" {
		t.Fatalf("edit after reset changed the file: %q, %v", got, err)
	}
}

func TestRunnerCompactUsesPairSafeHistoryAndRecordsAudit(t *testing.T) {
	base, root := t.TempDir(), t.TempDir()
	rec := sessions.New(root)
	defer rec.Close()
	e := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault}, runnerModel{
		summary: "short summary",
		stream: func(_ context.Context, msgs []llm.Message) []llm.StreamEvent {
			answer := strings.Repeat("answer ", 100)
			if msgs[len(msgs)-1].Blocks[0].Text == "most recent question" {
				answer = "most recent answer"
			}
			return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: answer}, {Kind: llm.EventDone}}
		},
	}, rec)
	for i := range 4 {
		req := TurnRequest{Prompt: strings.Repeat("older question ", 100)}
		if i == 3 {
			req.Prompt = "most recent question"
		}
		if result := e.RunTurn(t.Context(), req, nil, nil); result.Outcome != TurnOK {
			t.Fatalf("setup turn: %+v", result)
		}
	}
	audit, err := e.Compact(t.Context())
	if err != nil || audit == nil || audit.TriggerReason != "manual" || audit.Replaced == nil ||
		audit.TokensAfter >= audit.TokensBefore || audit.UserTurn != 4 || audit.SummaryStatus != "ok" {
		t.Fatalf("manual compaction: %+v, %v", audit, err)
	}
	path := rec.Path()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	report, err := sessions.ReadAudit(f, e.SessionID(), 4)
	if err != nil || len(report.Compactions) != 1 || !reflect.DeepEqual(*audit, report.Compactions[0]) {
		t.Fatalf("compaction audit missing on disk: %+v, %v", report.Compactions, err)
	}
	if e.Usage().Input != 24 {
		t.Fatalf("summary usage missing: %+v", e.Usage())
	}
	rec.Close()
	reopened := sessions.New(root)
	defer reopened.Close()
	resumed := New(config.RuntimeConfig{Base: base}, nil, reopened)
	if _, err := resumed.Resume(e.SessionID()); err != nil || resumed.Usage() != e.Usage() {
		t.Fatalf("resumed usage = %+v, live usage = %+v, error = %v", resumed.Usage(), e.Usage(), err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	msgs, err := sessions.Replay(f)
	if err != nil || history.ValidateToolPairs(msgs) != nil || !strings.Contains(msgs[0].Blocks[0].Text, "short summary") ||
		msgs[len(msgs)-1].Blocks[0].Text != "most recent answer" {
		var texts []string
		for _, msg := range msgs {
			texts = append(texts, msg.Role+":"+msg.Blocks[0].Text[:min(50, len(msg.Blocks[0].Text))])
		}
		t.Fatalf("unexpected replay after manual compaction: %v, %v", texts, err)
	}
}

func TestRunnerModeSwitchPreservesCommandCeiling(t *testing.T) {
	cfg := config.RuntimeConfig{Base: t.TempDir(), Mode: permission.ModePlan, CommandCeiling: permission.ModeDefault}
	model := runnerModel{stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
		return []llm.StreamEvent{
			{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "ceiling", Name: "run_command", Input: map[string]any{"command": "touch unwanted"}}},
			{Kind: llm.EventDone, StopReason: "tool_use"},
		}
	}}
	e := New(cfg, model, sessions.New(""))
	// 初始化命令门后再切档，两个门仍分别执行自己的政策。
	res := e.RunTurn(t.Context(), TurnRequest{Prompt: "plan command"}, nil, nil)
	if res.Outcome != TurnPermissionDenied {
		t.Fatalf("plan mode did not deny the write: %+v", res)
	}
	e.SetMode(permission.ModeYolo)
	res = e.RunTurn(t.Context(), TurnRequest{Prompt: "retry under the command ceiling"}, nil, nil)
	if e.Mode() != permission.ModeYolo || res.Outcome != TurnPermissionDenied {
		t.Fatalf("changing mode bypassed the ceiling: mode=%s result=%+v", e.Mode(), res)
	}
	if _, err := os.Stat(filepath.Join(cfg.Base, "unwanted")); !os.IsNotExist(err) {
		t.Fatalf("denied command changed the worktree: %v", err)
	}
}

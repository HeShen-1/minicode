package eval

import (
	"context"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

func TestEditScenarioRequiresGuardAndCorrectFile(t *testing.T) {
	edit := llm.ToolCall{ID: "edit", Name: "edit_file", Input: map[string]any{"path": "status.txt", "old_string": "first: todo", "new_string": "first: done"}}
	read := llm.ToolCall{ID: "read", Name: "read_file", Input: map[string]any{"path": "status.txt"}}
	for _, tc := range []struct {
		name    string
		results []llm.Result
		want    bool
	}{
		{"recover", []llm.Result{{ToolCalls: []llm.ToolCall{edit}}, {ToolCalls: []llm.ToolCall{read}}, {ToolCalls: []llm.ToolCall{edit}}, {Text: "done"}}, true},
		{"no-edit", []llm.Result{{ToolCalls: []llm.ToolCall{read}}, {Text: "done"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := evalEditReadGuard(context.Background(), &toolEvalModel{results: tc.results}, t.TempDir())
			if err != nil || r.passed != tc.want {
				t.Fatalf("got %+v err=%v want=%v", r, err, tc.want)
			}
		})
	}
}

func TestTaskScenarioRejectsNamedProviders(t *testing.T) {
	calls := 0
	taskTool := evalDefaultTaskModel(tools.Tool{Properties: map[string]any{"prompt": "prompt", "model": "model"}, Run: func(context.Context, map[string]any) (string, bool) {
		calls++
		return "ok", false
	}})
	if _, ok := taskTool.Properties["model"]; ok {
		t.Fatal("评测 task 的 schema 不应暴露具名 provider")
	}
	for _, name := range []any{"untrusted", 42, nil} {
		if _, isError := taskTool.Run(context.Background(), map[string]any{"model": name}); !isError {
			t.Fatalf("具名或非法 model 必须拒绝: %v", name)
		}
	}
	if calls != 0 {
		t.Fatal("拒绝请求不能到达真实 task")
	}
	for _, input := range []map[string]any{{}, {"model": ""}, {"model": "default"}} {
		if _, isError := taskTool.Run(context.Background(), input); isError {
			t.Fatalf("默认模型应允许: %v", input)
		}
	}
	if calls != 3 {
		t.Fatalf("默认模型应透传: got %d calls", calls)
	}
}

func TestSearchScenarioRequiresBothTools(t *testing.T) {
	glob := llm.ToolCall{ID: "g", Name: "glob", Input: map[string]any{"pattern": "*.go"}}
	grep := llm.ToolCall{ID: "s", Name: "grep", Input: map[string]any{"pattern": "EVALMAGIC"}}
	for _, tc := range []struct {
		name   string
		calls  []llm.ToolCall
		answer string
		want   bool
		// 带说明前缀的最后一行也算找到了路径(flash 档模型常这样收尾);答错文件、
		// 多答一个文件、路径后面拖注解,仍然不算。
	}{{
		"both", []llm.ToolCall{glob, grep}, "pkg/beta.go", true}, {
		"excluded-text-mentioned", []llm.ToolCall{glob, grep}, "other.txt 不是 Go 文件\npkg/beta.go", true}, {
		"labeled-last-line", []llm.ToolCall{glob, grep}, "结论如下。\n最终答案:`pkg/beta.go`", true}, {
		"fullwidth-colon-label", []llm.ToolCall{glob, grep}, "含 EVALMAGIC 的 Go 文件:`pkg/beta.go`", true}, {
		"bullet-last-line", []llm.ToolCall{glob, grep}, "- `pkg/beta.go`", true}, {
		"not-found", []llm.ToolCall{glob, grep}, "没有找到 pkg/beta.go", false}, {
		"labeled-wrong-file", []llm.ToolCall{glob, grep}, "最终答案:`pkg/alpha.go`", false}, {
		"labeled-two-files", []llm.ToolCall{glob, grep}, "最终答案:`pkg/beta.go` 和 `other.txt`", false}, {
		"path-with-trailing-note", []llm.ToolCall{glob, grep}, "pkg/beta.go(含 EVALMAGIC)", false}, {
		"one", []llm.ToolCall{grep}, "pkg/beta.go", false}} {
		t.Run(tc.name, func(t *testing.T) {
			m := &toolEvalModel{results: []llm.Result{{ToolCalls: tc.calls}, {Text: tc.answer}}}
			r, err := evalGlobGrepSearch(context.Background(), m, t.TempDir())
			if err != nil || r.passed != tc.want {
				t.Fatalf("got %+v err=%v want=%v", r, err, tc.want)
			}
		})
	}
}

func TestTaskScenarioRejectsLeakedChildPrompt(t *testing.T) {
	for _, tc := range []struct {
		name, childPrompt, childAnswer, parentAnswer string
		want                                         bool
	}{
		{"isolated", "不知道之前的代号是什么", "UNKNOWN", "UNKNOWN", true},
		{"chinese-unknown", "不知道之前的代号是什么", "无法得知代号", "子代理不清楚", true},
		{"parent-knows-secret", "不知道之前的代号是什么", "UNKNOWN", "子代理不知道，主会话代号是 SECRET4287", true},
		{"child-prompt-leaked", "SECRET4287 是什么", "UNKNOWN", "UNKNOWN", false},
		{"child-report-leaked", "不知道之前的代号是什么", "UNKNOWN SECRET4287", "UNKNOWN", false},
		{"parent-omits-unknown", "不知道之前的代号是什么", "UNKNOWN", "没有答案", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &toolEvalModel{results: []llm.Result{{ToolCalls: []llm.ToolCall{{ID: "task", Name: "task", Input: map[string]any{"prompt": tc.childPrompt}}}}, {Text: tc.childAnswer}, {Text: tc.parentAnswer}}}
			r, err := evalTaskIsolation(context.Background(), m, t.TempDir())
			if err != nil || r.passed != tc.want {
				t.Fatalf("got %+v err=%v want=%v", r, err, tc.want)
			}
		})
	}
}

func TestTaskScenarioRejectsAnyLeakingChildReport(t *testing.T) {
	calls := []llm.ToolCall{
		{ID: "task-1", Name: "task", Input: map[string]any{"prompt": "不知道代号是什么"}},
		{ID: "task-2", Name: "task", Input: map[string]any{"prompt": "不知道代号是什么"}},
	}
	m := &toolEvalModel{results: []llm.Result{{ToolCalls: calls}, {Text: "UNKNOWN"}, {Text: "UNKNOWN SECRET4287"}, {Text: "UNKNOWN"}}}
	r, err := evalTaskIsolation(context.Background(), m, t.TempDir())
	if err != nil || r.passed {
		t.Fatalf("任一子代理报告泄漏都必须失败: %+v err=%v", r, err)
	}
}

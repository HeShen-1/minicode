package eval

import (
	"context"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

type toolEvalModel struct {
	results []llm.Result
	i       int
}

func (m *toolEvalModel) Generate(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (llm.Result, error) {
	if m.i >= len(m.results) {
		return llm.Result{Text: "done"}, nil
	}
	r := m.results[m.i]
	m.i++
	return r, nil
}
func (m *toolEvalModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	panic("非流式评测")
}

// 在最后一次模型调用时破坏事件流,验证之后的错误仍保留已经产生的用量。
type brokenEventModel struct {
	toolEvalModel
	after    int
	breakIt  func() error
	breakErr error
}

func (m *brokenEventModel) Generate(ctx context.Context, system string, infos []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (llm.Result, error) {
	result, err := m.toolEvalModel.Generate(ctx, system, infos, msgs, opts)
	if m.i == m.after {
		m.breakErr = m.breakIt()
	}
	return result, err
}

func breakEvalEvents(dir string, corrupt bool) error {
	root := filepath.Join(dir, "sessions")
	if !corrupt {
		return os.RemoveAll(root)
	}
	files, err := filepath.Glob(filepath.Join(root, "*", "*.jsonl"))
	if err != nil {
		return err
	}
	if len(files) != 1 {
		return fmt.Errorf("期望一份会话文件,找到 %d 份", len(files))
	}
	f, err := os.OpenFile(files[0], os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString("not-json\n")
	return err
}

func TestToolScenariosKeepUsageWhenEventsFail(t *testing.T) {
	usage := llm.Usage{Input: 7, Output: 3}
	for _, corrupt := range []bool{false, true} {
		for _, kind := range []string{"mcp", "todo"} {
			t.Run(fmt.Sprintf("%s/corrupt=%t", kind, corrupt), func(t *testing.T) {
				dir := t.TempDir()
				model := &brokenEventModel{breakIt: func() error { return breakEvalEvents(dir, corrupt) }}
				var result scenarioResult
				var err error
				if kind == "mcp" {
					model.after = 4
					model.results = []llm.Result{
						{ToolCalls: []llm.ToolCall{{ID: "1", Name: "mcp_local_echo", Input: map[string]any{"text": "denied-token"}}}, Usage: usage},
						{Text: "denied", Usage: usage},
						{ToolCalls: []llm.ToolCall{{ID: "2", Name: "mcp_local_echo", Input: map[string]any{"text": "approved-token"}}}, Usage: usage},
						{Text: "done", Usage: usage},
					}
					result, err = evalMCPPermission(context.Background(), model, dir)
				} else {
					model.after = 1
					model.results = []llm.Result{{Text: "done", Usage: usage}}
					result, err = evalTodoEvent(context.Background(), model, dir)
				}
				if model.breakErr != nil {
					t.Fatalf("准备失败场景: %v", model.breakErr)
				}
				if err == nil || result.passed || result.tokensIn != model.after*usage.Input || result.tokensOut != model.after*usage.Output {
					t.Fatalf("事件错误应保留模型用量: result=%+v err=%v", result, err)
				}
			})
		}
	}
}

func TestMCPScenarioChecksActualGateAndAudit(t *testing.T) {
	call := func(id, text string) llm.Result {
		return llm.Result{ToolCalls: []llm.ToolCall{{ID: id, Name: "mcp_local_echo", Input: map[string]any{"text": text}}}}
	}
	for _, tc := range []struct {
		name         string
		approvedText string
		want         bool
	}{
		{"approved-only", "approved-token", true},
		{"wrong-call", "other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &toolEvalModel{results: []llm.Result{call("1", "denied-token"), {Text: "denied"}, call("2", tc.approvedText), {Text: "done"}}}
			result, err := evalMCPPermission(context.Background(), model, t.TempDir())
			if err != nil || result.passed != tc.want {
				t.Fatalf("got %+v err=%v, want pass=%v", result, err, tc.want)
			}
		})
	}
}

func TestTodoScenarioRequiresPersistedDoneAndFiles(t *testing.T) {
	items := func(status string) []any {
		return []any{map[string]any{"content": "one", "status": status}, map[string]any{"content": "two", "status": status}, map[string]any{"content": "three", "status": status}}
	}
	todo := func(id, status string) llm.ToolCall {
		return llm.ToolCall{ID: id, Name: "todo", Input: map[string]any{"items": items(status)}}
	}
	write := func(name string) llm.ToolCall {
		return llm.ToolCall{ID: name, Name: "write_file", Input: map[string]any{"path": name + ".txt", "content": name}}
	}
	for _, tc := range []struct {
		status string
		want   bool
	}{{"done", true}, {"pending", false}} {
		t.Run(tc.status, func(t *testing.T) {
			model := &toolEvalModel{results: []llm.Result{{ToolCalls: []llm.ToolCall{todo("start", "pending")}}, {ToolCalls: []llm.ToolCall{write("one"), write("two"), write("three"), todo("end", tc.status)}}, {Text: "done"}}}
			result, err := evalTodoEvent(context.Background(), model, t.TempDir())
			if err != nil || result.passed != tc.want {
				t.Fatalf("got %+v err=%v, want pass=%v", result, err, tc.want)
			}
		})
	}
}

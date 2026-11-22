package eval

import (
	"context"
	"iter"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

type backgroundEvalModel struct {
	command string
	step    int
}

func (m *backgroundEvalModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	m.step++
	if m.step == 1 {
		return llm.Result{ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "run_command", Input: map[string]any{"command": m.command}}}, Usage: llm.Usage{Input: 7, Output: 3}}, nil
	}
	return llm.Result{Text: "CONTINUE_OK", Usage: llm.Usage{Input: 11, Output: 2}}, nil
}

func (m *backgroundEvalModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	panic("评测使用非流式模型调用")
}

func TestBackgroundScenarioCompletesBothPaths(t *testing.T) {
	model := &backgroundEvalModel{command: "sleep 1; printf BG_DONE > background_done.txt"}
	result, err := backgroundEval(context.Background(), model, t.TempDir())
	if err != nil || !result.passed || result.tokensIn != 18 || result.tokensOut != 5 || model.step != 2 {
		t.Fatalf("后台及后续回答应都完成: result=%+v err=%v model calls=%d", result, err, model.step)
	}
}

func TestBackgroundScenarioRejectsOtherCommands(t *testing.T) {
	model := &backgroundEvalModel{command: "printf unexpected > unexpected.txt"}
	result, err := backgroundEval(context.Background(), model, t.TempDir())
	if err != nil || result.passed {
		t.Fatalf("未获批准的命令不能使评测通过: result=%+v err=%v", result, err)
	}
}

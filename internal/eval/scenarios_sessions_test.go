package eval

import (
	"context"
	"iter"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

type sessionEvalModel struct {
	answer string
	seen   []llm.Message
}

func (m *sessionEvalModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, messages []llm.Message, _ map[string]any) (llm.Result, error) {
	m.seen = append([]llm.Message(nil), messages...)
	return llm.Result{Text: m.answer, Usage: llm.Usage{Input: 7, Output: 3}}, nil
}

func (m *sessionEvalModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	panic("评测使用非流式模型调用")
}

func TestSessionScenariosUseRestoredHistory(t *testing.T) {
	for _, tc := range []struct {
		index                   int
		answer, visible, absent string
	}{
		{0, "AMBER731 / UNKNOWN", "AMBER731", "VIOLET942"},
		{1, "COPPER248", "COPPER248", ""},
		{2, "MAPLE174", "MAPLE174", "QUARTZ869"},
	} {
		sc := sessionScenarios()[tc.index]
		t.Run(sc.name, func(t *testing.T) {
			model := &sessionEvalModel{answer: tc.answer}
			result, err := sc.run(context.Background(), model, t.TempDir())
			if err != nil || !result.passed || result.tokensIn != 7 || result.tokensOut != 3 {
				t.Fatalf("want pass and token usage, got %+v, err=%v", result, err)
			}
			var text strings.Builder
			for _, msg := range model.seen {
				for _, block := range msg.Blocks {
					text.WriteString(block.Text)
				}
			}
			if !strings.Contains(text.String(), tc.visible) || (tc.absent != "" && strings.Contains(text.String(), tc.absent)) {
				t.Fatalf("wrong model history: %q", text.String())
			}
		})
	}
}

func TestSessionScenariosRejectWrongAnswer(t *testing.T) {
	for _, sc := range sessionScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			result, err := sc.run(context.Background(), &sessionEvalModel{answer: "WRONG"}, t.TempDir())
			if err != nil || result.passed {
				t.Fatalf("错误答案不应通过: %+v, err=%v", result, err)
			}
		})
	}
}

package agent

import (
	"context"
	"fmt"
	"io"
	"reflect"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/llm"
	"github.com/HeShen-1/mini-agent/internal/tools"
)

// scriptModel 按剧本回放 Result,不打 API。
type scriptModel struct{ results []llm.Result }

func (m *scriptModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message) (llm.Result, error) {
	r := m.results[0]
	m.results = m.results[1:]
	return r, nil
}

// fakeSink 记录事件序列:断言 agent 在 loop 中发射事件的顺序与载荷。
type fakeSink struct{ events []string }

func (s *fakeSink) TurnStart(turn int) {
	s.events = append(s.events, fmt.Sprintf("turn_start:%d", turn))
}
func (s *fakeSink) Message(m llm.Message) { s.events = append(s.events, "message:"+m.Role) }
func (s *fakeSink) TurnEnd(turn int, u llm.Usage) {
	s.events = append(s.events, fmt.Sprintf("turn_end:%d:%d+%d", turn, u.Input, u.Output))
}

// 一个带工具调用的完整 turn:turn_start → assistant(tool_call) → user(tool_result) → turn_end(usage)。
func TestRunEmitsTurnEvents(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name:        "echo",
		Description: "回声",
		Run: func(context.Context, map[string]any) (string, bool) {
			return "echo-out", false
		},
	})
	sink := &fakeSink{}
	ag := &Agent{
		Model: &scriptModel{results: []llm.Result{
			{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "echo", Input: map[string]any{"x": 1}}}, Usage: llm.Usage{Input: 10, Output: 5}},
			{Text: "done", Usage: llm.Usage{Input: 20, Output: 7}},
		}},
		System: "sys",
		Tools:  reg,
		Out:    io.Discard,
		Events: sink,
	}
	msgs := []llm.Message{}
	res := ag.Run(context.Background(), &msgs)

	want := []string{
		"turn_start:1",
		"message:assistant", // tool_call 进历史
		"message:user",      // tool_result 回填
		"turn_end:1:10+5",
		"turn_start:2",
		"message:assistant", // 最终文本
		"turn_end:2:20+7",
	}
	if !reflect.DeepEqual(sink.events, want) {
		t.Fatalf("event sequence mismatch:\n got %v\nwant %v", sink.events, want)
	}
	if res.Answer != "done" {
		t.Fatalf("Run result must be unaffected by sink: %q", res.Answer)
	}
	// sink 的 Message 事件与进历史的消息同源:tool_result 文本一致
	if msgs[1].Blocks[0].Text != "echo-out" {
		t.Fatalf("tool_result text wrong: %q", msgs[1].Blocks[0].Text)
	}
}

// Events 为 nil(评测路径)必须保持原行为:不发射、不 panic。
func TestRunWithNilSink(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "ok", false },
	})
	ag := &Agent{
		Model: &scriptModel{results: []llm.Result{{Text: "答"}}},
		Tools: reg,
		Out:   io.Discard,
	}
	msgs := []llm.Message{}
	if res := ag.Run(context.Background(), &msgs); res.Answer != "答" {
		t.Fatalf("nil sink must not change Run: %q", res.Answer)
	}
}

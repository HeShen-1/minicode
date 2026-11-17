package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/llm"
	"github.com/HeShen-1/mini-agent/internal/tools"
)

// recSink 记录流式增量:断言 RunStream 推给渲染口的内容。
type recSink struct{ deltas []string }

func (k *recSink) TextDelta(s string) {
	k.deltas = append(k.deltas, s)
}
func (k *recSink) ThinkingDelta(string) {}

// 打字机 seam:RunStream 把 TextDelta 即时推给 sink,同时把事件流折算成与
// Generate 同形状的 Result 交回 loop——RunResult/历史/事件流都与非流式一致。
func TestRunStreamTextToSink(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "ok", false },
	})
	model := &streamModel{events: [][]llm.StreamEvent{{
		{Kind: llm.EventTextDelta, Text: "我来看"},
		{Kind: llm.EventTextDelta, Text: "一下"},
		{Kind: llm.EventUsage, Usage: llm.Usage{Input: 10, Output: 5}},
		{Kind: llm.EventDone, StopReason: "end_turn"},
	}}}
	sink := &recSink{}
	ag := &Agent{Model: model, Tools: reg, Out: io.Discard}
	msgs := []llm.Message{}
	res := ag.RunStream(context.Background(), &msgs, sink)

	if !reflect.DeepEqual(sink.deltas, []string{"我来看", "一下"}) {
		t.Fatalf("sink 必须按到达顺序收到全部增量, got %v", sink.deltas)
	}
	if res.Answer != "我来看一下" {
		t.Fatalf("Result 折算必须与非流式同形状: %q", res.Answer)
	}
	if res.TokensIn != 10 || res.TokensOut != 5 {
		t.Fatalf("usage 折算错误: %+v", res)
	}
	if len(msgs) != 1 || msgs[0].Blocks[0].Text != "我来看一下" {
		t.Fatalf("assistant 消息进历史: %+v", msgs)
	}
}

// 流式回合与非流式回合的等价性:同一剧本(文本 + 工具调用 → 回填 → 终答),
// RunStream 的历史、事件序列、RunResult 必须与 Run 逐项一致——只有 sink 增量不同。
func TestRunStreamEquivalentToRun(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "echo-out", false },
	})
	newAgent := func(m llm.LanguageModel) *Agent {
		return &Agent{Model: m, System: "sys", Tools: reg, Out: io.Discard}
	}
	streamScript := [][]llm.StreamEvent{{
		{Kind: llm.EventTextDelta, Text: "我看一下"},
		{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "c1", Name: "echo", Input: map[string]any{"x": 1}}},
		{Kind: llm.EventUsage, Usage: llm.Usage{Input: 10, Output: 5}},
		{Kind: llm.EventDone, StopReason: "tool_use"},
	}, {
		{Kind: llm.EventTextDelta, Text: "done"},
		{Kind: llm.EventUsage, Usage: llm.Usage{Input: 20, Output: 7}},
		{Kind: llm.EventDone, StopReason: "end_turn"},
	}}
	streamRes := (&streamModel{events: streamScript})

	// 非流式对照
	ag := newAgent(&scriptModel{results: []llm.Result{
		{Text: "我看一下", ToolCalls: []llm.ToolCall{{ID: "c1", Name: "echo", Input: map[string]any{"x": 1}}}, Usage: llm.Usage{Input: 10, Output: 5}},
		{Text: "done", Usage: llm.Usage{Input: 20, Output: 7}},
	}})
	sinkA := &fakeSink{}
	msgsA := []llm.Message{}
	runRes := ag.Run(context.Background(), &msgsA)

	// 流式对照
	agS := newAgent(streamRes)
	sinkB := &fakeSink{}
	msgsB := []llm.Message{}
	streamOut := &recSink{}
	runSRes := agS.RunStream(context.Background(), &msgsB, streamOut)

	// Streamed 是两条路径的既定差异(流式终轮正文经 sink 流出),其余字段必须一致
	runRes.Streamed = false
	runSRes.Streamed = false
	if runSRes != runRes {
		t.Fatalf("RunResult 必须与非流式一致:\n stream %+v\n nonstream %+v", runSRes, runRes)
	}
	if !reflect.DeepEqual(msgsA, msgsB) {
		t.Fatalf("历史必须与非流式一致:\n stream %+v\n nonstream %+v", msgsB, msgsA)
	}
	if !reflect.DeepEqual(sinkA.events, sinkB.events) {
		t.Fatalf("事件序列必须与非流式一致:\n stream %v\n nonstream %v", sinkB.events, sinkA.events)
	}
	if !reflect.DeepEqual(streamOut.deltas, []string{"我看一下", "done"}) {
		t.Fatalf("两轮文本增量都要流出: %v", streamOut.deltas)
	}
}

// 流中途失败(EventError)走与非流式 Generate 错误同一条路径:
// 普通失败 → Answer 变失败文案;context.Canceled → Interrupted(历史保留)。
func TestRunStreamMidStreamError(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "ok", false },
	})
	ag := &Agent{Model: &streamModel{events: [][]llm.StreamEvent{{
		{Kind: llm.EventTextDelta, Text: "写到一半"},
		{Kind: llm.EventError, Err: errors.New("读流失败: 连接断了")},
	}}}, Tools: reg, Out: io.Discard}
	sink := &recSink{}
	msgs := []llm.Message{}
	res := ag.RunStream(context.Background(), &msgs, sink)

	if res.Answer != "(模型调用失败: 读流失败: 连接断了)" {
		t.Fatalf("流中途失败必须映射为失败文案, got %q", res.Answer)
	}
	if res.Interrupted {
		t.Fatal("普通失败不是中断")
	}
}

// Ctrl-C 语义在流式下不变:错误链里的 context.Canceled → Interrupted。
func TestRunStreamCancelMapsToInterrupted(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "ok", false },
	})
	ag := &Agent{Model: &streamModel{events: [][]llm.StreamEvent{{
		{Kind: llm.EventError, Err: fmt.Errorf("openai-compat: 读流失败: %w", context.Canceled)},
	}}}, Tools: reg, Out: io.Discard}
	msgs := []llm.Message{}
	res := ag.RunStream(context.Background(), &msgs, &recSink{})

	if !res.Interrupted {
		t.Fatalf("context.Canceled 必须判为中断, got %+v", res)
	}
	if res.Answer != "(本轮已中断)" {
		t.Fatalf("中断文案: %q", res.Answer)
	}
}

// 流没有 Done 就结束(后端断流,无错误)→ 显式失败,不当成功混进历史。
func TestRunStreamMissingDoneFails(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "ok", false },
	})
	ag := &Agent{Model: &streamModel{events: [][]llm.StreamEvent{{
		{Kind: llm.EventTextDelta, Text: "半截"},
	}}}, Tools: reg, Out: io.Discard}
	msgs := []llm.Message{}
	res := ag.RunStream(context.Background(), &msgs, &recSink{})

	if res.Answer != "(模型调用失败: 流式响应在 Done 事件前结束)" {
		t.Fatalf("无 Done 必须显式失败, got %q", res.Answer)
	}
	if len(msgs) != 0 {
		t.Fatalf("失败回合不得污染历史, got %+v", msgs)
	}
}

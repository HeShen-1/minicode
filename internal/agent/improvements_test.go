package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// 并发只读工具调度:同轮 3 个 ConcurrencySafe 工具必须真正并行跑(用 barrier 证明,
// 串行会直接卡死),同时回填的 tool_result 与进度行严格保持模型原始调用顺序。
func TestParallelReadOnlyToolsRunConcurrentlyAndPreserveOrder(t *testing.T) {
	var inFlight atomic.Int32
	allArrived := make(chan struct{})
	var once sync.Once

	reg := tools.NewRegistry(tools.Tool{
		Name:            "fast_read",
		ConcurrencySafe: true,
		Run: func(_ context.Context, input map[string]any) (string, bool) {
			if inFlight.Add(1) == 3 {
				once.Do(func() { close(allArrived) })
			}
			select {
			case <-allArrived:
			case <-time.After(2 * time.Second):
				return "timeout: tools did not run concurrently", true
			}
			return "val:" + fmt.Sprint(input["id"]), false
		},
	})

	m := &loopTestModel{}
	m.add(
		llm.Result{
			ToolCalls: []llm.ToolCall{
				{ID: "c1", Name: "fast_read", Input: map[string]any{"id": 1}},
				{ID: "c2", Name: "fast_read", Input: map[string]any{"id": 2}},
				{ID: "c3", Name: "fast_read", Input: map[string]any{"id": 3}},
			},
			Usage: llm.Usage{Input: 10, Output: 5},
		},
		nil,
	)
	r, ev := textTurn("done")
	m.add(r, ev)

	var out bytes.Buffer
	ag := &Agent{Model: m, System: "sys", Tools: reg, Out: &out, ParallelTools: true}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "go"}}}}
	res := ag.Run(context.Background(), &msgs)
	if res.Failed || res.Answer != "done" {
		t.Fatalf("unexpected result: %+v", res)
	}
	// 验证 tool_result 严格按 c1, c2, c3 顺序回填且未超时
	um := msgs[2]
	if um.Role != "user" || len(um.Blocks) != 3 {
		t.Fatalf("expected 3 tool results in user message, got %+v", um)
	}
	for i, want := range []string{"val:1", "val:2", "val:3"} {
		if um.Blocks[i].ID != fmt.Sprintf("c%d", i+1) || um.Blocks[i].Text != want {
			t.Fatalf("block %d mismatch: got %+v, want %q", i, um.Blocks[i], want)
		}
	}
	// 进度行按原顺序落到 Out
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var toolLines []string
	for _, ln := range lines {
		if strings.Contains(ln, "[tool]") {
			toolLines = append(toolLines, ln)
		}
	}
	if len(toolLines) != 3 || !strings.Contains(toolLines[0], "val:1") || !strings.Contains(toolLines[2], "val:3") {
		t.Fatalf("progress lines out of order: %v", toolLines)
	}
}

// 混合批次 [read1, read2, write1, read3]:写工具必须等前面并发段完全结束才执行,
// 且写工具与后续读工具不重叠。
func TestMixedParallelAndSerialToolBarrier(t *testing.T) {
	var mu sync.Mutex
	var events []string
	record := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}

	reg := tools.NewRegistry(
		tools.Tool{
			Name:            "r",
			ConcurrencySafe: true,
			Run: func(_ context.Context, input map[string]any) (string, bool) {
				id := fmt.Sprint(input["id"])
				time.Sleep(15 * time.Millisecond)
				record("r:" + id)
				return "ok", false
			},
		},
		tools.Tool{
			Name:            "w",
			ConcurrencySafe: false,
			Run: func(_ context.Context, _ map[string]any) (string, bool) {
				record("w:start")
				time.Sleep(15 * time.Millisecond)
				record("w:end")
				return "written", false
			},
		},
	)

	m := &loopTestModel{}
	m.add(llm.Result{ToolCalls: []llm.ToolCall{
		{ID: "1", Name: "r", Input: map[string]any{"id": 1}},
		{ID: "2", Name: "r", Input: map[string]any{"id": 2}},
		{ID: "3", Name: "w", Input: map[string]any{}},
		{ID: "4", Name: "r", Input: map[string]any{"id": 3}},
	}}, nil)
	r, ev := textTurn("ok")
	m.add(r, ev)

	ag := &Agent{Model: m, System: "sys", Tools: reg, Out: io.Discard, ParallelTools: true}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "go"}}}}
	ag.Run(context.Background(), &msgs)

	// 前两个必须是 r:1 / r:2(顺序不定),接着严格是 w:start → w:end → r:3
	if len(events) != 5 || events[2] != "w:start" || events[3] != "w:end" || events[4] != "r:3" {
		t.Fatalf("serial barrier broken: events=%v", events)
	}
}

// 输出截断自动续写:StopReason=max_tokens/length 时自动续写并拼接完整答复;
// 超过上限仍截断时安全收口并标记 Truncated=true。
func TestAutoContinuationOnMaxTokens(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			m := &loopTestModel{}
			m.add(
				llm.Result{Text: "前半段-", StopReason: "max_tokens", Usage: llm.Usage{Input: 10, Output: 20}},
				[]llm.StreamEvent{
					{Kind: llm.EventTextDelta, Text: "前半段-"},
					{Kind: llm.EventUsage, Usage: llm.Usage{Input: 10, Output: 20}},
					{Kind: llm.EventDone, StopReason: "max_tokens"},
				},
			)
			m.add(
				llm.Result{Text: "后半段", StopReason: "end_turn", Usage: llm.Usage{Input: 30, Output: 10}},
				[]llm.StreamEvent{
					{Kind: llm.EventTextDelta, Text: "后半段"},
					{Kind: llm.EventUsage, Usage: llm.Usage{Input: 30, Output: 10}},
					{Kind: llm.EventDone, StopReason: "end_turn"},
				},
			)
			ag := &Agent{Model: m, System: "sys", Tools: tools.NewRegistry(), Out: io.Discard}
			msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "长文"}}}}
			var res RunResult
			if stream {
				res = ag.RunStream(context.Background(), &msgs, &recSink{})
			} else {
				res = ag.Run(context.Background(), &msgs)
			}
			if res.Truncated || res.Turns != 2 || res.Answer != "前半段-后半段" {
				t.Fatalf("continuation mismatch: %+v", res)
			}
		})
	}

	// 达到最大续写次数后仍截断 → 标记 Truncated=true
	m := &loopTestModel{}
	for i := 0; i < maxOutputContinuations+1; i++ {
		m.add(llm.Result{Text: fmt.Sprintf("p%d;", i), StopReason: "length"}, nil)
	}
	ag := &Agent{Model: m, System: "sys", Tools: tools.NewRegistry(), Out: io.Discard}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "无限长"}}}}
	res := ag.Run(context.Background(), &msgs)
	if !res.Truncated || res.Turns != maxOutputContinuations+1 || res.Answer != "p0;p1;p2;" {
		t.Fatalf("expected truncated stop after cap, got %+v", res)
	}
}

// ThinkingBlock 在非流式与流式路径都应保留进 assistant 历史消息(排在 text/tool_call 之前)。
func TestThinkingBlockPreservedInHistory(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			m := &loopTestModel{}
			m.add(
				llm.Result{
					Thinking:  []llm.ThinkingBlock{{Text: "先查文件", Signature: "sig-1"}},
					ToolCalls: []llm.ToolCall{{ID: "c1", Name: "echo", Input: map[string]any{"x": 1}}},
				},
				[]llm.StreamEvent{
					{Kind: llm.EventThinkingDelta, Text: "先查文件"},
					{Kind: llm.EventThinking, Thinking: llm.ThinkingBlock{Text: "先查文件", Signature: "sig-1"}},
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "c1", Name: "echo", Input: map[string]any{"x": 1}}},
					{Kind: llm.EventDone, StopReason: "tool_use"},
				},
			)
			r, ev := textTurn("好了")
			m.add(r, ev)

			runs := 0
			ag := &Agent{Model: m, System: "sys", Tools: echoRegistry(&runs), Out: io.Discard}
			msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "hi"}}}}
			if stream {
				ag.RunStream(context.Background(), &msgs, &recSink{})
			} else {
				ag.Run(context.Background(), &msgs)
			}
			am := msgs[1]
			if len(am.Blocks) < 2 || am.Blocks[0].Type != llm.BlockThinking || am.Blocks[0].Signature != "sig-1" {
				t.Fatalf("thinking block must come first in assistant msg, got %+v", am.Blocks)
			}
		})
	}
}

// overflowRecoverModel 第 1 次返回 400 超窗错误,压缩后第 2 次返回成功。
type overflowRecoverModel struct {
	calls int
}

func (m *overflowRecoverModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		return llm.Result{}, llm.NewStatusError(400, []byte(`{"error":{"code":"context_length_exceeded"}}`), "HTTP 400: context_length_exceeded", nil)
	}
	return llm.Result{Text: "自救成功", Usage: llm.Usage{Input: 10, Output: 5}}, nil
}

func (m *overflowRecoverModel) GenerateStream(ctx context.Context, s string, t []llm.ToolInfo, msgs []llm.Message, o map[string]any) (iter.Seq[llm.StreamEvent], error) {
	res, err := m.Generate(ctx, s, t, msgs, o)
	if err != nil {
		return nil, err
	}
	return func(yield func(llm.StreamEvent) bool) {
		yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: res.Text})
		yield(llm.StreamEvent{Kind: llm.EventUsage, Usage: res.Usage})
		yield(llm.StreamEvent{Kind: llm.EventDone, StopReason: "end_turn"})
	}, nil
}

type fakeBudgetCompactor struct {
	forceCalls int
}

func (c *fakeBudgetCompactor) CompactAtTurnStart(_ context.Context, _ llm.LanguageModel, _ *[]llm.Message, _ io.Writer) bool {
	return false
}

func (c *fakeBudgetCompactor) CompactAtTurnStartWithUsage(_ context.Context, _ llm.LanguageModel, msgs *[]llm.Message, _ io.Writer, _ int, force bool) bool {
	if !force {
		return false
	}
	c.forceCalls++
	*msgs = []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "已瘦身"}}}}
	return true
}

func TestContextOverflowAutoCompactsAndRetries(t *testing.T) {
	m := &overflowRecoverModel{}
	comp := &fakeBudgetCompactor{}
	ag := &Agent{Model: m, System: "sys", Tools: tools.NewRegistry(), Out: io.Discard, TurnCompactor: comp}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "很长的问题"}}}}
	res := ag.Run(context.Background(), &msgs)
	if res.Failed || !res.Compacted || res.Answer != "自救成功" || comp.forceCalls != 1 || m.calls != 2 {
		t.Fatalf("overflow recovery failed: res=%+v forceCalls=%d modelCalls=%d", res, comp.forceCalls, m.calls)
	}
}

// 软反思提醒:连续 3 次同签名时在硬停前注入一次反思提示,不破坏 user/assistant 交替;
// 模型收到后改换思路即可正常完成。
func TestLoopDetectorSoftNudgeBeforeHardStop(t *testing.T) {
	m := &loopTestModel{}
	for i := 0; i < 3; i++ {
		m.add(toolTurn(fmt.Sprintf("c%d", i), "echo", map[string]any{"k": "same"}))
	}
	r, ev := textTurn("换思路完成了")
	m.add(r, ev)

	runs := 0
	ag := &Agent{Model: m, System: "sys", Tools: echoRegistry(&runs), Out: io.Discard, LoopDetection: true}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "go"}}}}
	res := ag.Run(context.Background(), &msgs)
	if res.LoopDetected || res.Answer != "换思路完成了" {
		t.Fatalf("should nudge and recover, got %+v", res)
	}
	// 第 3 轮的 user 消息(index=6)末尾应附带软反思提示
	thirdUser := msgs[6]
	if thirdUser.Role != "user" || len(thirdUser.Blocks) != 2 || !strings.Contains(thirdUser.Blocks[1].Text, "更换思路") {
		t.Fatalf("expected soft nudge appended to 3rd tool_result user message, got %+v", thirdUser)
	}
}

// 轮边界纠偏(Steering):工具完成后从 SteeringSource 取出纠偏指令并拼入当前 user 消息末尾。
type fakeSteer struct {
	mu    sync.Mutex
	items []string
}

func (s *fakeSteer) DrainSteering() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.items
	s.items = nil
	return out
}

func TestMidLoopSteeringInjectedAtTurnBoundary(t *testing.T) {
	steer := &fakeSteer{items: []string{"别改 a.go，去改 b.go"}}
	m := &loopTestModel{}
	m.add(toolTurn("c1", "echo", map[string]any{"x": 1}))
	r, ev := textTurn("已按新方向改完 b.go")
	m.add(r, ev)

	runs := 0
	ag := &Agent{Model: m, System: "sys", Tools: echoRegistry(&runs), Out: io.Discard, Steering: steer}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "原任务"}}}}
	res := ag.Run(context.Background(), &msgs)
	if res.Failed || res.Answer != "已按新方向改完 b.go" {
		t.Fatalf("unexpected res: %+v", res)
	}
	// 工具结果的 user 消息(index=2)里应包含 tool_result + steering 文本块(遵守 role 交替)
	um := msgs[2]
	if um.Role != "user" || len(um.Blocks) != 2 || !strings.Contains(um.Blocks[1].Text, "别改 a.go，去改 b.go") {
		t.Fatalf("steering must be appended to tool_result user msg, got %+v", um)
	}
}

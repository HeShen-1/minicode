package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"slices"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// loopTestModel 按剧本回放 Result / 事件流,两条路同一剧本——检测行为在
// 流式与非流式上必须一致。
type loopTestModel struct {
	results []llm.Result
	events  [][]llm.StreamEvent
}

func (m *loopTestModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	r := m.results[0]
	m.results = m.results[1:]
	return r, nil
}

func (m *loopTestModel) GenerateStream(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	evs := m.events[0]
	m.events = m.events[1:]
	return func(yield func(llm.StreamEvent) bool) {
		for _, ev := range evs {
			if !yield(ev) {
				return
			}
		}
	}, nil
}

// add 追加一轮到两份剧本。
func (m *loopTestModel) add(r llm.Result, ev []llm.StreamEvent) {
	m.results = append(m.results, r)
	m.events = append(m.events, ev)
}

// toolTurn 一次工具调用轮:Result 与等价的流事件。
func toolTurn(id, name string, input map[string]any) (llm.Result, []llm.StreamEvent) {
	c := llm.ToolCall{ID: id, Name: name, Input: input}
	return llm.Result{ToolCalls: []llm.ToolCall{c}},
		[]llm.StreamEvent{{Kind: llm.EventToolCall, Call: c}, {Kind: llm.EventDone}}
}

// textTurn 一次纯文字轮。
func textTurn(text string) (llm.Result, []llm.StreamEvent) {
	return llm.Result{Text: text},
		[]llm.StreamEvent{{Kind: llm.EventTextDelta, Text: text}, {Kind: llm.EventDone}}
}

// echoRegistry 每次都返回同一个输出的工具:签名 = 名 + 入参 + 输出 全同。
func echoRegistry(runs *int) *tools.Registry {
	return tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run: func(context.Context, map[string]any) (string, bool) {
			*runs++
			return "ok", false
		},
	})
}

// runLoop 按 stream 选路跑一次,返回结果与最终历史。
func runLoop(t *testing.T, stream bool, ag *Agent) (RunResult, []llm.Message) {
	t.Helper()
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "问"}}}}
	if stream {
		return ag.RunStream(context.Background(), &msgs, &recSink{}), msgs
	}
	return ag.Run(context.Background(), &msgs), msgs
}

// 同一调用重复到阈值:在阈值那一轮停止,LoopDetected 置位,Answer 为兜底文案,
// 不算失败也不是中断;历史以完整 tool_result 收口。
func TestLoopDetectionStopsRepeatedCall(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			m := &loopTestModel{}
			for i := 0; i < LoopThreshold+3; i++ {
				m.add(toolTurn(fmt.Sprintf("c%d", i), "echo", map[string]any{"x": 1}))
			}
			runs := 0
			ag := &Agent{Model: m, System: "sys", Tools: echoRegistry(&runs), Out: io.Discard, LoopDetection: true}
			res, msgs := runLoop(t, stream, ag)
			if !res.LoopDetected || res.Failed || res.Interrupted || res.TurnLimit {
				t.Fatalf("flags: %+v", res)
			}
			if res.Answer != loopDetectedAnswer {
				t.Fatalf("answer: got %q, want %q", res.Answer, loopDetectedAnswer)
			}
			if res.Turns != LoopThreshold || runs != LoopThreshold {
				t.Fatalf("must stop exactly at the threshold turn: turns=%d runs=%d", res.Turns, runs)
			}
			if n := len(msgs); n != 1+2*LoopThreshold {
				t.Fatalf("history length: got %d, want %d", n, 1+2*LoopThreshold)
			}
			last := msgs[len(msgs)-1]
			if last.Role != "user" || len(last.Blocks) != 1 || last.Blocks[0].Type != llm.BlockToolResult {
				t.Fatalf("history must end with a complete tool_result, got %+v", last)
			}
		})
	}
}

// 工具相同、入参不同:不是死循环,一路跑到答完。
func TestLoopDetectionIgnoresChangingInput(t *testing.T) {
	m := &loopTestModel{}
	for i := 0; i < LoopThreshold+3; i++ {
		m.add(toolTurn(fmt.Sprintf("c%d", i), "echo", map[string]any{"i": i}))
	}
	r, ev := textTurn("完成")
	m.add(r, ev)
	runs := 0
	ag := &Agent{Model: m, System: "sys", Tools: echoRegistry(&runs), Out: io.Discard, LoopDetection: true}
	res, _ := runLoop(t, false, ag)
	if res.LoopDetected || res.Answer != "完成" || res.Turns != LoopThreshold+4 {
		t.Fatalf("changing input is progress, not a loop: %+v", res)
	}
}

// 输出不同也不是死循环(每次读到不同的东西 = 在推进)。
func TestLoopDetectionIgnoresChangingOutput(t *testing.T) {
	m := &loopTestModel{}
	for i := 0; i < LoopThreshold+3; i++ {
		m.add(toolTurn(fmt.Sprintf("c%d", i), "counter", map[string]any{}))
	}
	r, ev := textTurn("完成")
	m.add(r, ev)
	count := 0
	reg := tools.NewRegistry(tools.Tool{
		Name: "counter",
		Run: func(context.Context, map[string]any) (string, bool) {
			count++
			return fmt.Sprintf("tick %d", count), false
		},
	})
	ag := &Agent{Model: m, System: "sys", Tools: reg, Out: io.Discard, LoopDetection: true}
	res, _ := runLoop(t, false, ag)
	if res.LoopDetected || res.Answer != "完成" {
		t.Fatalf("changing output is progress, not a loop: %+v", res)
	}
}

// 窗口之外的轮次不计数:同一签名 4 次,隔 LoopWindow 轮别的调用,再 4 次——
// 任一窗口里都没凑够阈值。
func TestLoopDetectionSlidingWindow(t *testing.T) {
	m := &loopTestModel{}
	for i := 0; i < 4; i++ {
		m.add(toolTurn(fmt.Sprintf("a%d", i), "echo", map[string]any{"x": 1}))
	}
	for i := 0; i < LoopWindow; i++ {
		m.add(toolTurn(fmt.Sprintf("b%d", i), "other", map[string]any{"i": i}))
	}
	for i := 0; i < 4; i++ {
		m.add(toolTurn(fmt.Sprintf("c%d", i), "echo", map[string]any{"x": 1}))
	}
	r, ev := textTurn("完成")
	m.add(r, ev)
	reg := tools.NewRegistry(
		tools.Tool{Name: "echo", Run: func(context.Context, map[string]any) (string, bool) { return "ok", false }},
		tools.Tool{Name: "other", Run: func(context.Context, map[string]any) (string, bool) { return "other", false }},
	)
	ag := &Agent{Model: m, System: "sys", Tools: reg, Out: io.Discard, LoopDetection: true}
	res, _ := runLoop(t, false, ag)
	if res.LoopDetected || res.Answer != "完成" {
		t.Fatalf("repeats outside the window must not count: %+v", res)
	}
}

// 关闭开关后不触发:同样的死循环剧本一路跑到答完。
func TestLoopDetectionDisabled(t *testing.T) {
	m := &loopTestModel{}
	for i := 0; i < LoopThreshold+2; i++ {
		m.add(toolTurn(fmt.Sprintf("c%d", i), "echo", map[string]any{"x": 1}))
	}
	r, ev := textTurn("完成")
	m.add(r, ev)
	runs := 0
	ag := &Agent{Model: m, System: "sys", Tools: echoRegistry(&runs), Out: io.Discard}
	res, _ := runLoop(t, false, ag)
	if res.LoopDetected || res.Answer != "完成" || runs != LoopThreshold+2 {
		t.Fatalf("disabled detection must not fire: %+v runs=%d", res, runs)
	}
}

// 不触发时事件流与输出零变化:TurnStart/Message/TurnEnd 照常,没有多余事件;
// 非流式输出行与检测关闭时逐字节相同。
func TestLoopDetectionSilentWhenNotTriggered(t *testing.T) {
	build := func(enabled bool) (string, []string) {
		m := &loopTestModel{}
		for i := 0; i < 3; i++ {
			m.add(toolTurn(fmt.Sprintf("c%d", i), "echo", map[string]any{"i": i}))
		}
		r, ev := textTurn("完成")
		m.add(r, ev)
		var out bytes.Buffer
		sink := &evRecorder{}
		runs := 0
		ag := &Agent{Model: m, System: "sys", Tools: echoRegistry(&runs), Out: &out, LoopDetection: enabled, Events: sink}
		ag.Run(context.Background(), &[]llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "问"}}}})
		return out.String(), sink.types
	}
	onOut, onEv := build(true)
	offOut, offEv := build(false)
	if onOut != offOut || !slices.Equal(onEv, offEv) {
		t.Fatalf("detection must be silent when not triggered:\n on=%q %v\noff=%q %v", onOut, onEv, offOut, offEv)
	}
}

// evRecorder 只记事件类型的 EventSink。
type evRecorder struct{ types []string }

func (s *evRecorder) TurnStart(int)          { s.types = append(s.types, "turn_start") }
func (s *evRecorder) Message(llm.Message)    { s.types = append(s.types, "message") }
func (s *evRecorder) TurnEnd(int, llm.Usage) { s.types = append(s.types, "turn_end") }

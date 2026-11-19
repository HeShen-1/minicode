package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// scriptModel 按剧本回放 Result,不打 API。
type scriptModel struct{ results []llm.Result }

func (m *scriptModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	r := m.results[0]
	m.results = m.results[1:]
	return r, nil
}

// streamModel 按剧本回放事件流,不打 API(#23 seam 2:fake 实现 Generate + GenerateStream)。
type streamModel struct{ events [][]llm.StreamEvent }

func (m *streamModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	return llm.Result{}, errors.New("streamModel 不支持非流式")
}

func (m *streamModel) GenerateStream(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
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

func (m *scriptModel) GenerateStream(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("scriptModel 不支持流式")
}

// optsModel 记录收到的 opts:逃生舱参数必须原样到达模型接口。
type optsModel struct {
	lastOpts map[string]any
	calls    int
}

func (m *optsModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, opts map[string]any) (llm.Result, error) {
	m.lastOpts = opts
	m.calls++
	return llm.Result{Text: "答", Usage: llm.Usage{Input: 1, Output: 1}}, nil
}

func (m *optsModel) GenerateStream(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("optsModel 不支持流式")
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

// recordChrome 记录 ToolCalled 收到的成败与耗时(v2):证明数据真从 Tools.Run 流出来。
type chromeCall struct {
	name     string
	isErr    bool
	duration time.Duration
}

type recordChrome struct{ calls []chromeCall }

func (c *recordChrome) ToolCalled(name string, _ map[string]any, _ string, isErr bool, d time.Duration) {
	c.calls = append(c.calls, chromeCall{name, isErr, d})
}
func (c *recordChrome) TurnStats(int, int, int, int) {}

// Chrome 收到工具成败与正耗时:agent 在调用前后实测,渲染层不必猜测。
func TestChromeReceivesToolStatusAndDuration(t *testing.T) {
	reg := tools.NewRegistry(
		tools.Tool{Name: "ok", Description: "成功", Run: func(context.Context, map[string]any) (string, bool) {
			time.Sleep(time.Millisecond)
			return "done", false
		}},
		tools.Tool{Name: "bad", Description: "失败", Run: func(context.Context, map[string]any) (string, bool) {
			return "boom", true
		}},
	)
	chrome := &recordChrome{}
	ag := &Agent{
		Model: &scriptModel{results: []llm.Result{
			{ToolCalls: []llm.ToolCall{
				{ID: "c1", Name: "ok", Input: map[string]any{}},
				{ID: "c2", Name: "bad", Input: map[string]any{}},
			}, Usage: llm.Usage{Input: 10, Output: 5}},
			{Text: "done", Usage: llm.Usage{Input: 20, Output: 7}},
		}},
		Tools: reg, Out: io.Discard, Chrome: chrome,
	}
	ag.Run(context.Background(), &[]llm.Message{})

	if len(chrome.calls) != 2 {
		t.Fatalf("want 2 chrome calls, got %d", len(chrome.calls))
	}
	if chrome.calls[0].name != "ok" || chrome.calls[0].isErr || chrome.calls[0].duration <= 0 {
		t.Fatalf("成功工具: name/isErr/duration = %+v", chrome.calls[0])
	}
	if chrome.calls[1].name != "bad" || !chrome.calls[1].isErr || chrome.calls[1].duration <= 0 {
		t.Fatalf("失败工具: name/isErr/duration = %+v", chrome.calls[1])
	}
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

// 逃生舱参数(#18):Agent.Opts 必须原样转发给 Generate;nil Opts = 今日行为,
// 模型收到的就是 nil,适配器侧自行决定默认(anthropic thinking 关)。
func TestRunForwardsOptsToModel(t *testing.T) {
	m := &optsModel{}
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "ok", false },
	})
	ag := &Agent{
		Model: m,
		Tools: reg,
		Out:   io.Discard,
		Opts:  map[string]any{"thinking": true},
	}
	msgs := []llm.Message{}
	if res := ag.Run(context.Background(), &msgs); res.Answer != "答" {
		t.Fatalf("opts must not change Run outcome: %q", res.Answer)
	}
	if m.lastOpts["thinking"] != true {
		t.Fatalf("Agent.Opts must reach the model verbatim, got %v", m.lastOpts)
	}

	// nil Opts = 今日行为:模型收到的就是 nil,不是空 map
	m2 := &optsModel{}
	ag2 := &Agent{Model: m2, Tools: reg, Out: io.Discard}
	_ = ag2.Run(context.Background(), &msgs)
	if m2.calls != 1 || m2.lastOpts != nil {
		t.Fatalf("nil Agent.Opts must pass nil to Generate, got calls=%d opts=%v", m2.calls, m2.lastOpts)
	}
}

// errModel 模拟模型调用失败(provider 宕机/网络断)。
type errModel struct{ err error }

func (m *errModel) Generate(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (llm.Result, error) {
	return llm.Result{}, m.err
}

func (m *errModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("errModel 不支持流式")
}

// 模型调用失败必须可被调用方识别(#22 task 子代理据 Failed 回 is_error):
// Failed=true + Answer 带失败文案;不 panic、不重试、历史保持原样。
func TestRunMarksFailedOnModelError(t *testing.T) {
	ag := &Agent{
		Model: &errModel{err: fmt.Errorf("provider down")},
		Tools: tools.NewRegistry(),
		Out:   io.Discard,
	}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "问"}}}}
	res := ag.Run(context.Background(), &msgs)
	if !res.Failed {
		t.Fatalf("model error must set RunResult.Failed, got %+v", res)
	}
	if res.Interrupted {
		t.Fatalf("model error is not an interruption, got %+v", res)
	}
	if !strings.Contains(res.Answer, "provider down") {
		t.Fatalf("Answer must carry the failure reason, got %q", res.Answer)
	}
	if len(msgs) != 1 {
		t.Fatalf("failed run must not pollute history, got %d messages", len(msgs))
	}
}

// 正常完成与轮次上限两种路径都不得误标 Failed——失败语义只归模型调用失败。
func TestRunFailedStaysFalseOnNormalPaths(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "ok", false },
	})
	done := &Agent{
		Model: &scriptModel{results: []llm.Result{{Text: "答"}}},
		Tools: reg,
		Out:   io.Discard,
	}
	msgs := []llm.Message{}
	if res := done.Run(context.Background(), &msgs); res.Failed {
		t.Fatalf("normal completion must not set Failed, got %+v", res)
	}

	spam := &Agent{
		Model: &scriptModel{results: []llm.Result{
			{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "echo", Input: map[string]any{}}}},
			{ToolCalls: []llm.ToolCall{{ID: "c2", Name: "echo", Input: map[string]any{}}}},
		}},
		Tools:    reg,
		Out:      io.Discard,
		MaxTurns: 2,
	}
	msgs2 := []llm.Message{}
	if res := spam.Run(context.Background(), &msgs2); res.Failed {
		t.Fatalf("turn-limit stop must not set Failed, got %+v", res)
	}
}

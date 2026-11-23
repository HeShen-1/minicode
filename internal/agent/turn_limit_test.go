package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"slices"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

func TestDefaultLoopContinuesBeyondTwentyTurns(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "ok", false },
	})
	results := make([]llm.Result, 0, 22)
	events := make([][]llm.StreamEvent, 0, 22)
	for i := 0; i < 21; i++ {
		call := llm.ToolCall{ID: fmt.Sprintf("call-%d", i), Name: "echo"}
		results = append(results, llm.Result{ToolCalls: []llm.ToolCall{call}})
		events = append(events, []llm.StreamEvent{{Kind: llm.EventToolCall, Call: call}, {Kind: llm.EventDone}})
	}
	results = append(results, llm.Result{Text: "完成"})
	events = append(events, []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "完成"}, {Kind: llm.EventDone}})

	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			var out bytes.Buffer
			ag := &Agent{Tools: reg, Out: &out}
			var res RunResult
			msgs := []llm.Message{}
			if stream {
				ag.Model = &streamModel{events: events}
				res = ag.RunStream(context.Background(), &msgs, &recSink{})
			} else {
				ag.Model = &scriptModel{results: results}
				res = ag.Run(context.Background(), &msgs)
			}
			if res.Answer != "完成" || res.Turns != 22 || res.Failed || res.Interrupted {
				t.Fatalf("unexpected result: %+v", res)
			}
			if !strings.Contains(out.String(), "[turn 22]") || strings.Contains(out.String(), "/0]") {
				t.Fatalf("unexpected turn output: %s", out.String())
			}
		})
	}
}

func TestUnlimitedLoopStopsAfterCancellationBetweenTurns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reg := tools.NewRegistry(tools.Tool{
		Name: "cancel",
		Run: func(context.Context, map[string]any) (string, bool) {
			cancel()
			return "cancelled", false
		},
	})
	ag := &Agent{
		Model: &scriptModel{results: []llm.Result{{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "cancel"}}}}},
		Tools: reg,
		Out:   io.Discard,
	}
	res := ag.Run(ctx, &[]llm.Message{})
	if !res.Interrupted || res.Failed || res.Turns != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

// ===== 收尾轮:MaxTurns > 0 时到顶的最后一轮(见 turnlimit.go)=====

// landingCall 一次模型调用拿到的东西:收尾轮只改这两样。
type landingCall struct {
	system string
	tools  int
}

// landingModel 记录每次调用的 system 与工具数量,按剧本回放;非流式与流式
// 两条路都支持——收尾轮的行为在两条路上必须一致。
type landingModel struct {
	results []llm.Result
	events  [][]llm.StreamEvent
	calls   []landingCall
}

func (m *landingModel) record(system string, infos []llm.ToolInfo) {
	m.calls = append(m.calls, landingCall{system: system, tools: len(infos)})
}

func (m *landingModel) Generate(_ context.Context, system string, infos []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	m.record(system, infos)
	r := m.results[0]
	m.results = m.results[1:]
	return r, nil
}

func (m *landingModel) GenerateStream(_ context.Context, system string, infos []llm.ToolInfo, _ []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	m.record(system, infos)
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

// scripted 两轮工具调用之后给一段文字;两份剧本同步推进(每次调用只用其一)。
func (m *landingModel) scripted(toolTurns int, call llm.ToolCall, text string) {
	for range toolTurns {
		m.results = append(m.results, llm.Result{ToolCalls: []llm.ToolCall{call}})
		m.events = append(m.events, []llm.StreamEvent{{Kind: llm.EventToolCall, Call: call}, {Kind: llm.EventDone}})
	}
	if text != "" {
		m.results = append(m.results, llm.Result{Text: text})
		m.events = append(m.events, []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: text}, {Kind: llm.EventDone}})
	}
}

// landingRegistry 一个计数工具:收尾轮不许再执行工具,执行次数停在上限 - 1。
func landingRegistry(runs *int) *tools.Registry {
	return tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run: func(context.Context, map[string]any) (string, bool) {
			*runs++
			return "ok", false
		},
	})
}

// runLanding 按 stream 选路跑一次,返回结果与最终历史。
func runLanding(t *testing.T, stream bool, ag *Agent) (RunResult, []llm.Message) {
	t.Helper()
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "问"}}}}
	if stream {
		return ag.RunStream(context.Background(), &msgs, &recSink{}), msgs
	}
	return ag.Run(context.Background(), &msgs), msgs
}

// 到顶的最后一轮:撤掉工具清单、system prompt 追加收尾指令,模型用文字总结。
// Answer 是总结本身,TurnLimit 置位,不算失败也不是中断。
func TestTurnLimitLandsWithSummary(t *testing.T) {
	const summary = "已达到轮数上限。已完成:A。未完成:B。建议:继续做 B。"
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			m := &landingModel{}
			m.scripted(2, llm.ToolCall{ID: "c1", Name: "echo"}, summary)
			runs := 0
			ag := &Agent{Model: m, System: "sys", Tools: landingRegistry(&runs), Out: io.Discard, MaxTurns: 3}
			res, msgs := runLanding(t, stream, ag)
			if res.Answer != summary || res.Turns != 3 || !res.TurnLimit || res.Failed || res.Interrupted {
				t.Fatalf("unexpected result: %+v", res)
			}
			if res.Streamed != stream {
				t.Fatalf("Streamed=%t, want %t", res.Streamed, stream)
			}
			want := []landingCall{
				{system: "sys", tools: 1},
				{system: "sys", tools: 1},
				{system: "sys\n\n" + landingPrompt, tools: 0},
			}
			if !slices.Equal(m.calls, want) {
				t.Fatalf("calls: got %+v, want %+v", m.calls, want)
			}
			if runs != 2 {
				t.Fatalf("tools must stop one turn before the cap, ran %d times", runs)
			}
			// 历史以一条纯文本 assistant 消息收口:没有悬空的 tool_call
			last := msgs[len(msgs)-1]
			if last.Role != "assistant" || len(last.Blocks) != 1 || last.Blocks[0].Type != llm.BlockText || last.Blocks[0].Text != summary {
				t.Fatalf("history must end with the text-only summary, got %+v", last)
			}
		})
	}
}

// 模型无视收尾指令仍然请求工具:不执行、不进历史;没给文字就用兜底文案。
func TestTurnLimitDropsToolCallsOnLandingTurn(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			m := &landingModel{}
			m.scripted(2, llm.ToolCall{ID: "c1", Name: "echo"}, "")
			runs := 0
			ag := &Agent{Model: m, System: "sys", Tools: landingRegistry(&runs), Out: io.Discard, MaxTurns: 2}
			res, msgs := runLanding(t, stream, ag)
			if res.Answer != noLandingText || res.Turns != 2 || !res.TurnLimit || res.Failed || res.Interrupted || res.Streamed {
				t.Fatalf("unexpected result: %+v", res)
			}
			if runs != 1 {
				t.Fatalf("landing turn must not run tools, ran %d times", runs)
			}
			// 历史停在上一轮完整的 tool_result:不追加空消息,也没有无结果的 tool_call
			last := msgs[len(msgs)-1]
			if last.Role != "user" || len(msgs) != 3 {
				t.Fatalf("history must end with the last tool_result, got %+v (len %d)", last, len(msgs))
			}
		})
	}
}

// 没到顶就正常答完:TurnLimit 不置位,每一轮都带工具、都不带收尾指令。
func TestTurnLimitUntouchedOnNormalCompletion(t *testing.T) {
	m := &landingModel{}
	m.scripted(1, llm.ToolCall{ID: "c1", Name: "echo"}, "答完了")
	runs := 0
	ag := &Agent{Model: m, System: "sys", Tools: landingRegistry(&runs), Out: io.Discard, MaxTurns: 5}
	res, _ := runLanding(t, false, ag)
	if res.Answer != "答完了" || res.Turns != 2 || res.TurnLimit || res.Failed {
		t.Fatalf("unexpected result: %+v", res)
	}
	for _, c := range m.calls {
		if c.system != "sys" || c.tools != 1 {
			t.Fatalf("every turn keeps tools and the plain system prompt, got %+v", m.calls)
		}
	}
}

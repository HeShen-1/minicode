package agent

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

type recordingPlanHook struct {
	calls int
	dec   PlanDecision
	input map[string]any
}

func (h *recordingPlanHook) OnPlanTodo(_ context.Context, call llm.ToolCall) (PlanDecision, error) {
	h.calls++
	h.input = call.Input
	return h.dec, nil
}

func planScript() *scriptModel {
	return &scriptModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "todo", Input: map[string]any{
			"items": []any{map[string]any{"content": "重构 A", "status": "pending"}},
		}}}, Usage: llm.Usage{Input: 1}},
		{Text: "完成", Usage: llm.Usage{Input: 2}},
	}}
}

func planAgent(h PlanHook, runs *int) *Agent {
	reg := tools.NewRegistry(tools.Tool{
		Name: "todo", Action: permission.ActionRead,
		Run: func(context.Context, map[string]any) (string, bool) { *runs++; return "ok", false },
	})
	return &Agent{Model: planScript(), System: "s", Tools: reg, Out: io.Discard, PlanHook: h}
}

// #47:plan 档拒绝 → 不执行 todo,计划文本作为 tool_result 回传。
func TestPlanHookReject(t *testing.T) {
	var runs int
	h := &recordingPlanHook{dec: PlanReject}
	a := planAgent(h, &runs)
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "go"}}}}
	res := a.Run(context.Background(), &msgs)
	if res.Failed || res.Interrupted {
		t.Fatalf("不该失败: %+v", res)
	}
	if h.calls != 1 || runs != 0 {
		t.Fatalf("hook 应调一次、todo 不该执行: calls=%d runs=%d", h.calls, runs)
	}
	found := false
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult && strings.Contains(b.Text, "重构 A") && b.IsError {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("拒绝后计划文本应作为 tool_result 回传")
	}
}

// #47:批准 / 继续只读都照常执行 todo;非 plan(PlanNone)不触发 hook。
func TestPlanHookApproveAndNone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dec     PlanDecision
		wantRun int
	}{
		{"approve", PlanApproveExecute, 1},
		{"readonly", PlanContinueReadOnly, 1},
		{"none", PlanNone, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var runs int
			h := &recordingPlanHook{dec: tc.dec}
			a := planAgent(h, &runs)
			msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "go"}}}}
			a.Run(context.Background(), &msgs)
			if runs != tc.wantRun {
				t.Fatalf("todo 执行次数不对: got %d want %d", runs, tc.wantRun)
			}
			// 首轮总有一次 hook 调用(PlanNone 由 REPL 判定,agent 仍调用一次)
			if h.calls != 1 {
				t.Fatalf("hook 调用次数不对: %d", h.calls)
			}
		})
	}
}

// 评审修复:plan 审批一个用户回合只弹一次。「继续只读」后,后续模型轮再写
// todo 不重弹模态(此前 planPaused 声明在轮循环内,每轮重置导致连环弹)。
func TestPlanHookPauseOncePerRun(t *testing.T) {
	var runs int
	h := &recordingPlanHook{dec: PlanContinueReadOnly}
	a := planAgent(h, &runs)
	todo := llm.ToolCall{ID: "c1", Name: "todo", Input: map[string]any{
		"items": []any{map[string]any{"content": "重构 A", "status": "pending"}},
	}}
	a.Model = &scriptModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{todo}, Usage: llm.Usage{Input: 1}},
		{ToolCalls: []llm.ToolCall{todo}, Usage: llm.Usage{Input: 2}},
		{Text: "完成", Usage: llm.Usage{Input: 3}},
	}}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "go"}}}}
	a.Run(context.Background(), &msgs)
	if h.calls != 1 {
		t.Fatalf("整个回合只应弹一次审批, got %d", h.calls)
	}
	if runs != 2 {
		t.Fatalf("只读决策下 todo 照常执行两次, got %d", runs)
	}
}

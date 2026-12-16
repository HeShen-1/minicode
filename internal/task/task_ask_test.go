package task

// task_ask_test.go — 子门的问询端(#65 复核 R4):task 按门来要问询端
// (Deps.AskForGate),子代理的 Ask 冒泡到 REPL 时,授权范围的标注读的是子门
// 自己的档位;没装配问询端则一律拒绝(fail-safe 不变)。

import (
	"context"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

// gateAskTool 工厂:只放一个会触发 Ask 的最小工具(空命令)。*ran 记下它是否
// 真的跑了起来——被问询端拒绝时为假。
func gateAskTool(ran *bool) ToolsetFunc {
	return func(gate *permission.Gate) []tools.Tool {
		return []tools.Tool{{
			Name:   "flaky",
			Action: permission.ActionExecute,
			Run: func(_ context.Context, _ map[string]any) (string, bool) {
				req := permission.Request{Tool: "flaky", Action: permission.ActionExecute}
				d, reason := gate.Check(req)
				switch {
				case d == permission.Deny:
					return "错误: 权限拒绝: " + reason, true
				case d == permission.Ask && !gate.Prompt(req, reason):
					return "用户拒绝", false
				}
				*ran = true
				return "ran", false
			},
		}}
	}
}

// 未注入父门时仍兼容旧的 Deps.Mode。
func TestTaskChildAskerSpeaksForChildGate(t *testing.T) {
	model := &fakeModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "flaky", Input: map[string]any{}}}},
		{Text: "done"},
	}}
	deps := testDeps(model)
	deps.Mode = permission.ModeWork
	var bound, asked int
	var modeAtBind, modeAtAsk permission.Mode
	deps.AskForGate = func(mode func() permission.Mode) permission.AskFunc {
		bound++
		modeAtBind = mode() // 绑定那一刻子门还没构造:读取器照样要报出它的档位
		return func(req permission.Request, _ string) (bool, bool) {
			asked++
			modeAtAsk = mode()
			return true, false
		}
	}
	ran := false
	deps.Toolset = gateAskTool(&ran)
	out, isErr := runTask(t, deps, map[string]any{"prompt": "x"})
	if isErr || out != "done" {
		t.Fatalf("child must complete after bubbling ask, got %q isErr=%v", out, isErr)
	}
	if bound != 1 || asked != 1 || !ran {
		t.Fatalf("每个子代理绑定一次问询端、问一次、放行后执行, got bound=%d asked=%d ran=%v", bound, asked, ran)
	}
	if modeAtBind != permission.ModeWork || modeAtAsk != permission.ModeWork {
		t.Fatalf("asker must speak for the child gate's own mode %q, got %q at bind and %q at ask", deps.Mode, modeAtBind, modeAtAsk)
	}
}

// 没装配问询端(评测就是如此):子门的 Ask 一律拒绝,绝不静默放行——问询端
// 改成按门来要之后,fail-safe 的口径不变。
func TestTaskChildWithoutAskerIsDenied(t *testing.T) {
	model := &fakeModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "flaky", Input: map[string]any{}}}},
		{Text: "done"},
	}}
	deps := testDeps(model)
	deps.Mode = permission.ModeDefault
	ran := false
	deps.Toolset = gateAskTool(&ran)
	out, isErr := runTask(t, deps, map[string]any{"prompt": "x"})
	if isErr || out != "done" {
		t.Fatalf("child must complete after a denied ask, got %q isErr=%v", out, isErr)
	}
	if ran {
		t.Fatal("child ask without an asker must be denied, not run")
	}
}

func TestTaskFollowsLiveParentGate(t *testing.T) {
	parent := permission.NewGate(permission.ModeYolo, permission.Rules{}, nil, nil)
	model := &fakeModel{results: []llm.Result{{ToolCalls: []llm.ToolCall{{ID: "1", Name: "check"}}}, {Text: "done"}}}
	deps := testDeps(model)
	deps.Base = t.TempDir()
	deps.SessionsRoot = t.TempDir()
	checked := false
	deps.Toolset = func(child *permission.Gate) []tools.Tool {
		return []tools.Tool{{Name: "check", Run: func(ctx context.Context, _ map[string]any) (string, bool) {
			parent.SetMode(permission.ModePlan)
			child.SetMode(permission.ModeYolo)
			for _, req := range []permission.Request{{Action: permission.ActionWrite}, {Action: permission.ActionExecute, Command: "touch x"}, {Action: permission.ActionExecute, Command: "git branch -d x"}} {
				if d, _, _ := child.CheckV2(ctx, req); d != permission.Deny {
					t.Errorf("child escaped plan: %+v", req)
				}
			}
			checked = true
			return "ok", false
		}}}
	}
	reg := tools.NewRegistry(tools.NewRunCommand(deps.Base, parent), NewTool(deps))
	if result, bad := reg.Run(t.Context(), "task", map[string]any{"prompt": "check"}); bad || result != "done" || !checked {
		t.Fatal(result, checked)
	}
}

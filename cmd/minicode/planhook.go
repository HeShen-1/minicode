// planhook.go — #47 plan 档闭环:模型首次写 todo 时暂停,三选审批。
package main

import (
	"context"
	"fmt"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
)

// replPlanHook 实现 agent.PlanHook(#47)。gate.Mode()!=plan 时返回 PlanNone,
// agent 照常执行——非 plan 档行为零变化。
type replPlanHook struct {
	gate      *permission.Gate
	rec       *sessions.Recorder
	src       *lineSource
	scr       *screen
	prevMode  func() permission.Mode
	onApprove func(permission.Mode)
}

func (h *replPlanHook) OnPlanTodo(_ context.Context, call llm.ToolCall) (agent.PlanDecision, error) {
	if h.gate == nil || h.gate.Mode() != permission.ModePlan {
		return agent.PlanNone, nil
	}
	choice := h.ask(call) // 0 批准 / 1 继续只读 / 2 拒绝
	answer := []string{"1", "2", "3"}[choice]
	decision := []string{"approve", "readonly", "reject"}[choice]
	h.rec.PermissionDecision(sessions.PermissionDecision{
		Tool: "todo", Action: "plan_approval", Mode: string(permission.ModePlan),
		Decision: decision, Asked: true, Answer: answer,
		Reason: "plan 档 todo 审批", Detail: planSummary(call.Input),
	})
	switch choice {
	case 0:
		h.onApprove(h.prevMode())
		return agent.PlanApproveExecute, nil
	case 1:
		return agent.PlanContinueReadOnly, nil
	default:
		return agent.PlanReject, nil
	}
}

// ask 弹三选模态(↑↓ + Enter,也认 1/2/3;Esc = 拒绝)。非 TTY 保守拒绝。
func (h *replPlanHook) ask(call llm.ToolCall) int {
	if h.scr == nil || h.src == nil || !h.src.IsTTY() {
		return 2
	}
	events := h.src.BeginOverlay()
	defer h.src.EndOverlay()
	out := h.scr.writer()
	h.scr.BeginFullscreen()
	defer h.scr.EndFullscreen()

	opts := []string{"批准并执行(切回原档)", "继续只读(保持 plan)", "拒绝计划"}
	sel := 0
	draw := func() {
		h.scr.BeginFrame()
		defer h.scr.EndFrame()
		lines := []string{"", "  ⚠ plan 档:模型提交了计划,请审阅", ""}
		for _, l := range planLines(call.Input) {
			lines = append(lines, "    "+l)
		}
		lines = append(lines, "")
		for i, o := range opts {
			mark := "  "
			if i == sel {
				mark = "▸ "
			}
			lines = append(lines, fmt.Sprintf("%s%d. %s", mark, i+1, o))
		}
		lines = append(lines, "", "  ↑↓ 选择 · Enter 确认 · Esc 拒绝")
		w, ht := h.src.Width(), h.src.Height()
		fmt.Fprint(out, viewerFrame(renderViewer([]viewTab{{Name: "plan 审批", Lines: lines}}, 0, 0, w, ht)))
	}
	draw()
	for ev := range events {
		switch ev.Kind {
		case evUp:
			if sel > 0 {
				sel--
				draw()
			}
		case evDown:
			if sel < len(opts)-1 {
				sel++
				draw()
			}
		case evEcho:
			switch ev.Text {
			case "1", "2", "3":
				sel = int(ev.Text[0] - '1')
				draw()
			}
		case evLine:
			return sel
		case evEsc, evEOF, evCtrlC:
			return 2 // fail-safe:取消 = 拒绝计划
		}
	}
	return 2
}

func planLines(input map[string]any) []string {
	raw, _ := input["items"].([]any)
	var out []string
	for _, v := range raw {
		m, _ := v.(map[string]any)
		content, _ := m["content"].(string)
		if content == "" {
			continue
		}
		out = append(out, "- "+content)
		if len(out) >= 8 {
			out = append(out, "…")
			break
		}
	}
	if len(out) == 0 {
		out = []string{"(空计划)"}
	}
	return out
}

func planSummary(input map[string]any) string {
	lines := planLines(input)
	if len(lines) == 0 {
		return ""
	}
	s := lines[0]
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

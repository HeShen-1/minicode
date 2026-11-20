// plan.go — plan 档审批端口(#47)。与 loop 本体分家(评审拆分,动机见 sinks.go)。
package agent

import (
	"context"

	"github.com/HeShen-1/minicode/internal/llm"
)

// PlanDecision plan 档下模型首次写 todo 时的审批结果(#47)。
type PlanDecision int

const (
	PlanNone             PlanDecision = iota // 非 plan 档:不暂停,照常执行
	PlanReject                               // 拒绝:计划文本作为 tool_result 回传,不执行 todo
	PlanContinueReadOnly                     // 继续只读:记下计划,但仍不改档位
	PlanApproveExecute                       // 批准并执行:由 hook 切回用户原档
)

// PlanHook 在 plan 档下模型首次写 todo 时暂停,交用户三选审批(#47)。
// 接口长在消费方(agent),实现在 REPL;nil = 不暂停(旧行为字节不变)。
type PlanHook interface {
	OnPlanTodo(ctx context.Context, call llm.ToolCall) (PlanDecision, error)
}

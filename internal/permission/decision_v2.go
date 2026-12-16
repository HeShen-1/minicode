package permission

import "context"

// GrantDecision 是用户对本次权限问询选择的授权范围（蓝图 §3.4）。
// 与决定是否需要询问的 Decision 分开，避免把自动放行误记为人工授权。
type GrantDecision string

const (
	OutcomeDeny         GrantDecision = "deny"
	OutcomeAllowOnce    GrantDecision = "once"
	OutcomeAllowSession GrantDecision = "session" // /new 即清除，恢复会话时不重建。
	// OutcomeAllowAlways 按规范工作区路径持久化到用户目录，可列出和撤销。
	// 复合、管道、重定向、无法解析或命中黑名单的命令不得记忆授权。
	OutcomeAllowAlways GrantDecision = "always"
)

// AskResponse 区分用户选中的范围与真正落盘的结果，供 UI 与审计如实呈现。
// 问询端只返回选择，授权门填写 RuleSummary 和持久化字段。PersistErr 仅携带可展示的脱敏错误。
type AskResponse struct {
	Decision    GrantDecision
	RuleSummary string
	Persisted   bool
	PersistErr  string
}

// PromptRequest 将问询绑定到目标会话和工具调用，避免界面把迟到的批准送给下一条请求。
type PromptRequest struct {
	GateID      string
	CanRemember bool
	SessionID   string
	CallID      string
	Request     Request
	Reason      string
}

// PromptDecisionFunc 同步获取一次人工决策。回调必须响应 ctx 取消；
// 缺少回调、返回错误或无法识别的决策均不得放行。
type PromptDecisionFunc func(ctx context.Context, req PromptRequest) (AskResponse, error)

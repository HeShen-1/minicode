// Package runner 定义一次用户回合的宿主边界，供 -p 和交互界面共享同一执行路径。
package runner

import (
	"context"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
)

// Runner 执行单轮用户输入。ctx 贯穿压缩、模型、工具与审批。
// prompt 为 nil 时拒绝一切需要人工决定的请求；emit 为 nil 时只返回最终结果。
type Runner interface {
	RunTurn(ctx context.Context, req TurnRequest, prompt PromptFunc, emit EventFunc) TurnResult
}

// PromptFunc 同步取得授权选择，复用权限包契约以保持 Gate 与两个宿主一致。
type PromptFunc = permission.PromptDecisionFunc

// TurnRequest 传入已选会话与用户输入；历史和运行策略由 Runner 的装配端提供。
type TurnRequest struct {
	SessionID   string
	Prompt      string
	Attachments []llm.ImageData
}

// TurnOutcome 让宿主按终态处理会话，并让 -p 稳定映射退出码。
type TurnOutcome string

const (
	TurnOK               TurnOutcome = "ok"
	TurnFailed           TurnOutcome = "failed"
	TurnInterrupted      TurnOutcome = "interrupted"
	TurnPermissionDenied TurnOutcome = "permission_denied"
	TurnBudgetExceeded   TurnOutcome = "budget_exceeded"
)

// TurnResult 提供本轮最终答案与累计用量，管道可以据此一次输出完整正文。
type TurnResult struct {
	SessionID string
	Answer    string
	Usage     llm.Usage
	Outcome   TurnOutcome
	Err       error
}

// EventKind 区分可更新的流式内容与可提交的定稿，以及工具和回合的生命周期。
type EventKind string

const (
	EventTextDelta         EventKind = "text_delta"
	EventTextFinalized     EventKind = "text_finalized"
	EventThinkingDelta     EventKind = "thinking_delta"
	EventThinkingFinalized EventKind = "thinking_finalized"
	EventToolStart         EventKind = "tool_start"
	EventToolProgress      EventKind = "tool_progress"
	EventToolFinish        EventKind = "tool_finish"
	EventCompaction        EventKind = "compaction"
	EventUsage             EventKind = "usage"
	EventStatus            EventKind = "status"
	EventTurnFinished      EventKind = "turn_finished"
	EventTurnFailed        EventKind = "turn_failed"
	EventTurnInterrupted   EventKind = "turn_interrupted"
)

// EventFunc 同步按次序接收事件；即使工具并发执行，Runner 也串行调用 emit。
// 每轮最后一条事件携带与返回值一致的 Result，返回后不再发送事件。
type EventFunc func(Event)

// Event 仅填写 Kind 对应载荷。文本增量与定稿共享 BlockID，
// TextFinalized 的 Text 是完整段落，宿主可将它一次提交到滚动历史。
type Event struct {
	Kind       EventKind
	BlockID    string
	Text       string
	DurationMS int64 // EventThinkingFinalized 携带思考阶段耗时（毫秒）。
	Tool       *ToolEvent
	Compaction *sessions.CompactionAuditEvent
	Usage      llm.Usage // EventUsage 更新本轮累计用量。
	Status     string    // EventStatus 携带供宿主翻译的状态标识。
	Result     *TurnResult
}

// ToolEvent 以 CallID 关联开始、进度与终局，避免并发同名工具错配。
type ToolEvent struct {
	CallID string
	Name   string
	Text   string // 无样式进度或输出预览，供宿主在渲染边界净化。
	Status sessions.ToolTerminalStatus
	Diff   *SemanticDiff
}

// SemanticDiff 复用核心的有界行级 diff 和全量统计，避免宿主重复读文件或计算变更。
type SemanticDiff struct {
	Path  string
	Lines []diff.Line
	Stats diff.Stats
}

// toolexec.go — 读写分离的工具批次调度器。
// 同一轮模型返回多个工具调用时,将连续的 ConcurrencySafe 工具(如多个 read_file /
// grep / glob / task)归入并发段并行执行,写工具或需审批工具保持串行。
// 回调由调度端串行发布；仅历史和非交互文本须按模型声明顺序写入。
package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/textcut"
	"github.com/HeShen-1/minicode/internal/tools"
)

// ToolEventSink 是 Events 或 Chrome 的可选扩展。FinishedAt 为零表示开始，
// 未派发的调用只产生终局，StartedAt 为 nil。原始字节数取工具截断前文本。
type ToolEventSink interface{ ToolEvent(ToolEvent) }
type ToolEvent struct {
	CallID, ToolName                       string
	Input                                  map[string]any
	StartedAt                              *time.Time
	FinishedAt                             time.Time
	DurationMS                             int64
	RawBytes, TruncatedBytes, PreviewBytes int64
	IsError, Interrupted                   bool
}

type toolExecResult struct {
	started     *time.Time
	finished    time.Time
	interrupted bool
	raw         int64
	output      string
	isErr       bool
	extra       []llm.Block
	duration    time.Duration
}

// executeTools 执行本轮全部工具调用,返回组合好的 user 消息、各调用输出文本及是否全部出错。
func (a *Agent) executeTools(ctx context.Context, calls []llm.ToolCall, planPaused *bool) (um llm.Message, outputs []string, allErr bool) {
	um = llm.Message{Role: "user"}
	outputs = make([]string, 0, len(calls))
	allErr = len(calls) > 0

	for i := 0; i < len(calls); {
		if ctx.Err() != nil {
			r := skipped(ctx)
			a.emitToolDone(calls[i], r)
			appendToolResult(&um, &outputs, calls[i], r)
			i++
			continue
		}
		if a.canParallelize(calls[i], *planPaused) {
			j := i + 1
			for j < len(calls) && a.canParallelize(calls[j], *planPaused) {
				j++
			}
			if j-i >= 2 {
				batch := calls[i:j]
				results := a.runParallelBatch(ctx, batch)
				for k, tc := range batch {
					r := results[k]
					if !r.isErr {
						allErr = false
					}
					if a.Chrome == nil {
						a.printToolDone(tc, r)
					}
					appendToolResult(&um, &outputs, tc, r)
				}
				i = j
				continue
			}
		}
		// 单个工具或非并发安全工具:走原有串行路径(保持开始即落运行行的实时体验)。
		r := a.runSerialOne(ctx, calls[i], planPaused)
		if !r.isErr {
			allErr = false
		}
		appendToolResult(&um, &outputs, calls[i], r)
		i++
	}
	return um, outputs, allErr
}

// canParallelize 判定调用是否可进入并发段:开启并发开关、工具自报 ConcurrencySafe,
// 且不会命中 plan 档审批钩子。
func (a *Agent) canParallelize(tc llm.ToolCall, planPaused bool) bool {
	if !a.ParallelTools || a.Tools == nil {
		return false
	}
	if a.PlanHook != nil && tc.Name == "todo" && !planPaused {
		return false
	}
	return a.Tools.IsConcurrencySafe(tc.Name)
}

func skipped(ctx context.Context) toolExecResult {
	return toolExecResult{output: "工具调用已取消，未执行: " + ctx.Err().Error(), isErr: true, interrupted: true, finished: time.Now()}
}

// 并发段只并行运行工具；用完成通知及时回调，避免慢调用拖住同批快速调用。
func (a *Agent) runParallelBatch(ctx context.Context, batch []llm.ToolCall) []toolExecResult {
	results := make([]toolExecResult, len(batch))
	type update struct {
		index  int
		start  time.Time
		result toolExecResult
	}
	updates := make(chan update, 2*len(batch))
	for i, tc := range batch {
		if ctx.Err() != nil {
			updates <- update{index: i, result: skipped(ctx)}
			continue
		}
		go func() {
			if ctx.Err() != nil {
				updates <- update{index: i, result: skipped(ctx)}
				return
			}
			start := time.Now()
			updates <- update{index: i, start: start}
			updates <- update{index: i, result: a.invoke(ctx, tc, start)}
		}()
	}
	for remaining := len(batch); remaining > 0; {
		e := <-updates
		tc := batch[e.index]
		if !e.start.IsZero() {
			a.emitToolStart(tc, e.start)
			continue
		}
		results[e.index] = e.result
		a.publishDone(tc, e.result)
		remaining--
	}
	return results
}

func (a *Agent) invoke(ctx context.Context, tc llm.ToolCall, start time.Time) toolExecResult {
	r := toolExecResult{started: &start, raw: -1}
	if ctx.Err() != nil {
		r = skipped(ctx)
		r.started = &start
	} else {
		ctx = permission.WithCallID(ctx, tc.ID)
		blocks, bad := a.Tools.RunBlocks(tools.WithRawBytes(ctx, &r.raw), tc.Name, tc.Input)
		r.finished = time.Now()
		r.output, r.isErr, r.extra = blocks[0].Text, bad, blocks[1:]
		r.interrupted = bad && ctx.Err() != nil
	}
	r.duration = r.finished.Sub(start)
	return r
}

// runSerialOne 串行执行单个工具(保留原有启动通知 → plan 审批 → 执行 → 完成通知的实时链路)。
func (a *Agent) runSerialOne(ctx context.Context, tc llm.ToolCall, planPaused *bool) toolExecResult {
	start := time.Now()
	a.emitToolStart(tc, start)
	decision := PlanNone
	if ctx.Err() == nil && a.PlanHook != nil && tc.Name == "todo" && !*planPaused {
		*planPaused = true
		var hookErr error
		decision, hookErr = a.PlanHook.OnPlanTodo(ctx, tc)
		if hookErr != nil {
			decision = PlanReject // hook 失败 fail-safe:绝不悄悄放行
		}
	}
	var r toolExecResult
	if decision == PlanReject && ctx.Err() == nil {
		r.output = "用户拒绝了计划,未执行。计划内容:\n" + planTodoText(tc.Input)
		r.isErr = true
		r.started = &start
		r.finished = time.Now()
		r.duration = r.finished.Sub(start)
		r.raw = -1
	} else {
		r = a.invoke(ctx, tc, start)
	}
	a.emitToolDone(tc, r)
	return r
}

func (a *Agent) publish(event ToolEvent) {
	if sink, ok := a.Events.(ToolEventSink); ok {
		sink.ToolEvent(event)
	}
	if sink, ok := a.Chrome.(ToolEventSink); ok {
		sink.ToolEvent(event)
	}
}

func (a *Agent) emitToolStart(tc llm.ToolCall, start time.Time) {
	a.publish(ToolEvent{CallID: tc.ID, ToolName: tc.Name, Input: tc.Input, StartedAt: &start})
	if starter, ok := a.Chrome.(ToolStarter); ok {
		starter.ToolStarted(tc.Name, tc.Input)
	}
	if a.Progress != nil {
		a.Progress.ToolCalled(tc.Name, tc.Input) // #49:子代理工具摘要
	}
}

func (a *Agent) emitToolDone(tc llm.ToolCall, r toolExecResult) {
	a.publishDone(tc, r)
	if a.Chrome == nil {
		a.printToolDone(tc, r)
	}
}

func (r toolExecResult) preview() string {
	preview := r.output
	if len(preview) > 60 {
		preview = textcut.Cut(preview, 60)
	}
	return preview
}

func (a *Agent) publishDone(tc llm.ToolCall, r toolExecResult) {
	preview := r.preview()
	raw := r.raw
	if raw < 0 {
		raw = int64(len(r.output))
	}
	a.publish(ToolEvent{CallID: tc.ID, ToolName: tc.Name, Input: tc.Input, StartedAt: r.started, FinishedAt: r.finished, DurationMS: r.duration.Milliseconds(), RawBytes: raw, TruncatedBytes: int64(len(r.output)), PreviewBytes: int64(len(preview)), IsError: r.isErr, Interrupted: r.interrupted})
	if a.Chrome != nil && r.started != nil {
		if sink, ok := a.Chrome.(ToolOutputSink); ok {
			sink.ToolOutput(tc.Name, r.output)
		}
		a.Chrome.ToolCalled(tc.Name, tc.Input, preview, r.isErr, r.duration)
	}
}

func (a *Agent) printToolDone(tc llm.ToolCall, r toolExecResult) {
	if a.Out != nil {
		fmt.Fprintf(a.Out, "  [tool] %s(%v) → %q\n", tc.Name, tc.Input, r.preview())
	}
}

func appendToolResult(um *llm.Message, outputs *[]string, tc llm.ToolCall, r toolExecResult) {
	um.Blocks = append(um.Blocks, llm.Block{
		Type: llm.BlockToolResult, ID: tc.ID, Text: r.output, IsError: r.isErr,
	})
	*outputs = append(*outputs, r.output)
	// 附属图块紧跟其后、同一 ID:适配器据此内嵌/挪位(#64)
	for _, eb := range r.extra {
		eb.ID = tc.ID
		um.Blocks = append(um.Blocks, eb)
	}
}

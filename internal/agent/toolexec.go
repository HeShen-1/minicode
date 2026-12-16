// toolexec.go — 读写分离的工具批次调度器。
// 同一轮模型返回多个工具调用时,将连续的 ConcurrencySafe 工具(如多个 read_file /
// grep / glob / task)归入并发段并行执行,写工具或需审批工具保持串行。
// 并发段仅并行跑 Tools.RunBlocks;Chrome / Progress / Out 回调与 tool_result 组装
// 一律回到主 loop goroutine 按模型原始调用顺序回放,守住 TUI 单槽状态机与非 TTY 字节确定性。
package agent

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/textcut"
)

type toolExecResult struct {
	output   string
	isErr    bool
	extra    []llm.Block
	duration time.Duration
}

// executeTools 执行本轮全部工具调用,返回组合好的 user 消息、各调用输出文本及是否全部出错。
func (a *Agent) executeTools(ctx context.Context, calls []llm.ToolCall, planPaused *bool) (um llm.Message, outputs []string, allErr bool) {
	um = llm.Message{Role: "user"}
	outputs = make([]string, 0, len(calls))
	allErr = len(calls) > 0

	for i := 0; i < len(calls); {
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
					a.emitToolStart(tc)
					a.emitToolDone(tc, r)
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

// runParallelBatch 并行执行一批并发安全工具;每个 goroutine 独占 results[i],零锁无竞态。
func (a *Agent) runParallelBatch(ctx context.Context, batch []llm.ToolCall) []toolExecResult {
	results := make([]toolExecResult, len(batch))
	var wg sync.WaitGroup
	wg.Add(len(batch))
	for idx, tc := range batch {
		go func(i int, call llm.ToolCall) {
			defer wg.Done()
			start := time.Now()
			blocks, isErr := a.Tools.RunBlocks(ctx, call.Name, call.Input)
			results[i] = toolExecResult{
				output:   blocks[0].Text,
				isErr:    isErr,
				extra:    blocks[1:],
				duration: time.Since(start),
			}
		}(idx, tc)
	}
	wg.Wait()
	return results
}

// runSerialOne 串行执行单个工具(保留原有启动通知 → plan 审批 → 执行 → 完成通知的实时链路)。
func (a *Agent) runSerialOne(ctx context.Context, tc llm.ToolCall, planPaused *bool) toolExecResult {
	a.emitToolStart(tc)
	start := time.Now()
	decision := PlanNone
	if a.PlanHook != nil && tc.Name == "todo" && !*planPaused {
		*planPaused = true
		var hookErr error
		decision, hookErr = a.PlanHook.OnPlanTodo(ctx, tc)
		if hookErr != nil {
			decision = PlanReject // hook 失败 fail-safe:绝不悄悄放行
		}
	}
	var r toolExecResult
	if decision == PlanReject {
		r.output = "用户拒绝了计划,未执行。计划内容:\n" + planTodoText(tc.Input)
		r.isErr = true
	} else {
		blocks, isErr := a.Tools.RunBlocks(ctx, tc.Name, tc.Input)
		r.output = blocks[0].Text
		r.extra = blocks[1:]
		r.isErr = isErr
	}
	r.duration = time.Since(start)
	a.emitToolDone(tc, r)
	return r
}

func (a *Agent) emitToolStart(tc llm.ToolCall) {
	if starter, ok := a.Chrome.(ToolStarter); ok {
		starter.ToolStarted(tc.Name, tc.Input)
	}
	if a.Progress != nil {
		a.Progress.ToolCalled(tc.Name, tc.Input) // #49:子代理工具摘要
	}
}

func (a *Agent) emitToolDone(tc llm.ToolCall, r toolExecResult) {
	preview := r.output
	if len(preview) > 60 {
		preview = textcut.Cut(preview, 60)
	}
	if a.Chrome != nil {
		if sink, ok := a.Chrome.(ToolOutputSink); ok {
			sink.ToolOutput(tc.Name, r.output)
		}
		a.Chrome.ToolCalled(tc.Name, tc.Input, preview, r.isErr, r.duration)
	} else {
		fmt.Fprintf(a.Out, "  [tool] %s(%v) → %q\n", tc.Name, tc.Input, preview)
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

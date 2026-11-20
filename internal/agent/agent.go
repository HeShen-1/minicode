// Package agent 是 agent loop(项目的心脏),Python run_agent 的 Go 移植。
// 两层结构(#2 决议,学 crush):外层薄编排 = CLI 每轮用户输入调一次 Run;
// 内层纯循环 = 下面的 for:全史发模型 → 无工具调用即停 → 执行工具 → 回填 → 再来。
package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/textcut"
	"github.com/HeShen-1/minicode/internal/tools"
)

// RunResult 一次用户输入的完整执行结果。CLI 只用 Answer;评测(#12)要全部。
// Failed 标记模型调用失败(非取消):task 子代理(#22)据此向主循环回 is_error,
// "失败是世界新状态"——错误文本照旧回传,只是这次带错误标记。
// Streamed=true 表示终轮正文已经由 sink 流出(REPL 据此不重复打印 Answer);
// 失败/中断/无文本的回合状态文案未流过,恒为 false。
type RunResult struct {
	Answer      string
	Turns       int
	TokensIn    int       // 本问各模型轮次求和(会话累计口径不变)
	TokensOut   int       // 同上
	LastUsage   llm.Usage // 最近一次模型调用的 usage(#39):状态行 ctx 用它,不累积
	Interrupted bool
	Failed      bool
	Streamed    bool
}

// (端口类型 EventSink/StreamSink/Chrome/ToolStarter/ToolOutputSink/ProgressSink
// 与 PlanDecision/PlanHook 拆在 sinks.go / plan.go——评审拆分:接口堆在 loop
// 前面会把 Run 挤出评测任务的读取窗口,loop 本体文件开门见山。)

type Agent struct {
	Model    llm.LanguageModel
	System   string
	Tools    *tools.Registry
	MaxTurns int
	Out      io.Writer      // 进度输出([turn]/[tool] 行);测试接 io.Discard
	Events   EventSink      // 会话事件流(t16);nil = 静默
	Opts     map[string]any // Generate 逃生舱参数(#18);nil = 全默认
	Chrome   Chrome         // 进度行渲染器(主题);nil = 历史纯文本
	PlanHook PlanHook       // plan 档 todo 审批暂停(#47);nil = 旧行为
	Progress ProgressSink   // 子代理过程上报(#49);nil = 只有最终报告
}

// Run 处理一轮用户输入(非流式):就地扩展 messages(历史跨轮保留,模型唯一的记忆)。
// 评测路径不走 sink,行为与 #23 之前完全一致。
func (a *Agent) Run(ctx context.Context, messages *[]llm.Message) RunResult {
	return a.run(ctx, messages, nil)
}

// RunStream 处理一轮用户输入(流式,REPL 用):turn 文本经 sink 即时流出,
// 工具调用缓冲后与非流式完全同形状地回到 loop——除增量渲染外,行为零差异。
func (a *Agent) RunStream(ctx context.Context, messages *[]llm.Message, sink StreamSink) RunResult {
	return a.run(ctx, messages, sink)
}

func (a *Agent) run(ctx context.Context, messages *[]llm.Message, sink StreamSink) RunResult {
	if a.MaxTurns <= 0 {
		a.MaxTurns = config.MaxTurns
	}

	infos := make([]llm.ToolInfo, 0, len(a.Tools.Names()))
	for _, name := range a.Tools.Names() {
		if t, ok := a.Tools.Get(name); ok {
			infos = append(infos, llm.ToolInfo{
				Name: t.Name, Description: t.Description,
				Properties: t.Properties, Required: t.Required,
			})
		}
	}

	var res RunResult
	// #47:plan 审批一个用户回合只弹一次(评审修复:此前声明在轮循环内,
	// 每个模型轮都重置——「继续只读」后模型再写 todo 会连环重弹模态)。
	planPaused := false
	for turn := 1; turn <= a.MaxTurns; turn++ {
		res.Turns = turn
		if a.Events != nil {
			a.Events.TurnStart(turn)
		}
		if a.Progress != nil {
			a.Progress.TurnStart(turn) // #49:子代理轮次进度
		}
		var gen llm.Result
		var err error
		if sink == nil {
			gen, err = a.Model.Generate(ctx, a.System, infos, *messages, a.Opts)
		} else {
			gen, err = a.streamTurn(ctx, infos, *messages, sink)
		}
		if err != nil {
			// 人按 Ctrl-C:取消本轮,历史保留,对话不废
			if errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "context canceled") {
				res.Interrupted = true
				res.Answer = "(本轮已中断)"
				return res
			}
			res.Answer = fmt.Sprintf("(模型调用失败: %v)", err)
			res.Failed = true
			return res
		}
		res.TokensIn += gen.Usage.Input
		res.TokensOut += gen.Usage.Output
		res.LastUsage = gen.Usage // 最近一轮(#39);下面的轮次会覆盖,最终是最后一轮
		// 打字机:正文已流完,进度行另起一行(否则黏在正文尾巴上)
		if sink != nil && gen.Text != "" {
			fmt.Fprintln(a.Out)
		}
		// usage 让"历史在膨胀"看得见:每轮的 in 都比上一轮大
		if a.Chrome != nil {
			a.Chrome.TurnStats(turn, a.MaxTurns, gen.Usage.Input, gen.Usage.Output)
		} else {
			fmt.Fprintf(a.Out, "  [turn %d/%d] in=%d out=%d\n", turn, a.MaxTurns, gen.Usage.Input, gen.Usage.Output)
		}

		// assistant 消息(text + tool_call)进历史
		am := llm.Message{Role: "assistant"}
		if gen.Text != "" {
			am.Blocks = append(am.Blocks, llm.Block{Type: llm.BlockText, Text: gen.Text})
		}
		for _, tc := range gen.ToolCalls {
			am.Blocks = append(am.Blocks, llm.Block{
				Type: llm.BlockToolCall, ID: tc.ID, Name: tc.Name, Input: tc.Input,
			})
		}
		*messages = append(*messages, am)
		if a.Events != nil {
			a.Events.Message(am) // 事件与历史同一条消息,原样内嵌
		}

		if len(gen.ToolCalls) == 0 { // 没有工具调用 → 模型认为答完
			if a.Events != nil {
				a.Events.TurnEnd(turn, gen.Usage)
			}
			res.Answer = gen.Text
			res.Streamed = sink != nil && gen.Text != ""
			if res.Answer == "" {
				res.Answer = "(模型没有返回文本)"
			}
			return res
		}

		um := llm.Message{Role: "user"}
		for _, tc := range gen.ToolCalls {
			// 计时只服务进度行展示(v2):nil Chrome 路径照样测,但渲染层不用,
			// 历史纯文本格式逐字节不变(评测口径)。
			if starter, ok := a.Chrome.(ToolStarter); ok {
				starter.ToolStarted(tc.Name, tc.Input)
			}
			if a.Progress != nil {
				a.Progress.ToolCalled(tc.Name, tc.Input) // #49:子代理工具摘要
			}
			start := time.Now()
			decision := PlanNone
			if a.PlanHook != nil && tc.Name == "todo" && !planPaused {
				planPaused = true
				var hookErr error
				decision, hookErr = a.PlanHook.OnPlanTodo(ctx, tc)
				if hookErr != nil {
					decision = PlanReject // hook 失败 fail-safe:绝不悄悄放行
				}
			}
			var output string
			var isErr bool
			if decision == PlanReject {
				output = "用户拒绝了计划,未执行。计划内容:\n" + planTodoText(tc.Input)
				isErr = true
			} else {
				output, isErr = a.Tools.Run(ctx, tc.Name, tc.Input)
			}
			duration := time.Since(start)
			preview := output
			if len(preview) > 60 {
				preview = textcut.Cut(preview, 60)
			}
			if a.Chrome != nil {
				if sink, ok := a.Chrome.(ToolOutputSink); ok {
					sink.ToolOutput(tc.Name, output)
				}
				a.Chrome.ToolCalled(tc.Name, tc.Input, preview, isErr, duration)
			} else {
				fmt.Fprintf(a.Out, "  [tool] %s(%v) → %q\n", tc.Name, tc.Input, preview)
			}
			um.Blocks = append(um.Blocks, llm.Block{
				Type: llm.BlockToolResult, ID: tc.ID, Text: output, IsError: isErr,
			})
		}
		*messages = append(*messages, um) // 所有 tool_result 同一条 user 消息
		if a.Events != nil {
			a.Events.Message(um)
			a.Events.TurnEnd(turn, gen.Usage)
		}
	}
	res.Answer = fmt.Sprintf("(撞到 %d 轮循环上限,强制停止)", a.MaxTurns)
	return res
}

// streamTurn 走 GenerateStream:TextDelta/ThinkingDelta 即时推给 sink,ToolCall/
// Usage 缓冲;Done 后折算成与 Generate 同形状的 Result 交回 loop。流中途失败
// (EventError)原样上抛,流式与非流式共享同一条错误路径(Ctrl-C 判定不变)。
func (a *Agent) streamTurn(ctx context.Context, infos []llm.ToolInfo, msgs []llm.Message, sink StreamSink) (llm.Result, error) {
	seq, err := a.Model.GenerateStream(ctx, a.System, infos, msgs, a.Opts)
	if err != nil {
		return llm.Result{}, err
	}
	var gen llm.Result
	sawDone := false
	for ev := range seq {
		switch ev.Kind {
		case llm.EventTextDelta:
			gen.Text += ev.Text
			sink.TextDelta(ev.Text)
		case llm.EventThinkingDelta:
			sink.ThinkingDelta(ev.Text)
		case llm.EventToolCall:
			gen.ToolCalls = append(gen.ToolCalls, ev.Call)
		case llm.EventUsage:
			gen.Usage = ev.Usage
		case llm.EventDone:
			sawDone = true
		case llm.EventError:
			return llm.Result{}, ev.Err
		}
	}
	if !sawDone {
		return llm.Result{}, fmt.Errorf("流式响应在 Done 事件前结束")
	}
	return gen, nil
}

// planTodoText 把 todo 入参摊成可读计划(#47):拒绝时作为 tool_result 回传,
// 让模型知道用户看到了什么、拒的是什么。
func planTodoText(input map[string]any) string {
	raw, _ := input["items"].([]any)
	var b strings.Builder
	for _, v := range raw {
		m, _ := v.(map[string]any)
		content, _ := m["content"].(string)
		status, _ := m["status"].(string)
		if content == "" {
			continue
		}
		box := " "
		if status == "done" {
			box = "x"
		}
		fmt.Fprintf(&b, "- [%s] %s\n", box, content)
	}
	return strings.TrimRight(b.String(), "\n")
}

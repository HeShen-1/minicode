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

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/textcut"
	"github.com/HeShen-1/minicode/internal/tools"
)

// RunResult 一次用户输入的完整执行结果。CLI 只用 Answer;评测(#12)要全部。
// Failed 标记模型调用失败(非取消):task 子代理(#22)据此向主循环回 is_error,
// "失败是世界新状态"——错误文本照旧回传,只是这次带错误标记。
// Streamed=true 表示终轮正文已经由 sink 流出(REPL 据此不重复打印 Answer);
// 失败/中断/无文本的回合状态文案未流过,恒为 false。
// TurnLimit=true 表示撞到 MaxTurns:最后一轮已停用工具让模型文字收尾,
// Answer 是收尾总结而非完成答复,任务可能未完成——调用方据此如实点名。
type RunResult struct {
	Answer      string
	Turns       int
	TokensIn    int       // 本问各模型轮次求和(会话累计口径不变)
	TokensOut   int       // 同上
	LastUsage   llm.Usage // 最近一次模型调用的 usage(#39):状态行 ctx 用它,不累积
	Interrupted bool
	Failed      bool
	Streamed    bool
	TurnLimit   bool
	// LoopDetected=true 表示触发重复工具调用检测(#61):最近 loopWindow 轮里
	// 同一「工具名 + 入参 + 输出」签名重复达到 loopThreshold 次,判定死循环并停止。
	// 历史以完整的 tool_result 收口;Answer 是兜底文案而非模型答复。
	LoopDetected bool
	// Compacted=true 表示本问中途发生过轮边界压缩(#62);只影响提示,不影响成败。
	Compacted bool
}

// (端口类型 EventSink/StreamSink/Chrome/ToolStarter/ToolOutputSink/ProgressSink
// 与 PlanDecision/PlanHook 拆在 sinks.go / plan.go——评审拆分:接口堆在 loop
// 前面会把 Run 挤出评测任务的读取窗口,loop 本体文件开门见山。)

type Agent struct {
	Model    llm.LanguageModel
	System   string
	Tools    *tools.Registry
	MaxTurns int            // 大于零时限制轮数(到顶的最后一轮停用工具、让模型收尾);零值不限轮
	Out      io.Writer      // 进度输出([turn]/[tool] 行);测试接 io.Discard
	Events   EventSink      // 会话事件流(t16);nil = 静默
	Opts     map[string]any // Generate 逃生舱参数(#18);nil = 全默认
	Chrome   Chrome         // 进度行渲染器(主题);nil = 历史纯文本
	PlanHook PlanHook       // plan 档 todo 审批暂停(#47);nil = 旧行为
	Progress ProgressSink   // 子代理过程上报(#49);nil = 只有最终报告
	// LoopDetection 重复工具调用检测开关(#61);缺省 true 由装配方显式置入
	// (零值 = 关,与 config 缺省相反,调用方必须从配置读)。
	LoopDetection bool
	// TurnCompactor 轮边界压缩(#62):每轮模型调用前按阈值检查历史,超阈值则
	// 摘要瘦身。接口长在消费方,history.MaybeCompactTurn 满足它;nil = 不压缩
	// (评测/测试路径行为不变)。流式紧凑提示经 a.Out,不走 sink。
	TurnCompactor TurnCompactor
}

// TurnCompactor 轮边界压缩口(#62):返回是否发生了压缩。
// 实现见 history.MaybeCompactTurn——摘要、事件、失败语义与对话边界同一套。
type TurnCompactor interface {
	CompactAtTurnStart(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer) bool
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
	ctx = a.retryContext(ctx) // 重试通知走这次调用的 ctx(#63)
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
	// #61:死循环兜底,窗口随本问生命周期;子代理走同一 loop,自然生效。
	loop := newLoopDetector(a.LoopDetection)
	// 无条件循环:出口只有三个——模型不再调工具(答完)、取消/失败、收尾轮到顶。
	// MaxTurns <= 0 = 不限轮(缺省),失控交给用户打断,与 Claude Code / OpenCode / pi 一致。
	for turn := 1; ; turn++ {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.Canceled) {
				res.Interrupted = true
				res.Answer = "(本轮已中断)"
			} else {
				res.Failed = true
				res.Answer = fmt.Sprintf("(模型调用失败: %v)", err)
			}
			return res
		}
		res.Turns = turn
		// #62:每轮模型调用前按阈值瘦身。轮边界是安全切点(历史以 tool_result
		// 收口),压缩后模型继续当前任务;失败由实现方兜住(保留原历史)。
		// 不触发时零输出、零事件,评测字节不变。
		if a.TurnCompactor != nil && turn > 1 {
			if a.TurnCompactor.CompactAtTurnStart(ctx, a.Model, messages, a.Out) {
				res.Compacted = true
			}
		}
		if a.Events != nil {
			a.Events.TurnStart(turn)
		}
		if a.Progress != nil {
			a.Progress.TurnStart(turn) // #49:子代理轮次进度
		}
		// 收尾轮(见 turnlimit.go):撤掉工具清单 + system prompt 追加收尾指令,
		// 模型这一轮只能用文字总结。只改本次调用的入参,a.System / a.Opts 不动。
		system, turnInfos := a.System, infos
		landing := a.landingTurn(turn)
		if landing {
			system, turnInfos = system+"\n\n"+landingPrompt, nil
		}
		var gen llm.Result
		var err error
		if sink == nil {
			gen, err = a.Model.Generate(ctx, system, turnInfos, *messages, a.Opts)
		} else {
			gen, err = a.streamTurn(ctx, system, turnInfos, *messages, sink)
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
		} else if a.MaxTurns > 0 {
			fmt.Fprintf(a.Out, "  [turn %d/%d] in=%d out=%d\n", turn, a.MaxTurns, gen.Usage.Input, gen.Usage.Output)
		} else {
			fmt.Fprintf(a.Out, "  [turn %d] in=%d out=%d\n", turn, gen.Usage.Input, gen.Usage.Output)
		}

		// assistant 消息(text + tool_call)进历史
		am := llm.Message{Role: "assistant"}
		if gen.Text != "" {
			am.Blocks = append(am.Blocks, llm.Block{Type: llm.BlockText, Text: gen.Text})
		}
		if !landing {
			// 收尾轮不执行工具:模型无视指令仍请求的调用也不进历史——
			// 否则历史以一条没有 tool_result 的悬空 tool_call 收口,下一问直接被 API 拒。
			for _, tc := range gen.ToolCalls {
				am.Blocks = append(am.Blocks, llm.Block{
					Type: llm.BlockToolCall, ID: tc.ID, Name: tc.Name, Input: tc.Input,
				})
			}
		}
		// 收尾轮模型只回了工具调用时(调用已丢弃)不留空消息:历史停在上一条
		// 完整的 tool_result,下一问照常发得出去。
		if !landing || len(am.Blocks) > 0 {
			*messages = append(*messages, am)
			if a.Events != nil {
				a.Events.Message(am) // 事件与历史同一条消息,原样内嵌
			}
		}

		if len(gen.ToolCalls) == 0 || landing { // 没有工具调用 → 模型认为答完
			if a.Events != nil {
				a.Events.TurnEnd(turn, gen.Usage)
			}
			res.Answer = gen.Text
			res.Streamed = sink != nil && gen.Text != ""
			switch {
			case landing:
				res.TurnLimit = true // 收尾总结 ≠ 任务完成:交给调用方如实点名
				if res.Answer == "" {
					res.Answer = noLandingText
				}
			case res.Answer == "":
				res.Answer = "(模型没有返回文本)"
			}
			return res
		}

		um := llm.Message{Role: "user"}
		outputs := make([]string, 0, len(gen.ToolCalls)) // #61 签名用:与 tool_result 一一对应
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
			var extra []llm.Block // 附属块(#64):read_file 读图时的 image 块
			if decision == PlanReject {
				output = "用户拒绝了计划,未执行。计划内容:\n" + planTodoText(tc.Input)
				isErr = true
			} else {
				var blocks []llm.Block
				blocks, isErr = a.Tools.RunBlocks(ctx, tc.Name, tc.Input)
				output = blocks[0].Text
				extra = blocks[1:]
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
			outputs = append(outputs, output)
			// 附属图块紧跟其后、同一 ID:适配器据此内嵌/挪位(#64)
			for _, eb := range extra {
				eb.ID = tc.ID
				um.Blocks = append(um.Blocks, eb)
			}
		}
		*messages = append(*messages, um) // 所有 tool_result 同一条 user 消息
		if a.Events != nil {
			a.Events.Message(um)
			a.Events.TurnEnd(turn, gen.Usage)
		}
		// #61:工具结果已入历史,切点安全;判定死循环则在本轮收口。
		if loop.observe(gen.ToolCalls, outputs) {
			res.Answer = loopDetectedAnswer
			res.LoopDetected = true
			return res
		}
	}
}

// streamTurn 走 GenerateStream:TextDelta/ThinkingDelta 即时推给 sink,ToolCall/
// Usage 缓冲;Done 后折算成与 Generate 同形状的 Result 交回 loop。流中途失败
// (EventError)原样上抛,流式与非流式共享同一条错误路径(Ctrl-C 判定不变)。
func (a *Agent) streamTurn(ctx context.Context, system string, infos []llm.ToolInfo, msgs []llm.Message, sink StreamSink) (llm.Result, error) {
	seq, err := a.Model.GenerateStream(ctx, system, infos, msgs, a.Opts)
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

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

	"github.com/HeShen-1/minicode/internal/llm"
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
	// Truncated=true 表示自动续写耗尽后模型输出仍撞 max_tokens / length 截断。
	Truncated bool
}

// (端口类型拆在 sinks.go / plan.go,执行与续写拆在 toolexec.go / continuation.go——
// 保持 (*Agent).Run 稳居第 85 行锚点之内。)

type Agent struct {
	Model         llm.LanguageModel
	System        string
	Tools         *tools.Registry
	MaxTurns      int            // 大于零时限制轮数(到顶的最后一轮停用工具、让模型收尾);零值不限轮
	Out           io.Writer      // 进度输出([turn]/[tool] 行);测试接 io.Discard
	Events        EventSink      // 会话事件流(t16);nil = 静默
	Opts          map[string]any // Generate 逃生舱参数(#18);nil = 全默认
	Chrome        Chrome         // 进度行渲染器(主题);nil = 历史纯文本
	PlanHook      PlanHook       // plan 档 todo 审批暂停(#47);nil = 旧行为
	Progress      ProgressSink   // 子代理过程上报(#49);nil = 只有最终报告
	LoopDetection bool           // 重复工具调用检测开关(#61);缺省 true 由装配方显式置入
	ParallelTools bool           // 读写分离并发执行只读/并发安全工具批次;缺省 true 由装配方显式置入
	TurnCompactor TurnCompactor  // 轮边界压缩(#62);支持 BudgetTurnCompactor 扩展
	Steering      SteeringSource // 轮边界用户中途纠偏源;nil = 关闭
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
	// 只在模型和摘要调用上传递累计器，工具启动的并发子代理自行记账。
	modelCtx := llm.WithUsageObserver(ctx, func(r llm.UsageRecord) {
		res.TokensIn += r.Usage.Input
		res.TokensOut += r.Usage.Output
	})
	nextKind := "main"
	// #47:plan 审批一个用户回合只弹一次(评审修复:此前声明在轮循环内,
	// 每个模型轮都重置——「继续只读」后模型再写 todo 会连环重弹模态)。
	planPaused := false
	// #61:死循环兜底,窗口随本问生命周期;子代理走同一 loop,自然生效。
	loop := newLoopDetector(a.LoopDetection)
	continuations := 0
	overflowRecoveries := 0
	var answerParts []string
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
		// 收尾轮(见 turnlimit.go):撤掉工具清单 + system prompt 追加收尾指令,
		// 模型这一轮只能用文字总结。只改本次调用的入参,a.System / a.Opts 不动。
		system, turnInfos := a.System, infos
		landing := a.landingTurn(turn)
		if landing {
			system, turnInfos = system+"\n\n"+landingPrompt, nil
		}
		// #62:每轮模型调用前按阈值(或真实 token 占比)瘦身。轮边界是安全切点
		// (历史以 tool_result 收口),先尝试廉价微压缩,仍超限再走摘要。
		// 不触发时零输出、零事件,评测字节不变。
		if a.TurnCompactor != nil && turn > 1 {
			if a.compactTurn(modelCtx, messages, system, turnInfos, res.LastUsage.Input, false) {
				res.Compacted = true
			}
		}
		if a.Events != nil {
			a.Events.TurnStart(turn)
		}
		if a.Progress != nil {
			a.Progress.TurnStart(turn) // #49:子代理轮次进度
		}
		var gen llm.Result
		var err error
		kind := nextKind
		nextKind = "main"
		for {
			if err = ctx.Err(); err != nil {
				break
			}
			model := llm.Accounted(a.Model, kind)
			if sink == nil {
				gen, err = model.Generate(modelCtx, system, turnInfos, *messages, a.Opts)
			} else {
				gen, err = a.streamTurn(modelCtx, model, system, turnInfos, *messages, sink)
			}
			// 上下文超窗自动兜底:强制压缩一次旧历史后立即重试本轮,不轻易把整问作废。
			if err != nil && overflowRecoveries < maxOverflowRecoveries && llm.IsContextOverflow(err) {
				if a.compactTurn(modelCtx, messages, system, turnInfos, res.LastUsage.Input, true) {
					overflowRecoveries++
					kind = "retry"
					res.Compacted = true
					continue
				}
			}
			break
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

		// assistant 消息(thinking + text + tool_call)进历史;thinking 排前以遵守协议顺序
		am := llm.Message{Role: "assistant"}
		for _, th := range gen.Thinking {
			am.Blocks = append(am.Blocks, llm.Block{
				Type: llm.BlockThinking, Text: th.Text, Signature: th.Signature,
			})
		}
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

		if len(gen.ToolCalls) == 0 || landing { // 没有工具调用 → 检查是否截断续写或答完
			if a.Events != nil {
				a.Events.TurnEnd(turn, gen.Usage)
			}
			// 输出因撞 max_tokens / length 被截断(且非收尾轮):自动发起续写,避免丢半截回答。
			if !landing && llm.IsMaxTokensStop(gen.StopReason) {
				if continuations < maxOutputContinuations && gen.Text != "" {
					continuations++
					nextKind = "continuation"
					answerParts = append(answerParts, gen.Text)
					contMsg := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: continuationPrompt}}}
					*messages = append(*messages, contMsg)
					if a.Events != nil {
						a.Events.Message(contMsg)
					}
					continue
				}
				res.Truncated = true
			}
			if len(answerParts) > 0 {
				if gen.Text != "" {
					answerParts = append(answerParts, gen.Text)
				}
				res.Answer = strings.Join(answerParts, "")
			} else {
				res.Answer = gen.Text
			}
			res.Streamed = sink != nil && res.Answer != ""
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

		um, outputs, allErr := a.executeTools(ctx, gen.ToolCalls, &planPaused)
		// #61:检测死循环与连续失败;未达硬停阈值前注入一次软反思提示,不直接一刀切。
		hardStop, softNudge := loop.observeDetailed(gen.ToolCalls, outputs, allErr)
		if !hardStop && softNudge != "" {
			um.Blocks = append(um.Blocks, llm.Block{Type: llm.BlockText, Text: softNudge})
		}
		// 轮边界用户中途纠偏:拼进同一条 user 消息末尾,遵守 user/assistant 交替契约。
		if !hardStop && a.Steering != nil {
			if steered := formatSteeringBlocks(a.Steering.DrainSteering()); len(steered) > 0 {
				um.Blocks = append(um.Blocks, steered...)
			}
		}
		*messages = append(*messages, um) // 所有 tool_result(及反思/纠偏文本)同一条 user 消息
		if a.Events != nil {
			a.Events.Message(um)
			a.Events.TurnEnd(turn, gen.Usage)
		}
		// #61:工具结果已入历史,切点安全;判定死循环则在本轮收口。
		if hardStop {
			res.Answer = loopDetectedAnswer
			res.LoopDetected = true
			return res
		}
	}
}

// streamTurn 走 GenerateStream:TextDelta/ThinkingDelta 即时推给 sink,ToolCall/
// Usage 缓冲;Done 后折算成与 Generate 同形状的 Result 交回 loop。流中途失败
// (EventError)原样上抛,流式与非流式共享同一条错误路径(Ctrl-C 判定不变)。
func (a *Agent) streamTurn(ctx context.Context, model llm.LanguageModel, system string, infos []llm.ToolInfo, msgs []llm.Message, sink StreamSink) (llm.Result, error) {
	seq, err := model.GenerateStream(ctx, system, infos, msgs, a.Opts)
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
		case llm.EventThinking:
			gen.Thinking = append(gen.Thinking, ev.Thinking)
		case llm.EventToolCall:
			gen.ToolCalls = append(gen.ToolCalls, ev.Call)
		case llm.EventUsage:
			gen.Usage = ev.Usage
		case llm.EventDone:
			gen.StopReason = ev.StopReason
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

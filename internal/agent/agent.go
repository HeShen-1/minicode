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

	"github.com/HeShen-1/mini-agent/internal/config"
	"github.com/HeShen-1/mini-agent/internal/llm"
	"github.com/HeShen-1/mini-agent/internal/tools"
)

// RunResult 一次用户输入的完整执行结果。CLI 只用 Answer;评测(#12)要全部。
// Failed 标记模型调用失败(非取消):task 子代理(#22)据此向主循环回 is_error,
// "失败是世界新状态"——错误文本照旧回传,只是这次带错误标记。
type RunResult struct {
	Answer      string
	Turns       int
	TokensIn    int
	TokensOut   int
	Interrupted bool
	Failed      bool
}

// EventSink 会话事件流出口(#16):agent 在 loop 里发射 turn/消息事件,
// 落盘由 internal/sessions 实现;nil = 不记录(评测路径)。
// 接口长在消费方(agent),sessions.Recorder 天然满足它。
type EventSink interface {
	TurnStart(turn int)
	Message(m llm.Message)
	TurnEnd(turn int, usage llm.Usage)
}

type Agent struct {
	Model    llm.LanguageModel
	System   string
	Tools    *tools.Registry
	MaxTurns int
	Out      io.Writer      // 进度输出([turn]/[tool] 行);测试接 io.Discard
	Events   EventSink      // 会话事件流(t16);nil = 静默
	Opts     map[string]any // Generate 逃生舱参数(#18);nil = 全默认
}

// Run 处理一轮用户输入,就地扩展 messages(历史跨轮保留,模型唯一的记忆)。
func (a *Agent) Run(ctx context.Context, messages *[]llm.Message) RunResult {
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
	for turn := 1; turn <= a.MaxTurns; turn++ {
		res.Turns = turn
		if a.Events != nil {
			a.Events.TurnStart(turn)
		}
		gen, err := a.Model.Generate(ctx, a.System, infos, *messages, a.Opts)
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
		// usage 让"历史在膨胀"看得见:每轮的 in 都比上一轮大
		fmt.Fprintf(a.Out, "  [turn %d/%d] in=%d out=%d\n", turn, a.MaxTurns, gen.Usage.Input, gen.Usage.Output)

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
			if res.Answer == "" {
				res.Answer = "(模型没有返回文本)"
			}
			return res
		}

		um := llm.Message{Role: "user"}
		for _, tc := range gen.ToolCalls {
			output, isErr := a.Tools.Run(ctx, tc.Name, tc.Input)
			preview := output
			if len(preview) > 60 {
				preview = preview[:60]
			}
			fmt.Fprintf(a.Out, "  [tool] %s(%v) → %q\n", tc.Name, tc.Input, preview)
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

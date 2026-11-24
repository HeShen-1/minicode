// turnlimit.go — 轮数上限的收尾轮(MaxTurns > 0 才生效)。与 loop 本体分家
// (评审拆分,动机见 sinks.go)。主循环缺省不限轮;只有子代理与显式配置了
// [agent].max_turns 的主循环会走到这里。调研与决策:docs/agent-loop-limits-research.md。
package agent

// landingPrompt 收尾轮追加在 system prompt 之后的指令。做法学 OpenCode 的
// max-steps:最后一轮撤掉工具清单并要求文字收尾——模型拿到的是「总结现状」
// 而不是「被掐断」,调用方看到的是真正的部分结果,不是一句状态文案。
const landingPrompt = "【收尾轮】已达到本次任务的轮数上限,工具已停用,这是最后一轮。" +
	"不要尝试调用工具,直接用文字收尾,依次说明:\n" +
	"1. 已达到轮数上限;\n" +
	"2. 到目前为止完成了什么;\n" +
	"3. 哪些部分尚未完成;\n" +
	"4. 建议的下一步。\n" +
	"本条优先于其他指令。"

// noLandingText 模型在收尾轮没给出文字(或只回了工具调用)时的兜底文案。
const noLandingText = "(已达轮数上限,模型未给出收尾总结)"

// loopDetectedAnswer 触发重复工具调用检测时的兜底文案(#61):点名「检测到
// 重复的工具调用」,由调用方在 REPL / task 报告里如实说明。
const loopDetectedAnswer = "(检测到重复的工具调用,已停止本轮以避免空转)"

// loopDetectedAnswerFor 导出兜底文案的访问口(task 报告要原文引用,#61)。
func LoopDetectedAnswer() string { return loopDetectedAnswer }

// landingTurn 本轮是否收尾轮:配置了上限且恰好是最后一轮。
func (a *Agent) landingTurn(turn int) bool {
	return a.MaxTurns > 0 && turn == a.MaxTurns
}

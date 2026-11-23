// sinks.go — agent 的对外端口类型(评审拆分:Run 被 #47/#49 加的类型挤到
// 114 行,评测 self_knowledge 任务只读 agent.go 前 90 行找外层函数,结构性地
// 找不到目标。接口定义与 loop 本体分家,agent.go 保持「结构注释 + Run」开门见山)。
package agent

import (
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
)

// EventSink 会话事件流出口(#16):agent 在 loop 里发射 turn/消息事件,
// 落盘由 internal/sessions 实现;nil = 不记录(评测路径)。
// 接口长在消费方(agent),sessions.Recorder 天然满足它。
type EventSink interface {
	TurnStart(turn int)
	Message(m llm.Message)
	TurnEnd(turn int, usage llm.Usage)
}

// StreamSink 流式渲染口(#23,REPL 打字机):TextDelta 正文增量、ThinkingDelta
// 思考增量(渲染层决定占位)。nil = 非流式路径(评测行为不变),Run 内部走 Generate。
type StreamSink interface {
	TextDelta(string)
	ThinkingDelta(string)
}

// Chrome 进度行外观口(主题系统):nil = 历史纯文本格式(评测/测试口径不动);
// REPL 注入主题渲染器,工具/回合行按主题着色。接口长在消费方(agent),
// 与 EventSink/StreamSink 同款约定:agent 不感知主题,只感知"谁替我画进度行"。
type Chrome interface {
	// ToolCalled 收到工具名、入参、结果预览,以及执行结果成败与耗时(v2 工具行)。
	// isErr/duration 由 agent 测量后透传,渲染层决定是否展示;nil Chrome 的旧纯文本
	// 路径完全不碰这两个值,历史输出逐字节不变。
	ToolCalled(name string, input map[string]any, preview string, isErr bool, duration time.Duration)
	TurnStats(turn, max, in, out int)
}

// ToolStarter 可选扩展(v3):工具开始执行前落一条运行行。只实现 Chrome
// 的旧渲染器不受影响;agent 用类型断言探测。
type ToolStarter interface {
	ToolStarted(name string, input map[string]any)
}

// ToolOutputSink 可选扩展(v3):把完整工具输出交给渲染层(展开明细用),
// ToolCalled 仍只拿 60 字预览——旧接口与旧字节契约不动。
type ToolOutputSink interface {
	ToolOutput(name, output string)
}

// RetrySink 可选扩展(#63):模型调用因瞬时错误重试时落一行提示。agent 用类型
// 断言探测;不实现它的渲染器走 a.Out 的纯文本行(与 [turn] 行同出口)。
type RetrySink interface {
	Retrying(n llm.RetryNotice)
}

// ProgressSink 子代理过程上报口(#49):task 子代理把每轮/每工具的关键节点
// 推给主会话做嵌套进度块。nil = 旧行为(只有最终报告),评测字节不变。
// 接口长在消费方(agent),实现在 task 包。
type ProgressSink interface {
	TurnStart(turn int)
	ToolCalled(name string, input map[string]any)
}

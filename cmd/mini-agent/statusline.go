// REPL 状态行(#24):回合结束与启动时刷一行底部状态,
//
//	model | profile | 权限档位 | 会话累计 in/out tokens | turn n/N
//
// 渲染是纯函数(statusState → string),是测试缝;往终端写只有薄薄一层。
// token 口径只认 input+output(#4):各轮 RunResult 的 TokensIn/TokensOut 会话内累加,
// 其余 usage 字段(缓存类)一律不进数。turn n 是当前/上一问的 loop 轮次 ——
// 与回合日志 [turn n/20] 同一个数字、同一语义(#25);N 是单轮循环上限(config.MaxTurns)。
//
// 样式走 lipgloss v2:恒渲染 faint + 深灰的暗色行;打印经 colorprofile.Writer
// 自动降级——非 TTY(管道/评测/测试)拿到纯文本,真终端才有暗色。
// 依赖说明:#24 立票时写的是 github.com/charmbracelet/lipgloss/v2,
// 该模块 v2 系已迁到 charm.land(github 路径只剩 beta tag),按现地址引入。
package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/mini-agent/internal/agent"
	"github.com/HeShen-1/mini-agent/internal/permission"
)

// 状态行样式:标签与分隔线暗淡(faint),值深灰(256 色 243)——暗色行不抢正文。
var (
	statusDimStyle   = lipgloss.NewStyle().Faint(true)
	statusValueStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
)

// statusState 是状态行的全部输入(纯数据)。
type statusState struct {
	Model     string          // provider 选出的模型 id
	Profile   string          // 当前 prompt profile(config)
	Mode      permission.Mode // 当前权限档位(Shift+Tab 热切)
	TokensIn  int             // 会话累计输入 tokens(input 口径,#4)
	TokensOut int             // 会话累计输出 tokens(output 口径)
	Turn      int             // 当前/上一问的 loop 轮次(与回合日志 [turn n/20] 同口径,#25)
	MaxTurns  int             // 单轮循环上限(config.MaxTurns)
}

// foldRun 把一轮结果折进状态行(#25):token 是会话累计(input+output 口径,#4),
// 各轮 RunResult 累加;turn 只保留当前/上一问的 loop 轮次 —— 与回合日志
// [turn n/20] 同一个数字、同一语义,状态行里恰好一个 turn 口径。
func foldRun(s *statusState, res agent.RunResult) {
	s.TokensIn += res.TokensIn
	s.TokensOut += res.TokensOut
	s.Turn = res.Turns
}

// resetSessionCounters /new 的计数归零(#25):token 与 turn 一起回 0,
// 状态行立即体现新会话的起点。
func resetSessionCounters(s *statusState) {
	s.TokensIn, s.TokensOut, s.Turn = 0, 0, 0
}

// renderStatusLine 纯渲染:state → 样式化字符串。测试缝,不碰终端。
func renderStatusLine(s statusState) string {
	dim := statusDimStyle.Render
	val := statusValueStyle.Render
	segs := []string{
		val(s.Model),
		val(s.Profile),
		val(string(s.Mode)),
		dim("in ") + val(strconv.Itoa(s.TokensIn)) + dim(" out ") + val(strconv.Itoa(s.TokensOut)),
		dim("turn ") + val(strconv.Itoa(s.Turn)) + dim("/") + val(strconv.Itoa(s.MaxTurns)),
	}
	return dim(strings.Join(segs, " | "))
}

// statusOut 是状态行的唯一写出口:默认接 lipgloss.Writer(经 colorprofile
// 按终端能力自动降级)。测试缝:REPL 内部状态变化(如 /new 归零,#25)要
// "立即体现",测试据此把它换成一个可观察的 buffer。
var statusOut io.Writer = lipgloss.Writer

// printStatus 把状态行写到 statusOut(默认经 lipgloss.Writer 自动按终端能力降级)。
func printStatus(s statusState) {
	fmt.Fprint(statusOut, renderStatusLine(s)+"\n")
}

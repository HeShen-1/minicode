// REPL 状态行(#24 + 主题系统):回合结束与启动时刷一行底部状态,
//
//	model | profile | 权限档位 | 会话累计 in/out tokens | turn n/N
//
// 段序、分隔符、两级颜色全部来自当前主题(theme.Theme);plain 主题
// 用 SGR 2 faint 标签 + 256 色 243 值,与主题系统引入前逐字节一致。
// 渲染是纯函数(statusState → string),是测试缝;往终端写只有薄薄一层。
// token 口径只认 input+output(#4):各轮 RunResult 的 TokensIn/TokensOut 会话内累加,
// 其余 usage 字段(缓存类)一律不进数。turn n 是当前/上一问的 loop 轮次 —— 与
// 回合日志 [turn n/20] 同一个数字、同一语义(#25);N 是单轮循环上限(config.MaxTurns)。
//
// 打印经 colorprofile.Writer(lipgloss.Writer)自动降级——非 TTY(管道/评测/测试)
// 拿到纯文本,真终端才有颜色。/theme 热切时调 SetStatusTheme 换装。
package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
)

// statusTheme 是 REPL 当前主题(包级单点:状态行、提示词、横幅、/theme 热切共用)。
// 默认 plain:不设置主题时,一切输出与主题系统引入前一致。
var statusTheme = theme.Plain()

// SetStatusTheme 热切主题(/theme);下一次渲染即生效。
func SetStatusTheme(t theme.Theme) { statusTheme = t }

// statusState 是状态行的全部输入(纯数据)。
type statusState struct {
	Model     string          // provider 选出的模型 id
	Profile   string          // 当前 prompt profile(config)
	Mode      permission.Mode // 当前权限档位(Shift+Tab 热切)
	TokensIn  int             // 会话累计输入 tokens(input 口径,#4)
	TokensOut int             // 会话累计输出 tokens(output 口径)
	Turn      int             // 当前/上一问的 loop 轮次(与回合日志同口径,#25)
	MaxTurns  int             // 单轮循环上限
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
// 段序与颜色取自 statusTheme;标签/值两级 = 主题的 label/value 色。
func renderStatusLine(s statusState) string {
	t := statusTheme
	label := lipgloss.NewStyle()
	if t.FaintAttr {
		label = label.Faint(true) // plain 兼容:历史行为是 SGR 2 属性而非颜色
	} else if t.StatusLabelColor != "" {
		label = label.Foreground(lipgloss.Color(t.StatusLabelColor))
	}
	var value lipgloss.Style
	if t.StatusValueColor != "" {
		value = lipgloss.NewStyle().Foreground(lipgloss.Color(t.StatusValueColor))
	} else {
		value = lipgloss.NewStyle()
	}
	dim, val := label.Render, value.Render

	seg := func(name string) string {
		switch name {
		case "model":
			return val(s.Model)
		case "profile":
			return val(s.Profile)
		case "mode":
			return val(string(s.Mode))
		case "tokens":
			return dim("in ") + val(strconv.Itoa(s.TokensIn)) + dim(" out ") + val(strconv.Itoa(s.TokensOut))
		default: // turn
			return dim("turn ") + val(strconv.Itoa(s.Turn)) + dim("/") + val(strconv.Itoa(s.MaxTurns))
		}
	}
	segs := make([]string, 0, len(t.StatusSegments))
	for _, name := range t.StatusSegments {
		segs = append(segs, seg(name))
	}
	return label.Render(strings.Join(segs, t.StatusSep))
}

// statusOut 是状态行的唯一写出口:默认接 lipgloss.Writer(经 colorprofile
// 按终端能力自动降级)。测试缝:REPL 内部状态变化(如 /new 归零,#25)要
// "立即体现",测试据此把它换成一个可观察的 buffer。
var statusOut io.Writer = lipgloss.Writer

// printStatus 把状态行写到 statusOut(默认经 lipgloss.Writer 自动按终端能力降级)。
func printStatus(s statusState) {
	fmt.Fprint(statusOut, renderStatusLine(s)+"\n")
}

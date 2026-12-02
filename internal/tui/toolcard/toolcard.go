// Package toolcard 是工具卡组件(#88,规格 #87;组件约定见 ADR-0001)。
//
// 工具卡是一次工具调用在对话流里的展示单元:一行标题,加可展开的明细。
// 组件只负责「算行」——给定环境输入(Config)与一次工具调用的展示事实
// (State),产出标题行(等待确认 / 未执行 / 运行中 / 完成行,有明细时带展开
// 箭头)与明细;不持状态、不读全局、不做 IO、不加锁,也不知道谁把自己画上屏。
// 块 ID 寻址、transcript 推送、文件快照,以及「是否拒绝」「命令是否失败」的
// 判定(它们决定的是状态而非渲染)都留在宿主(cmd/minicode 的 toolView)。
//
// 本刀(#88)从宿主原样搬出,行为逐字节不变(#87);之后的卡片化功能(命令尾盒 /
// 行内 diff / 探索归组)直接长在这里,不再往宿主的超长文件里叠。
package toolcard

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/tui"
)

// Title 工具卡标题行 = 主题完成行 + 可展开箭头。分支顺序(#65 生命周期,#87):
// 等待确认 → 未执行 → 运行中 → 完成行;拒绝排在耗时之前——Duration == 0 的
// 拒绝态也画成拒绝行,不是运行行。只有真有明细才带箭头(▸ 可展开 / ▾ 已
// 展开)。不按宽度截断(#34):原文整块存下,由 transcript 按显示宽度折行,
// 超宽也能回看全量。
func Title(cfg Config, st State) string {
	switch {
	case st.Awaiting:
		return cfg.Theme.RenderToolWaiting(st.Name, tui.LinkInput(st.Input, cfg.LinkBase, cfg.Links))
	case st.Denied:
		return cfg.Theme.RenderToolDenied(st.Name, tui.LinkInput(st.Input, cfg.LinkBase, cfg.Links),
			tui.LinkifyPaths(st.Preview, cfg.LinkBase, cfg.Links))
	case st.Duration == 0 && st.CommandTail:
		line := cfg.Theme.RenderToolRunningElapsed(st.Name, tui.LinkInput(st.Input, cfg.LinkBase, cfg.Links), st.Preview, st.RunningElapsed)
		return cfg.Theme.DecorateToolRow(line, !st.TailCollapsed)
	case st.Duration == 0:
		return cfg.Theme.RenderToolRunning(st.Name, tui.LinkInput(st.Input, cfg.LinkBase, cfg.Links))
	}
	line := DoneLine(cfg, st)
	if HasDetails(st) {
		line = cfg.Theme.DecorateToolRow(line, st.Expanded)
	}
	return line
}

// DoneLine 完成行,不带箭头:宿主把它存进历史记录,明细被淘汰时用它收回
// 行尾箭头,避免「有箭头打不开」。Title 的完成分支 = DoneLine + 箭头。
func DoneLine(cfg Config, st State) string {
	th, stats := cfg.Theme, st.DiffStats
	summary := ""
	if th.Name != "plain" && st.Duration > 0 && !st.IsErr && !st.Denied &&
		stats.CountsKnown && (stats.Added > 0 || stats.Removed > 0) {
		// #98:汇总经 DoneLine,历史淘汰收回箭头时也保留。
		add := lipgloss.NewStyle().Foreground(lipgloss.Color(th.DiffAdd)).Render(fmt.Sprintf("+%d", stats.Added))
		del := lipgloss.NewStyle().Foreground(lipgloss.Color(th.DiffDel)).Render(fmt.Sprintf("-%d", stats.Removed))
		summary = add + " " + del
	}
	return th.RenderToolLineWithSummary(st.Name, tui.LinkInput(st.Input, cfg.LinkBase, cfg.Links),
		tui.LinkifyPaths(preview(st), cfg.LinkBase, cfg.Links), st.IsErr, st.Duration, summary)
}

// StreamingTitle 流式改写运行中的标题行时用的行(#48):宿主按块 ID 就地更新,
// 不碰绝对行号;chunk 是最新一段输出,不做链接化(只有入参链接化)。
// 没有耗时,模板尾部的分隔符由主题在渲染时一并收掉(#85)。
func StreamingTitle(cfg Config, name string, input map[string]any, chunk string) string {
	return cfg.Theme.RenderToolLine(name, tui.LinkInput(input, cfg.LinkBase, cfg.Links), chunk, false, 0)
}

// HasDetails 报告是否有可展开的明细,只有真有明细才挂箭头 / 进历史。
// write/edit:失败 / 拒绝 → 没有(文件没变,不提供会误导的 diff);旧快照
// 不可信 → 有(降级说明本身也是可展开明细);否则按新旧文本是否不同判定。
// 其余工具:完整输出去空白后非空。
func HasDetails(st State) bool {
	if st.Name == "write_file" || st.Name == "edit_file" {
		if st.IsErr {
			return false
		}
		if !diffReady(st.Diff) {
			return true
		}
		return st.Diff.Old != st.Diff.New
	}
	return strings.TrimSpace(st.Output) != ""
}

// preview 只给工具卡的完成行用(#65 组合):run_command 的结果首行 "[exit N]"
// 只是状态,真实输出在后面。把第一条非空输出行接到状态后面,让完成行自带
// 电脑实际说的话,而不是模型转述;空输出 / 拒绝文案原样。
// 只在 TTY 工具卡的渲染边界调用——主题层的 prettyTool 保持 firstLine 口径,
// 显式主题的管道文本逐字节不变。
func preview(st State) string {
	if st.Name != "run_command" {
		return st.Preview
	}
	head, tail, ok := strings.Cut(st.Preview, "\n")
	if st.CommandTail && strings.HasPrefix(head, "[exit ") {
		return strings.Trim(head, "[]")
	}
	if !ok {
		return st.Preview
	}
	head = strings.Trim(head, "[]")
	for _, line := range strings.Split(tail, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return head + " · " + line
		}
	}
	return head
}

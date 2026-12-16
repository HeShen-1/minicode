package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/permission"
)

func (m *Model) currentMode() permission.Mode {
	if m.cfg.Gate != nil {
		return m.cfg.Gate.Mode()
	}
	return m.cfg.Mode
}

// View 渲染底部受控区，严格按实际行数对 m.height 做硬预算，严禁启用 AltScreen 或鼠标接管。
// 紧凑空间下的垂直保留优先级：审批目标+选项 > 底部状态与快捷键栏 > 输入框/排队条 > 细分隔线 > 补全候选 > 运行中工具 > 流式尾部。
func (m *Model) View() tea.View {
	if m.quitting {
		v := tea.NewView("")
		v.AltScreen = false
		v.MouseMode = tea.MouseModeNone
		return v
	}
	budget := max(1, m.height)
	used := 0

	var (
		focusBlock        string
		dividerLine       string
		bottomDividerLine string
		attachLine        string
		queuedLine        string
		pickerBlock       string
		bottomBar         string
		toolBlock         string
		thinkBlock        string
		streamBlock       string
		aboveGap          bool
		cursorOffset      int
		hasInput          bool
	)

	// 1) 最高优先级：单焦点交互区（审批条或输入框）
	if m.focus == focusApproval && m.approval != nil {
		reserve := 0
		if budget >= 2 {
			reserve = 1
		}
		if budget >= 6 {
			reserve = 2
		}
		focusBlock = RenderApprovalBar(m.approval, m.width, max(1, budget-reserve), m.pal, m.msg)
		used += lineCount(focusBlock)
	} else {
		hasInput = true
		focusBlock = m.input.View()
		if lineCount(focusBlock) > budget {
			focusBlock = tailLines(focusBlock, budget)
		}
		used += lineCount(focusBlock)
	}

	// 2) 次优先级：合并后的单行底部状态 + 快捷键栏
	if used < budget {
		bottomBar = m.renderBottomBar()
		used++
	}

	// 3) 排队中或溢出的后续提问指示（单行）及待发送图片附件条（单行）
	if hasInput && used < budget {
		if summary := strings.TrimSpace(SanitizeInline(m.queuedPrompt)); summary != "" {
			queuedLine = m.pal.Muted.Render(FitWidth("▸ "+fmt.Sprintf(m.msg.QueuedPrefixFmt, summary), m.width))
			used++
		} else if summary := strings.TrimSpace(SanitizeInline(m.retainedDraft)); summary != "" {
			text := "▸ " + fmt.Sprintf(m.msg.QueueRestoreOverflow, summary)
			queuedLine = m.pal.Muted.Render(FitWidth(text, m.width))
			used++
		}
	}
	if hasInput && used < budget && m.attach.hasStrip() {
		attachLine = m.renderAttachStrip()
		if attachLine != "" {
			used++
		}
	}

	// 4) 上下细水平分隔线：将原生 scrollback 对话流、输入框与底部状态栏清晰隔开；
	// 高度不足（<6 行）时优先省去底部细线，确保 View() 严守 m.height 硬预算。
	if used < budget {
		dividerLine = m.pal.Gutter.Render(strings.Repeat("─", max(1, m.width)))
		used++
	}
	if hasInput && budget >= 6 && used < budget {
		bottomDividerLine = m.pal.Gutter.Render(strings.Repeat("─", max(1, m.width)))
		used++
	}

	// 5) 交互选项选择器、@file 补全或斜杠命令菜单（渲染在顶部分隔线上方，绝不抢占审批焦点）
	// 非审批模式下按与贴底布局一致的可用高度预算裁剪 picker，确保 40×8 / 40×10 短屏在
	// 空闲、打开选择器、0 匹配、关闭四态下 View 总高严格恒定、输入行零跳动（P1-2）。
	pickerBudget := m.pickerAvailableBudget(used)
	if hasInput && pickerBudget > 0 {
		switch {
		case m.optionPickerVisible():
			pickerBlock = m.optionPicker.render(m.width, pickerBudget, m.pal, m.msg)
		case m.atPickerVisible():
			pickerBlock = m.atPicker.render(m.width, pickerBudget, m.pal)
		case m.slashSuggestionsVisible():
			pickerBlock = m.slashPicker.render(m.input.Value(), m.width, pickerBudget, m.pal, m.msg)
		}
		if pickerBlock != "" {
			used += lineCount(pickerBlock)
		}
	}

	// 6) 若存在活跃思考/流式正文/工具输出且剩余垂直空间充裕，在顶部分隔线上方留 1 行呼吸空行。
	hasAbove := len(m.activeToolOrder) > 0 || (m.running && (m.thinking.active || len(m.streamOrder) > 0))
	if hasAbove && dividerLine != "" && budget-used >= 3 {
		aboveGap = true
		used++
	}

	// 7) 运行中工具行（受剩余垂直预算硬截断）
	if len(m.activeToolOrder) > 0 && used < budget {
		toolBudget := min(budget-used, maxActiveToolsVisible+1)
		toolBlock = m.renderActiveTools(toolBudget)
		if toolBlock != "" {
			used += lineCount(toolBlock)
		}
	}

	// 8) 最低优先级：活跃思考预览（<= 4 行）与流式正文尾部（严格受 budget-used 限制）
	if m.running && m.thinking.active && used < budget {
		thinkLimit := min(maxThinkingPreviewLines, budget-used)
		thinkBlock = m.renderThinkingPreview(thinkLimit)
		if thinkBlock != "" {
			used += lineCount(thinkBlock)
		}
	}
	if m.running && len(m.streamOrder) > 0 && used < budget {
		streamLimit := min(8, budget-used)
		streamBlock = m.renderStreamTail(streamLimit)
		if streamBlock != "" {
			used += lineCount(streamBlock)
		}
	}

	var aboveSections []string
	if thinkBlock != "" {
		aboveSections = append(aboveSections, thinkBlock)
	}
	if streamBlock != "" {
		aboveSections = append(aboveSections, streamBlock)
	}
	if toolBlock != "" {
		aboveSections = append(aboveSections, toolBlock)
	}
	if aboveGap && len(aboveSections) > 0 {
		aboveSections = append(aboveSections, "")
	}

	var composerSections []string
	if dividerLine != "" {
		composerSections = append(composerSections, dividerLine)
	}
	if attachLine != "" {
		composerSections = append(composerSections, attachLine)
	}
	composerCursorOffset := countViewLines(composerSections)
	if focusBlock != "" {
		composerSections = append(composerSections, focusBlock)
	}
	if queuedLine != "" {
		composerSections = append(composerSections, queuedLine)
	}
	if bottomDividerLine != "" {
		composerSections = append(composerSections, bottomDividerLine)
	}
	if bottomBar != "" {
		composerSections = append(composerSections, bottomBar)
	}

	// 主屏底部贴底布局：空闲/启动且未满屏时在 picker/输入区上方填充动态空白，使输入区与状态栏稳固贴底不动；
	// 活跃回合运行期（m.running）暂停填充，确保流式输出紧跟 prompt 且缩窗时绝不把实时尾部重复刷进 scrollback。
	realUsed := countViewLines(aboveSections) + lineCount(pickerBlock) + countViewLines(composerSections)
	filler := 0
	if !m.running && !m.committedSaturated && m.height >= 6 && realUsed <= m.dockTargetTotal() {
		// 大屏（>=12 行）预留 1 行余量保护顶部启动头；短屏（6–11 行）对齐 m.height 底部，
		// 配合 pickerAvailableBudget 让空闲/开选择器/0 匹配/关闭四态输入行严格恒定（P1-2）。
		targetTotal := m.dockTargetTotal()
		onScreenCommitted := max(0, m.committedLines-m.viewScrolledAbove)
		if overflow := onScreenCommitted + realUsed - targetTotal; overflow > 0 {
			m.viewScrolledAbove += min(onScreenCommitted, overflow)
			onScreenCommitted = max(0, m.committedLines-m.viewScrolledAbove)
		}
		maxFiller := max(0, targetTotal-realUsed)
		filler = targetTotal - onScreenCommitted - realUsed
		if filler < 0 {
			filler = 0
		}
		if filler > maxFiller {
			filler = maxFiller
		}
	}
	m.lastFillerLines = filler

	// Bubble Tea v2 insertAbove 写完行后把物理光标留在 View 顶部 (0,0)，若 View 字节完全相同
	// 则 flushLocked 提前跳过 MoveTo；通过与色彩配置无关的不可见尾随空格翻转（Ascii/ANSI256/TrueColor 均生效）
	// 迫使仅重定位光标而不闪烁重绘。
	fillerSection := ""
	if filler > 0 {
		fillerSection = strings.Repeat("\n", filler-1)
	}
	if hasInput && m.cursorSyncFlip {
		switch {
		case bottomBar != "" && ansi.StringWidth(bottomBar) < m.width:
			composerSections[len(composerSections)-1] = bottomBar + " "
		case filler > 0:
			fillerSection += " "
		case bottomBar != "":
			composerSections[len(composerSections)-1] = bottomBar + "\x1b[0m"
		}
	}

	sections := make([]string, 0, len(aboveSections)+2+len(composerSections))
	sections = append(sections, aboveSections...)
	if filler > 0 {
		sections = append(sections, fillerSection)
	}
	if pickerBlock != "" {
		sections = append(sections, pickerBlock)
	}
	cursorOffset = countViewLines(sections) + composerCursorOffset
	sections = append(sections, composerSections...)

	var cursor *tea.Cursor
	if hasInput && !m.optionPickerVisible() {
		if c := m.input.Cursor(); c != nil {
			c.Y += cursorOffset
			cursor = c
		}
	}

	v := tea.NewView(strings.Join(sections, "\n"))
	v.AltScreen = false
	v.MouseMode = tea.MouseModeNone
	v.Cursor = cursor
	return v
}

func (m *Model) renderActiveTools(limit int) string {
	if limit <= 0 || len(m.activeToolOrder) == 0 {
		return ""
	}
	total := len(m.activeToolOrder)
	shown := min(total, min(maxActiveToolsVisible, limit))
	extra := total - shown
	if extra > 0 && shown >= limit && limit > 1 {
		shown = limit - 1
		extra = total - shown
	}
	spin := m.pal.Warn.Render(m.spinner.View())
	lines := make([]string, 0, limit)
	for i := 0; i < shown; i++ {
		t := m.activeTools[m.activeToolOrder[i]]
		line := spin + " " + m.pal.Heading.Render(ToolDisplayName(t.Name))
		if t.Progress != "" {
			line += " " + m.pal.Muted.Render(t.Progress)
		}
		lines = append(lines, FitWidth(line, m.width))
	}
	if extra > 0 && len(lines) < limit {
		lines = append(lines, m.pal.Muted.Render(FitWidth(fmt.Sprintf(m.msg.MoreRunningFmt, extra), m.width)))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderThinkingPreview(maxLines int) string {
	if maxLines <= 0 || !m.thinking.active {
		return ""
	}
	elapsed := m.nowTime().Sub(m.thinking.startedAt)
	headText := "▸ " + fmt.Sprintf(m.msg.ThinkingLiveFmt, formatThinkingDuration(elapsed))
	lines := []string{m.pal.Muted.Render(FitWidth(headText, m.width))}
	if maxLines == 1 {
		return lines[0]
	}

	clean := strings.TrimSpace(SanitizeBlock(m.thinking.buf.String()))
	if clean == "" {
		return lines[0]
	}
	const gutterPlain = "  │ "
	bodyW := max(4, m.width-ansi.StringWidth(gutterPlain))
	wrapped := WrapLines(clean, bodyW)
	if len(wrapped) == 0 {
		return lines[0]
	}
	maxBody := min(maxThinkingPreviewLines-1, maxLines-1)
	if len(wrapped) > maxBody {
		wrapped = wrapped[len(wrapped)-maxBody:]
	}
	gutter := m.pal.Gutter.Render(gutterPlain)
	for _, l := range wrapped {
		lines = append(lines, FitWidth(gutter+m.pal.Muted.Render(l), m.width))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderStreamTail(maxLines int) string {
	if maxLines <= 0 || len(m.streamOrder) == 0 {
		return ""
	}
	var parts []string
	for _, id := range m.streamOrder {
		if sb := m.streamBlocks[id]; sb != nil {
			if tail := sb.String(); tail != "" {
				parts = append(parts, tail)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	wrapped := WrapLines(SanitizeBlock(strings.Join(parts, "\n")), m.width)
	if len(wrapped) == 0 {
		return ""
	}
	if len(wrapped) > maxLines {
		if maxLines == 1 {
			wrapped = wrapped[len(wrapped)-1:]
		} else {
			tail := wrapped[len(wrapped)-maxLines+1:]
			wrapped = append([]string{m.pal.Muted.Render("…")}, tail...)
		}
	}
	return strings.Join(wrapped, "\n")
}

func (m *Model) renderBottomBar() string {
	var badge string
	var label string
	var hint string
	switch {
	case m.focus == focusApproval && m.approval != nil:
		badge = m.pal.Warn.Render("▸")
		label = m.msg.StatusWaitingPerm
		if len(m.pendingPrompts) > 0 {
			label = fmt.Sprintf("%s (+%d)", label, len(m.pendingPrompts))
		}
		hint = m.approval.keyHint(m.msg)
	case m.running || m.hookBusy:
		badge = m.pal.Warn.Render(m.spinner.View())
		label = m.statusText()
		switch {
		case m.optionPickerVisible():
			hint = m.msg.KeyHintOptionPicker
		case m.atPickerVisible():
			hint = m.msg.KeyHintAtPicker
		default:
			hint = m.msg.KeyHintBusy
		}
	default:
		badge = m.pal.OK.Render("●")
		label = m.msg.StatusReady
		switch {
		case m.optionPickerVisible():
			hint = m.msg.KeyHintOptionPicker
		case m.atPickerVisible() || m.slashSuggestionsVisible():
			hint = m.msg.KeyHintAtPicker
		default:
			hint = m.msg.KeyHintIdle
		}
	}
	parts := []string{badge + " " + label}
	if m.width >= 60 {
		if model := strings.TrimSpace(SanitizeInline(m.cfg.ModelName)); model != "" {
			parts = append(parts, FitWidth(model, 20))
		}
		if eff := m.currentEffort(); eff != "" && eff != "off" {
			parts = append(parts, "effort:"+eff)
		}
	}
	parts = append(parts, string(m.currentMode()), string(m.lang))
	if m.width >= 60 && (m.turnUsage.Input > 0 || m.turnUsage.Output > 0) {
		parts = append(parts, fmt.Sprintf("%d/%d tok", m.turnUsage.Input, m.turnUsage.Output))
	}
	if hint != "" {
		parts = append(parts, hint)
	}
	return m.pal.Muted.Render(FitWidth(strings.Join(parts, " · "), m.width))
}

func (m *Model) statusText() string {
	switch m.statusKey {
	case "compacting":
		return m.msg.StatusCompacting
	case "streaming":
		return m.msg.StatusStreaming
	case "running":
		return m.msg.StatusRunning
	case "interrupted":
		return m.msg.StatusInterrupted
	default:
		return m.msg.StatusThinking
	}
}

func lineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func tailLines(s string, maxLines int) string {
	if maxLines <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= maxLines {
		return s
	}
	return strings.Join(lines[len(lines)-maxLines:], "\n")
}

func (m *Model) dockTargetTotal() int {
	if m.height >= 6 && m.height < 12 {
		return m.height
	}
	return max(1, m.height-1)
}

func (m *Model) pickerAvailableBudget(used int) int {
	budget := max(1, m.height)
	maxAvail := max(0, budget-used)
	if maxAvail == 0 {
		return 0
	}
	if m.height >= 6 && m.height < 12 {
		if m.committedSaturated {
			return maxAvail
		}
		onScreen := max(0, m.committedLines-m.viewScrolledAbove)
		avail := m.dockTargetTotal() - onScreen - used
		if avail < 2 {
			avail = 2
		}
		return min(maxAvail, avail)
	}
	if budget >= 12 {
		return max(0, (budget-1)-used)
	}
	return maxAvail
}

func countViewLines(sections []string) int {
	total := 0
	for _, s := range sections {
		if s == "" {
			total++
			continue
		}
		total += strings.Count(s, "\n") + 1
	}
	return total
}

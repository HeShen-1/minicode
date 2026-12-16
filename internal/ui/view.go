package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

const defaultBlockID = "_default"

func (m *Model) startTurn(prompt string) tea.Cmd {
	m.turnID++
	m.running = true
	m.turnEnded = false
	m.turnCanceled = false
	m.statusKey = "thinking"
	clear(m.streamBlocks)
	m.streamOrder = m.streamOrder[:0]
	clear(m.activeTools)
	m.activeToolOrder = m.activeToolOrder[:0]

	req := runner.TurnRequest{
		SessionID: m.cfg.SessionID,
		Prompt:    prompt,
	}
	ch, cancel := startTurnStream(m.parentCtx, m.progDone, m.cfg.Runner, m.turnID, req)
	m.turnCh = ch
	m.turnCancel = cancel

	promptBlock := RenderUserPrompt(prompt, m.width, m.pal)
	if promptBlock != "" {
		// 先把用户提问按序落入原生 scrollback，再开始消费本轮事件流。
		return tea.Sequence(tea.Println(promptBlock), waitStreamCmd(m.turnID, ch, m.progDone))
	}
	return waitStreamCmd(m.turnID, ch, m.progDone)
}

func (m *Model) handleStreamItem(item streamItem) tea.Cmd {
	if item.turnID != m.turnID || !m.running {
		return nil
	}

	if item.prompt != nil {
		// 取消后的同回合缓冲问询立即拒绝，绝不重新弹出审批条。
		if m.turnCanceled {
			if item.prompt.reply != nil {
				select {
				case item.prompt.reply <- permission.AskResponse{Decision: permission.OutcomeDeny}:
				default:
				}
			}
			return waitStreamCmd(m.turnID, m.turnCh, m.progDone)
		}
		target := ApprovalTarget{
			TurnID:    m.turnID,
			SessionID: item.prompt.req.SessionID,
			CallID:    item.prompt.req.CallID,
			GateID:    gateIdentity(m.cfg.GateID, m.cfg.Gate),
		}
		if m.approval == nil {
			draft := m.input.Value()
			m.input.Blur()
			m.approval = newApprovalState(target, item.prompt.req, draft, item.prompt.reply, m.msg)
			m.approvalGuard.markShown(m.nowTime())
			m.focus = focusApproval
		} else {
			// 已有活跃审批时入队串行处理，绝不覆盖前一条问询或造成交叉误批。
			queued := newApprovalState(target, item.prompt.req, "", item.prompt.reply, m.msg)
			m.pendingPrompts = append(m.pendingPrompts, queued)
		}
		return waitStreamCmd(m.turnID, m.turnCh, m.progDone)
	}

	if item.done != nil {
		return m.finishTurn(item.done)
	}

	if item.event == nil {
		return waitStreamCmd(m.turnID, m.turnCh, m.progDone)
	}

	ev := *item.event
	var printBlocks []string
	switch ev.Kind {
	case runner.EventTextDelta:
		m.appendStreamDelta(ev.BlockID, ev.Text)

	case runner.EventTextFinalized:
		// 仅移除并提交对应 BlockID，绝不抹掉交错进行中的其他流式块。
		m.deleteStreamBlock(ev.BlockID)
		if rendered := RenderMarkdown(ev.Text, m.width, m.pal); rendered != "" {
			printBlocks = append(printBlocks, rendered)
		}

	case runner.EventToolStart:
		if ev.Tool != nil {
			m.upsertActiveTool(ev.Tool.CallID, ev.Tool.Name, ev.Tool.Text)
			m.statusKey = "running"
		}

	case runner.EventToolProgress:
		if ev.Tool != nil {
			m.upsertActiveTool(ev.Tool.CallID, ev.Tool.Name, ev.Tool.Text)
		}

	case runner.EventToolFinish:
		if ev.Tool != nil {
			m.removeActiveTool(ev.Tool.CallID)
			if rendered := RenderToolCommit(*ev.Tool, m.width, m.pal, m.msg); rendered != "" {
				printBlocks = append(printBlocks, rendered)
			}
		}

	case runner.EventCompaction:
		if rendered := RenderCompaction(ev.Compaction, m.width, m.pal, m.msg); rendered != "" {
			printBlocks = append(printBlocks, rendered)
		}

	case runner.EventUsage:
		m.turnUsage = ev.Usage

	case runner.EventStatus:
		m.statusKey = strings.ToLower(strings.TrimSpace(ev.Status))

	case runner.EventTurnFinished, runner.EventTurnFailed, runner.EventTurnInterrupted:
		return m.finishTurn(ev.Result)
	}

	next := waitStreamCmd(m.turnID, m.turnCh, m.progDone)
	if len(printBlocks) > 0 {
		// 单次有序提交，再继续监听下一条事件，彻底杜绝并发 Println 乱序。
		return tea.Sequence(tea.Println(strings.Join(printBlocks, "\n")), next)
	}
	return next
}

func (m *Model) appendStreamDelta(blockID, delta string) {
	if blockID == "" {
		blockID = defaultBlockID
	}
	sb, exists := m.streamBlocks[blockID]
	if !exists {
		sb = &strings.Builder{}
		m.streamBlocks[blockID] = sb
		m.streamOrder = append(m.streamOrder, blockID)
	}
	sb.WriteString(delta)
}

func (m *Model) deleteStreamBlock(blockID string) {
	if blockID == "" {
		blockID = defaultBlockID
	}
	delete(m.streamBlocks, blockID)
	for i, id := range m.streamOrder {
		if id == blockID {
			m.streamOrder = append(m.streamOrder[:i], m.streamOrder[i+1:]...)
			return
		}
	}
}

func (m *Model) finishTurn(res *runner.TurnResult) tea.Cmd {
	if m.turnEnded {
		return nil
	}
	m.turnEnded = true
	m.running = false
	if m.turnCancel != nil {
		m.turnCancel()
		m.turnCancel = nil
	}
	m.denyAllApprovals()
	clear(m.activeTools)
	m.activeToolOrder = m.activeToolOrder[:0]
	m.statusKey = ""

	var blocks []string
	// 仅在回合正常结束（TurnOK）时冲刷尾部未定稿流式块；中断/失败/拒绝绝不把半成品提交进 scrollback。
	if res != nil && res.Outcome == runner.TurnOK {
		for _, id := range m.streamOrder {
			if sb := m.streamBlocks[id]; sb != nil && sb.Len() > 0 {
				if rendered := RenderMarkdown(sb.String(), m.width, m.pal); rendered != "" {
					blocks = append(blocks, rendered)
				}
			}
		}
	}
	clear(m.streamBlocks)
	m.streamOrder = m.streamOrder[:0]

	if res != nil {
		if res.Usage.Input > 0 || res.Usage.Output > 0 {
			m.turnUsage = res.Usage
		}
		if footer := RenderTurnFooter(res, m.width, m.pal, m.msg); footer != "" {
			blocks = append(blocks, footer)
		}
	}
	if len(blocks) == 0 {
		return nil
	}
	return tea.Println(strings.Join(blocks, "\n"))
}

func (m *Model) upsertActiveTool(callID, name, progress string) {
	if callID == "" {
		callID = name
	}
	t, exists := m.activeTools[callID]
	if !exists {
		t = &activeTool{CallID: callID, Name: name}
		m.activeTools[callID] = t
		m.activeToolOrder = append(m.activeToolOrder, callID)
	}
	if name != "" {
		t.Name = name
	}
	if progress != "" {
		lines := strings.Split(strings.TrimSpace(SanitizeBlock(progress)), "\n")
		t.Progress = strings.TrimSpace(lines[len(lines)-1])
	}
}

func (m *Model) removeActiveTool(callID string) {
	delete(m.activeTools, callID)
	for i, id := range m.activeToolOrder {
		if id == callID {
			m.activeToolOrder = append(m.activeToolOrder[:i], m.activeToolOrder[i+1:]...)
			return
		}
	}
}

func (m *Model) currentMode() permission.Mode {
	if m.cfg.Gate != nil {
		return m.cfg.Gate.Mode()
	}
	return m.cfg.Mode
}

func (m *Model) slashSuggestionsVisible() bool {
	if m.focus != focusInput || m.running || m.slashDismissed {
		return false
	}
	return len(matchingSlashCommands(m.input.Value())) > 0
}

// View 渲染底部受控区，严格按实际行数对 m.height 做硬预算，严禁启用 AltScreen 或鼠标接管。
// 紧凑空间下的垂直保留优先级：审批目标+选项 > 状态栏/输入框 > 运行中工具 > 流式尾部。
func (m *Model) View() tea.View {
	budget := max(1, m.height)
	used := 0

	var (
		focusBlock   string
		slashLine    string
		hintLine     string
		statusLine   string
		toolBlock    string
		streamBlock  string
		cursorOffset int
		hasInput     bool
	)

	// 1) 最高优先级：单焦点交互区（审批条或输入框）
	if m.focus == focusApproval && m.approval != nil {
		// 为状态栏保留 1 行（前提是剩余高度仍够放下审批目标与选项）。
		approvalBudget := max(1, budget-1)
		focusBlock = RenderApprovalBar(m.approval, m.width, approvalBudget, m.pal, m.msg)
		used += lineCount(focusBlock)
	} else {
		hasInput = true
		focusBlock = m.input.View()
		if lineCount(focusBlock) > budget {
			focusBlock = tailLines(focusBlock, budget)
		}
		used += lineCount(focusBlock)
	}

	// 2) 次优先级：单行状态栏
	if used < budget {
		statusLine = m.renderStatusLine()
		used++
	}

	// 3) 斜杠命令提示与按键提示（仅在剩余预算充足时展示）
	if hasInput && m.slashSuggestionsVisible() && used < budget {
		matches := matchingSlashCommands(m.input.Value())
		slashLine = m.pal.Muted.Render(FitWidth("  "+strings.Join(matches, "  "), m.width))
		used++
	}
	if m.height >= 10 && used < budget {
		var hint string
		if m.focus == focusApproval && m.approval != nil {
			hint = m.approval.keyHint(m.msg)
		} else if m.running {
			hint = m.msg.KeyHintBusy
		} else {
			hint = m.msg.KeyHintIdle
		}
		hintLine = m.pal.Muted.Render(FitWidth(hint, m.width))
		used++
	}

	// 4) 运行中工具行（受剩余垂直预算硬截断）
	if len(m.activeToolOrder) > 0 && used < budget {
		toolBudget := min(budget-used, maxActiveToolsVisible+1)
		toolBlock = m.renderActiveTools(toolBudget)
		if toolBlock != "" {
			used += lineCount(toolBlock)
		}
	}

	// 5) 最低优先级：活跃流式正文尾部（严格限行 <= min(8, budget-used)）
	if m.running && len(m.streamOrder) > 0 && used < budget {
		streamLimit := min(8, budget-used)
		streamBlock = m.renderStreamTail(streamLimit)
	}

	var sections []string
	if streamBlock != "" {
		sections = append(sections, streamBlock)
	}
	if toolBlock != "" {
		sections = append(sections, toolBlock)
	}
	if statusLine != "" {
		sections = append(sections, statusLine)
	}
	if slashLine != "" {
		sections = append(sections, slashLine)
	}
	cursorOffset = countViewLines(sections)
	if focusBlock != "" {
		sections = append(sections, focusBlock)
	}
	if hintLine != "" {
		sections = append(sections, hintLine)
	}

	var cursor *tea.Cursor
	if hasInput {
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

func (m *Model) renderStreamTail(maxLines int) string {
	if maxLines <= 0 || len(m.streamOrder) == 0 {
		return ""
	}
	var parts []string
	for _, id := range m.streamOrder {
		if sb := m.streamBlocks[id]; sb != nil && sb.Len() > 0 {
			parts = append(parts, sb.String())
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

func (m *Model) renderStatusLine() string {
	var badge string
	var label string
	switch {
	case m.focus == focusApproval:
		badge = m.pal.Warn.Render("▸")
		label = m.msg.StatusWaitingPerm
		if len(m.pendingPrompts) > 0 {
			label = fmt.Sprintf("%s (+%d)", label, len(m.pendingPrompts))
		}
	case m.running:
		badge = m.pal.Warn.Render(m.spinner.View())
		label = m.statusText()
	default:
		badge = m.pal.OK.Render("●")
		label = m.msg.StatusReady
	}
	parts := []string{
		badge + " " + label,
		string(m.currentMode()),
		string(m.lang),
	}
	if m.turnUsage.Input > 0 || m.turnUsage.Output > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d tok", m.turnUsage.Input, m.turnUsage.Output))
	}
	return m.pal.Muted.Render(FitWidth(strings.Join(parts, " · "), m.width))
}

func (m *Model) statusText() string {
	switch m.statusKey {
	case "compacting":
		return m.msg.StatusCompacting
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

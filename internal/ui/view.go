package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

func (m *Model) startTurn(prompt string) tea.Cmd {
	m.turnID++
	m.running = true
	m.turnEnded = false
	m.statusKey = "thinking"
	m.streamBlockID = ""
	m.streamBuf.Reset()
	clear(m.activeTools)
	m.activeToolOrder = m.activeToolOrder[:0]

	req := runner.TurnRequest{
		SessionID: m.cfg.SessionID,
		Prompt:    prompt,
	}
	ch, cancel := startTurnStream(context.Background(), m.progDone, m.cfg.Runner, m.turnID, req)
	m.turnCh = ch
	m.turnCancel = cancel

	promptBlock := RenderUserPrompt(prompt, m.width, m.pal)
	if promptBlock != "" {
		// 先把用户提问按序落入原生 scrollback，再开始消费本轮事件流。
		return tea.Sequence(tea.Println(promptBlock), waitStreamCmd(m.turnID, ch))
	}
	return waitStreamCmd(m.turnID, ch)
}

func (m *Model) handleStreamItem(item streamItem) tea.Cmd {
	if item.turnID != m.turnID || !m.running {
		return nil
	}

	if item.prompt != nil {
		target := ApprovalTarget{
			TurnID:    m.turnID,
			SessionID: item.prompt.req.SessionID,
			CallID:    item.prompt.req.CallID,
			GateID:    gateIdentity(m.cfg.GateID, m.cfg.Gate),
		}
		draft := m.input.Value()
		m.input.Blur()
		m.approval = newApprovalState(target, item.prompt.req, draft, item.prompt.reply, m.msg)
		m.focus = focusApproval
		return waitStreamCmd(m.turnID, m.turnCh)
	}

	if item.done != nil {
		return m.finishTurn(item.done)
	}

	if item.event == nil {
		return waitStreamCmd(m.turnID, m.turnCh)
	}

	ev := *item.event
	var printBlocks []string
	switch ev.Kind {
	case runner.EventTextDelta:
		if ev.BlockID != "" && m.streamBlockID != "" && ev.BlockID != m.streamBlockID && m.streamBuf.Len() > 0 {
			if rendered := RenderMarkdown(m.streamBuf.String(), m.width, m.pal); rendered != "" {
				printBlocks = append(printBlocks, rendered)
			}
			m.streamBuf.Reset()
		}
		if ev.BlockID != "" {
			m.streamBlockID = ev.BlockID
		}
		m.streamBuf.WriteString(ev.Text)

	case runner.EventTextFinalized:
		m.streamBuf.Reset()
		m.streamBlockID = ""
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

	next := waitStreamCmd(m.turnID, m.turnCh)
	if len(printBlocks) > 0 {
		// 单次有序提交，再继续监听下一条事件，彻底杜绝并发 Println 乱序。
		return tea.Sequence(tea.Println(strings.Join(printBlocks, "\n")), next)
	}
	return next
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
	if m.approval != nil {
		m.resolveApproval(m.approval.Target, permission.OutcomeDeny)
	}
	clear(m.activeTools)
	m.activeToolOrder = m.activeToolOrder[:0]
	m.statusKey = ""

	var blocks []string
	if m.streamBuf.Len() > 0 {
		if rendered := RenderMarkdown(m.streamBuf.String(), m.width, m.pal); rendered != "" {
			blocks = append(blocks, rendered)
		}
		m.streamBuf.Reset()
		m.streamBlockID = ""
	}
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

// View 渲染底部有限高度受控区，严禁启用 AltScreen 或鼠标接管。
func (m *Model) View() tea.View {
	var sections []string
	var inputStartY int

	// 1) 活跃流式正文尾部（严格限行，防止超长输出撑爆底部受控区）
	if m.running && m.streamBuf.Len() > 0 {
		if maxLines := m.maxStreamLines(); maxLines > 0 {
			wrapped := WrapLines(SanitizeBlock(m.streamBuf.String()), m.width)
			if len(wrapped) > maxLines {
				if maxLines == 1 {
					wrapped = wrapped[len(wrapped)-1:]
				} else {
					tail := wrapped[len(wrapped)-maxLines+1:]
					wrapped = append([]string{m.pal.Muted.Render("…")}, tail...)
				}
			}
			sections = append(sections, strings.Join(wrapped, "\n"))
		}
	}

	// 2) 运行中工具行（按 CallID 独立跟踪，避免并发同名工具错配）
	if len(m.activeToolOrder) > 0 {
		var toolLines []string
		shown := min(len(m.activeToolOrder), maxActiveToolsVisible)
		spin := m.pal.Warn.Render(m.spinner.View())
		for i := 0; i < shown; i++ {
			t := m.activeTools[m.activeToolOrder[i]]
			line := spin + " " + m.pal.Heading.Render(ToolDisplayName(t.Name))
			if t.Progress != "" {
				line += " " + m.pal.Muted.Render(t.Progress)
			}
			toolLines = append(toolLines, FitWidth(line, m.width))
		}
		if extra := len(m.activeToolOrder) - shown; extra > 0 {
			toolLines = append(toolLines, m.pal.Muted.Render(FitWidth(fmt.Sprintf(m.msg.MoreRunningFmt, extra), m.width)))
		}
		sections = append(sections, strings.Join(toolLines, "\n"))
	}

	// 3) 紧凑单行状态栏
	sections = append(sections, m.renderStatusLine())

	// 4) 单焦点交互区：审批条或输入框
	var cursor *tea.Cursor
	if m.focus == focusApproval && m.approval != nil {
		sections = append(sections, RenderApprovalBar(m.approval, m.width, m.pal, m.msg))
		if m.height >= 10 {
			sections = append(sections, m.pal.Muted.Render(FitWidth(m.msg.KeyHintApproval, m.width)))
		}
	} else {
		if m.slashSuggestionsVisible() {
			matches := matchingSlashCommands(m.input.Value())
			sections = append(sections, m.pal.Muted.Render(FitWidth("  "+strings.Join(matches, "  "), m.width)))
		}
		inputStartY = countViewLines(sections)
		sections = append(sections, m.input.View())
		if m.height >= 10 {
			hint := m.msg.KeyHintIdle
			if m.running {
				hint = m.msg.KeyHintBusy
			}
			sections = append(sections, m.pal.Muted.Render(FitWidth(hint, m.width)))
		}
		if c := m.input.Cursor(); c != nil {
			c.Y += inputStartY
			cursor = c
		}
	}

	v := tea.NewView(strings.Join(sections, "\n"))
	v.AltScreen = false
	v.MouseMode = tea.MouseModeNone
	v.Cursor = cursor
	return v
}

func (m *Model) maxStreamLines() int {
	reserved := 2 // 状态栏 + 留给上方 scrollback 的呼吸行
	if m.height >= 10 {
		reserved++ // 底部按键提示行
	}
	shownTools := min(len(m.activeToolOrder), maxActiveToolsVisible)
	reserved += shownTools
	if len(m.activeToolOrder) > shownTools {
		reserved++
	}
	if m.focus == focusApproval && m.approval != nil {
		reserved += 6
	} else {
		reserved += max(1, m.input.Height())
		if m.slashSuggestionsVisible() {
			reserved++
		}
	}
	avail := m.height - reserved
	if avail <= 0 {
		return 0
	}
	if avail > 8 {
		return 8
	}
	return avail
}

func (m *Model) renderStatusLine() string {
	var badge string
	var label string
	switch {
	case m.focus == focusApproval:
		badge = m.pal.Warn.Render("▸")
		label = m.msg.StatusWaitingPerm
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

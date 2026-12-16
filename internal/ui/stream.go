package ui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

const defaultBlockID = "_default"

type thinkingState struct {
	active    bool
	blockID   string
	startedAt time.Time
	buf       strings.Builder
}

func (m *Model) startTurn(prompt string) tea.Cmd {
	if m.running || m.hookBusy {
		return m.printLine(m.pal.Warn, "▸ "+m.msg.SlashBusyBlocked)
	}
	attachments := m.attach.takeAll()
	m.attach.advanceEpoch()
	if strings.TrimSpace(prompt) == "" && len(attachments) > 0 {
		prompt = m.msg.AttachDefaultPrompt
	}
	return m.startTurnWithAttachments(prompt, attachments)
}

// startQueuedTurn 仅派发运行期排队的纯文本后续提问，绝不窃取用户为下一轮手动暂存的图片。
func (m *Model) startQueuedTurn(prompt string) tea.Cmd {
	if m.running || m.hookBusy {
		return nil
	}
	return m.startTurnWithAttachments(prompt, nil)
}

func (m *Model) startTurnWithAttachments(prompt string, attachments []llm.ImageData) tea.Cmd {

	m.turnID++
	m.running = true
	m.turnEnded = false
	m.turnCanceled = false
	m.statusKey = "thinking"
	m.pendingTurnResult = nil
	clear(m.streamBlocks)
	m.streamOrder = m.streamOrder[:0]
	m.resetThinking()
	clear(m.activeTools)
	m.activeToolOrder = m.activeToolOrder[:0]

	req := runner.TurnRequest{
		SessionID:   m.cfg.SessionID,
		Prompt:      prompt,
		Attachments: attachments,
	}
	ch, cancel := startTurnStream(m.parentCtx, m.progDone, m.cfg.Runner, m.turnID, req)
	m.turnCh = ch
	m.turnCancel = cancel

	promptBlock := RenderUserPrompt(prompt, m.width, m.pal)
	if len(attachments) > 0 {
		if summary := formatCommittedAttachments(attachments, m.width, m.pal, m.msg); summary != "" {
			if promptBlock != "" {
				promptBlock += "\n" + summary
			} else {
				promptBlock = "\n" + summary
			}
		}
	}
	if promptBlock != "" {
		m.lastCommitted = commitPrompt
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
			m.atPicker.cancelLoad()
			m.atPicker.close()
			m.slashPicker.dismiss()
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
		res := item.done
		if res.Outcome == "" && m.pendingTurnResult != nil {
			res = m.pendingTurnResult
		}
		return m.finishTurn(res)
	}

	if item.event == nil {
		return waitStreamCmd(m.turnID, m.turnCh, m.progDone)
	}

	ev := *item.event
	var printBlocks []string
	switch ev.Kind {
	case runner.EventThinkingDelta:
		if !m.turnCanceled {
			m.appendThinkingDelta(ev.BlockID, ev.Text)
		}

	case runner.EventThinkingFinalized:
		m.finalizeThinking(ev.BlockID)
		if !m.turnCanceled {
			if rendered := RenderThinkingCommit(ev.DurationMS, m.width, m.pal, m.msg); rendered != "" {
				if m.lastCommitted == commitTool {
					rendered = "\n" + rendered
				}
				m.lastCommitted = commitOther
				printBlocks = append(printBlocks, rendered)
			}
		}

	case runner.EventTextDelta:
		m.appendStreamDelta(ev.BlockID, ev.Text)

	case runner.EventTextFinalized:
		// 仅移除并提交对应 BlockID，绝不抹掉交错进行中的其他流式块。
		m.deleteStreamBlock(ev.BlockID)
		if rendered := RenderMarkdown(ev.Text, m.width, m.pal); rendered != "" {
			if m.lastCommitted == commitTool {
				rendered = "\n" + rendered
			}
			m.lastCommitted = commitProse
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
				if m.lastCommitted == commitProse {
					rendered = "\n" + rendered
				}
				m.lastCommitted = commitTool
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
		// 仅记录终态载荷，继续等待 RunTurn 真正返回（item.done / streamClosedMsg）再解禁运行态与排队回合。
		if ev.Result != nil {
			resCopy := *ev.Result
			m.pendingTurnResult = &resCopy
		}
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
	if res != nil && res.Outcome == runner.TurnOK && !m.turnCanceled {
		for _, id := range m.streamOrder {
			if sb := m.streamBlocks[id]; sb != nil && sb.Len() > 0 {
				if rendered := RenderMarkdown(sb.String(), m.width, m.pal); rendered != "" {
					if m.lastCommitted == commitTool {
						rendered = "\n" + rendered
					}
					m.lastCommitted = commitProse
					blocks = append(blocks, rendered)
				}
			}
		}
	}
	clear(m.streamBlocks)
	m.streamOrder = m.streamOrder[:0]
	m.resetThinking()

	if res != nil {
		if res.Usage.Input > 0 || res.Usage.Output > 0 {
			m.turnUsage = res.Usage
		}
		if footer := RenderTurnFooter(res, m.width, m.pal, m.msg); footer != "" {
			m.lastCommitted = commitOther
			blocks = append(blocks, footer)
		}
	}

	var nextCmd tea.Cmd
	if res != nil && res.Outcome == runner.TurnOK && !m.turnCanceled && strings.TrimSpace(m.queuedPrompt) != "" {
		nextPrompt := strings.TrimSpace(m.queuedPrompt)
		m.queuedPrompt = ""
		nextCmd = m.startQueuedTurn(nextPrompt)
	} else if res == nil || res.Outcome != runner.TurnOK || m.turnCanceled {
		nextCmd = m.restoreQueuedPrompt()
	}

	if len(blocks) == 0 {
		return nextCmd
	}
	printCmd := tea.Println(strings.Join(blocks, "\n"))
	if nextCmd != nil {
		return tea.Sequence(printCmd, nextCmd)
	}
	return printCmd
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

func (m *Model) appendThinkingDelta(blockID, delta string) {
	if delta == "" {
		return
	}
	if blockID == "" {
		blockID = defaultBlockID
	}
	if !m.thinking.active || m.thinking.blockID != blockID {
		m.thinking.active = true
		m.thinking.blockID = blockID
		m.thinking.startedAt = m.nowTime()
		m.thinking.buf.Reset()
	}
	m.thinking.buf.WriteString(delta)
	m.statusKey = "thinking"
}

func (m *Model) finalizeThinking(blockID string) {
	if blockID == "" {
		blockID = defaultBlockID
	}
	if !m.thinking.active || m.thinking.blockID == blockID || m.thinking.blockID == defaultBlockID {
		m.resetThinking()
	}
}

func (m *Model) resetThinking() {
	m.thinking.active = false
	m.thinking.blockID = ""
	m.thinking.startedAt = time.Time{}
	m.thinking.buf.Reset()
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

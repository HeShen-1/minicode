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

type streamBlock struct {
	raw          strings.Builder
	committedLen int
	emitted      bool
}

func (b *streamBlock) uncommitted() string {
	if b == nil {
		return ""
	}
	s := b.raw.String()
	if b.committedLen >= len(s) {
		return ""
	}
	return s[b.committedLen:]
}

func (b *streamBlock) String() string { return b.uncommitted() }
func (b *streamBlock) Len() int       { return len(b.uncommitted()) }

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
		return tea.Sequence(m.commitPrintln(promptBlock), waitStreamCmd(m.turnID, ch, m.progDone))
	}
	return waitStreamCmd(m.turnID, ch, m.progDone)
}

func (m *Model) handleStreamItem(item streamItem) tea.Cmd {
	return m.handleStreamBatch([]streamItem{item})
}

func (m *Model) handleStreamBatch(items []streamItem) tea.Cmd {
	if len(items) == 0 || !m.running {
		return nil
	}
	var printBlocks []string
	var finishCmd tea.Cmd
	stopped := false
	matched := false

	for i, item := range items {
		if item.turnID != m.turnID || !m.running {
			continue
		}
		matched = true
		if item.prompt != nil || item.done != nil {
			// 若同一批次前面已产出待提交的 scrollback 内容，必须先顺序执行 Println 落盘，
			// 再在后续消息中激活审批条或结束回合，确保正文/工具结果严格先于审批条出现。
			if len(printBlocks) > 0 {
				remaining := append([]streamItem(nil), items[i:]...)
				return tea.Sequence(
					m.commitPrintln(strings.Join(printBlocks, "\n")),
					func() tea.Msg { return streamBatchMsg(remaining) },
				)
			}
		}
		if item.prompt != nil {
			m.handleStreamPrompt(item.prompt)
			continue
		}
		if item.done != nil {
			res := item.done
			if res.Outcome == "" && m.pendingTurnResult != nil {
				res = m.pendingTurnResult
			}
			finishCmd = m.finishTurn(res)
			stopped = true
			break
		}
		if item.event != nil {
			m.applyStreamEvent(*item.event, &printBlocks)
		}
	}
	if !matched {
		return nil
	}
	if stopped {
		if len(printBlocks) == 0 {
			return finishCmd
		}
		printCmd := m.commitPrintln(strings.Join(printBlocks, "\n"))
		if finishCmd != nil {
			return tea.Sequence(printCmd, finishCmd)
		}
		return printCmd
	}
	next := waitStreamCmd(m.turnID, m.turnCh, m.progDone)
	if len(printBlocks) > 0 {
		// 单次有序提交，再继续监听下一批事件，彻底杜绝并发 Println 乱序。
		return tea.Sequence(m.commitPrintln(strings.Join(printBlocks, "\n")), next)
	}
	return next
}

func (m *Model) handleStreamPrompt(p *promptEnvelope) {
	// 取消后的同回合缓冲问询立即拒绝，绝不重新弹出审批条。
	if m.turnCanceled {
		if p.reply != nil {
			select {
			case p.reply <- permission.AskResponse{Decision: permission.OutcomeDeny}:
			default:
			}
		}
		return
	}
	target := ApprovalTarget{
		TurnID:    m.turnID,
		SessionID: p.req.SessionID,
		CallID:    p.req.CallID,
		GateID:    gateIdentity(m.cfg.GateID, m.cfg.Gate),
	}
	if m.approval == nil {
		draft := m.input.Value()
		m.input.Blur()
		m.effortPicker.close()
		m.optionPicker.close()
		m.atPicker.cancelLoad()
		m.atPicker.close()
		m.slashPicker.dismiss()
		m.approval = newApprovalState(target, p.req, draft, p.reply, m.msg)
		m.approvalGuard.markShown(m.nowTime())
		m.focus = focusApproval
		return
	}
	// 已有活跃审批时入队串行处理，绝不覆盖前一条问询或造成交叉误批。
	queued := newApprovalState(target, p.req, "", p.reply, m.msg)
	m.pendingPrompts = append(m.pendingPrompts, queued)
}

func (m *Model) applyStreamEvent(ev runner.Event, printBlocks *[]string) {
	switch ev.Kind {
	case runner.EventThinkingDelta:
		if !m.turnCanceled {
			m.appendThinkingDelta(ev.BlockID, ev.Text)
		}

	case runner.EventThinkingFinalized:
		text := ev.Text
		if strings.TrimSpace(text) == "" && m.thinking.active {
			text = m.thinking.buf.String()
		}
		m.finalizeThinking(ev.BlockID)
		if !m.turnCanceled {
			hasText := strings.TrimSpace(text) != ""
			if hasText {
				m.lastThinkingText = text
				m.lastThinkingDurMS = ev.DurationMS
				m.lastThinkingExpanded = m.expandThinking
			}
			var rendered string
			if m.expandThinking && hasText {
				rendered = RenderThinkingExpanded(text, ev.DurationMS, m.width, m.pal, m.msg)
			} else {
				rendered = RenderThinkingCommit(ev.DurationMS, m.width, m.pal, m.msg)
			}
			if rendered != "" {
				if m.lastCommitted == commitTool || m.lastCommitted == commitProse {
					rendered = "\n" + rendered
				}
				m.lastCommitted = commitThinking
				*printBlocks = append(*printBlocks, rendered)
			}
		}

	case runner.EventTextDelta:
		if !m.turnCanceled {
			m.statusKey = "streaming"
			if rendered := m.appendAndCommitStreamDelta(ev.BlockID, ev.Text); rendered != "" {
				*printBlocks = append(*printBlocks, rendered)
			}
		}

	case runner.EventTextFinalized:
		// 仅移除并提交对应 BlockID 尚未增量落盘的剩余尾部，绝不重复提交已落盘段落，也绝不抹掉交错块。
		remaining, emitted := m.finalizeStreamBlock(ev.BlockID, ev.Text)
		if !m.turnCanceled {
			if rendered := RenderMarkdown(remaining, m.width, m.pal); rendered != "" {
				if emitted || m.lastCommitted == commitTool || m.lastCommitted == commitThinking {
					rendered = "\n" + rendered
				}
				m.lastCommitted = commitProse
				*printBlocks = append(*printBlocks, rendered)
			}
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
				if m.lastCommitted == commitProse || m.lastCommitted == commitThinking {
					rendered = "\n" + rendered
				}
				m.lastCommitted = commitTool
				*printBlocks = append(*printBlocks, rendered)
			}
		}

	case runner.EventCompaction:
		if rendered := RenderCompaction(ev.Compaction, m.width, m.pal, m.msg); rendered != "" {
			*printBlocks = append(*printBlocks, rendered)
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
}

func (m *Model) appendStreamDelta(blockID, delta string) *streamBlock {
	if blockID == "" {
		blockID = defaultBlockID
	}
	blk, exists := m.streamBlocks[blockID]
	if !exists {
		blk = &streamBlock{}
		m.streamBlocks[blockID] = blk
		m.streamOrder = append(m.streamOrder, blockID)
	}
	blk.raw.WriteString(delta)
	return blk
}

func (m *Model) appendAndCommitStreamDelta(blockID, delta string) string {
	blk := m.appendStreamDelta(blockID, delta)
	uncommitted := blk.uncommitted()
	n := splitMarkdownCommitIndex(uncommitted)
	if n <= 0 {
		return ""
	}
	prefix := uncommitted[:n]
	blk.committedLen += n
	rendered := RenderMarkdown(prefix, m.width, m.pal)
	if rendered == "" {
		return ""
	}
	if blk.emitted || m.lastCommitted == commitTool || m.lastCommitted == commitThinking {
		rendered = "\n" + rendered
	}
	blk.emitted = true
	m.lastCommitted = commitProse
	return rendered
}

func (m *Model) finalizeStreamBlock(blockID, finalText string) (remaining string, emitted bool) {
	if blockID == "" {
		blockID = defaultBlockID
	}
	blk := m.streamBlocks[blockID]
	m.deleteStreamBlock(blockID)
	if blk == nil || blk.committedLen == 0 {
		return finalText, false
	}
	committedPrefix := blk.raw.String()[:blk.committedLen]
	return uncommittedFinalizedSuffix(committedPrefix, finalText), blk.emitted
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
					if sb.emitted || m.lastCommitted == commitTool || m.lastCommitted == commitThinking {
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
	printCmd := m.commitPrintln(strings.Join(blocks, "\n"))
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

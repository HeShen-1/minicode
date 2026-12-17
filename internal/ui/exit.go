package ui

import tea "charm.land/bubbletea/v2"

type externalQuitMsg struct{}
type quitFlushMsg struct{}

func quitFlushCmd() tea.Msg { return quitFlushMsg{} }

func isCtrlD(k tea.Key) bool {
	return k.Code == 'd' && k.Mod == tea.ModCtrl && k.Text == ""
}

// beginQuit 统一收口所有退出入口（/exit、/quit、空闲 Ctrl+C、空行 Ctrl+D 及外部 ctx/SIGTERM）：
// 释放待决审批、异步加载与活跃回合，关闭全部选择器并置 quitting=true 使 View() 返回空帧，
// 再经 quitFlushMsg 触发 tea.Quit，确保 Bubble Tea v2 在退出前完整刷出空帧擦除主屏旧界面（P1-3）。
func (m *Model) beginQuit() tea.Cmd {
	m.denyAllApprovals()
	m.attach.cancelLoad()
	m.closeAllPickers()
	if m.hookBusy && m.hookCancel != nil {
		m.hookCanceled = true
		m.hookCancel()
	}
	if m.running {
		_ = m.cancelActiveTurn()
	}
	m.quitting = true
	return quitFlushCmd
}

// handleCtrlC 处理 Ctrl+C 优先级：先关交互选择器/滑块（不退出）-> 取消活跃钩子/回合 -> 空闲干净退出。
func (m *Model) handleCtrlC() tea.Cmd {
	if m.effortPicker.active {
		m.effortPicker.close()
		return nil
	}
	if m.optionPicker.active || m.optionPicker.loading {
		m.optionPicker.close()
		return nil
	}
	m.denyAllApprovals()
	m.attach.cancelLoad()
	if m.hookBusy {
		return m.cancelActiveHook()
	}
	if m.running {
		return m.cancelActiveTurn()
	}
	return m.beginQuit()
}

func (m *Model) cancelActiveTurn() tea.Cmd {
	m.turnCanceled = true
	m.resetThinking()
	if m.turnCancel != nil {
		m.turnCancel()
	}
	m.statusKey = "interrupted"
	return m.restoreQueuedPrompt()
}

func (m *Model) restoreQueuedPrompt() tea.Cmd {
	if m.queuedPrompt == "" {
		return nil
	}
	restored := m.queuedPrompt
	cur := m.input.Value()
	combined := restored
	if cur != "" {
		combined = restored + "\n" + cur
	}
	m.input.SetValue(combined)
	if m.input.Value() != combined {
		// 当合并内容超出 textarea 行数容量（如 >10,000 行）时，绝不静默丢弃任意一侧草稿，
		// 改存到不可自动派发的 retainedDraft 中并清空 queuedPrompt，防止切会话或后续回合误自动提交。
		m.input.SetValue(cur)
		m.input.MoveToEnd()
		if m.retainedDraft != "" {
			m.retainedDraft = restored + "\n" + m.retainedDraft
		} else {
			m.retainedDraft = restored
		}
		m.queuedPrompt = ""
		m.queueOverflowWarn = true
		return nil
	}
	m.queuedPrompt = ""
	m.queueOverflowWarn = false
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited(m.input.Value())
	return m.syncAtPicker()
}

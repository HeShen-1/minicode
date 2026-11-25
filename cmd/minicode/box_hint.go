// box_hint.go — 一次性提示行(#41 退出守卫)与上下文键位行(#42)、
// @ 补全文件索引(#44A)、busy 标记(#42)的状态面(评审 P1 拆分)。
package main

import "charm.land/lipgloss/v2"

// SetHint 换入一次性提示(#41)并整框重画。读 goroutine(计时器/dispatch)
// 调用,用最近渲染的缓冲/光标重画,不打断编辑。
func (b *inputBox) SetHint(h string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hint = h
	if b.active && !b.permOpen && b.alt != nil {
		b.draw(b.lastBuffer, b.lastCursor)
	}
}

// SetFiles #44A:换入文件索引快照,不改布局。
func (b *inputBox) SetFiles(files []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.files = files
}

// Files #44A:文件索引快照(Tab 补全用)。
func (b *inputBox) Files() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.files
}

// atStateOf #44A:当前 @ 查询的补全候选(调用方须持 b.mu)。
func (b *inputBox) atStateOfLocked(buffer string, cursor int) atMenuState {
	q, ok := atMenuQuery(buffer, cursor)
	if !ok || b.menuClosed || len(b.files) == 0 {
		return atMenuState{}
	}
	items := fuzzyFileMatches(b.files, q, 50)
	if len(items) == 0 {
		return atMenuState{}
	}
	if b.atSel >= len(items) {
		b.atSel = 0
	}
	return atMenuState{open: true, sel: b.atSel, items: items}
}

// SetBusy #42:agent 忙标记。原用于框底键位行切到打断键;键位行已移除
// (用户 2026-11-23 定:文本提示全归 /help 与 ? 面板),保留字段供状态查询,
// 不再影响渲染。主 goroutine 在 SetRunning 时设。
func (b *inputBox) SetBusy(v bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy = v
}

// hintRow 一次性提示的渲染行:主题有 Faint 色用色,plain 用 faint 属性。
func (b *inputBox) hintRow() string {
	st := lipgloss.NewStyle()
	if b.th.Colors.Faint != "" {
		st = st.Foreground(lipgloss.Color(b.th.Colors.Faint))
	} else if b.th.FaintAttr {
		st = st.Faint(true)
	}
	return st.Render(b.hint)
}

// OpenPicker 打开候选子框(#33 /resume、/theme):Enter 取 prefix+val 成完整命令。

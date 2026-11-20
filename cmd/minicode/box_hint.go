// box_hint.go — 一次性提示行(#41 退出守卫)与上下文键位行(#42)、
// @ 补全文件索引(#44A)、busy 标记(#42)的状态面(评审 P1 拆分)。
package main

import "charm.land/lipgloss/v2"

func (b *inputBox) SetHint(h string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hint = h
	if b.active && !b.permOpen && b.alt != nil {
		b.draw(b.lastBuffer, b.lastCursor)
	}
}

// footerExtra 底部保留区里状态行/提示占用的额外行数(框内容预算用)。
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

// SetBusy #42:agent 忙时框底键位行切到打断键。主 goroutine 在 SetRunning 时设。
func (b *inputBox) SetBusy(v bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy = v
}

// contextHint #42:按当前编辑态从键位表派生框底键位行(锁内调用)。
// plain 主题不加这一行:plain = 历史输出是字节契约(AGENTS.md),
// 富主题专属的可发现性 UI 不得改变 plain 的框高与字节(评审 P1)。
func (b *inputBox) contextHint(buffer string) string {
	if b.th.Name == "plain" || !keyHintsEnabled {
		return ""
	}
	ctx := keyCtxIdle
	switch {
	case b.busy:
		ctx = keyCtxBusy
	case b.trans != nil && b.trans.offset > 0:
		ctx = keyCtxReview
	case b.pickerOpen || b.gaugeOpen ||
		(len(slashMenuEntries(buffer)) > 0 && !b.menuClosed):
		ctx = keyCtxMenu
	case buffer != "":
		ctx = keyCtxTyping
	}
	return contextKeyHint(ctx, b.th)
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

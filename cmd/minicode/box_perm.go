// box_perm.go — 权限模态的状态面(inputBox 有状态壳;评审 P1 拆分:
// AGENTS.md >800 行的文件不再加新功能,box_state.go 拆出)。
// 问询弹层 / 上下移动 / 落槌 / 收层;渲染走 renderPermission 纯函数。
package main

import (
	"fmt"
	"strings"

	"github.com/HeShen-1/minicode/internal/permission"
)

func (b *inputBox) OpenPermission(req permission.Request, reason string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil {
		return false // line-mode 走文本三段式,不弹模态
	}
	b.permOpen = true
	b.permSel = 0
	b.permReq = req
	b.permReason = reason
	b.permWasActive = b.active
	b.drawPermissionLocked()
	return true
}

// PermissionMove 模态选中移动(两端夹取,不回转)。
func (b *inputBox) PermissionMove(d int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.permOpen {
		return
	}
	b.permSel += d
	if b.permSel < 0 {
		b.permSel = 0
	}
	maxSel := 2
	if b.permReq.Diff != "" { // #50:有 diff 时多一枚「查看完整 diff」
		maxSel = 3
	}
	if b.permSel > maxSel {
		b.permSel = maxSel
	}
	b.drawPermissionLocked()
}

// SetPermissionScope 换入「总是允许」的生效范围(#65):模态选项上直接标出
// 「仅本会话 / 写入配置 / 仅此一次」。AskPermission 每次开模态前刷新,
// Shift+Tab 换档时经 RefreshPermission 再刷一次。
func (b *inputBox) SetPermissionScope(scope permission.GrantScope, inDefault bool) {
	b.mu.Lock()
	b.permScope, b.permInDefault = scope, inDefault
	b.mu.Unlock()
}

// RedrawPermission 全屏 diff 查看器返回后重画模态(#50:选中态 permSel 不变)。
func (b *inputBox) RedrawPermission() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.drawPermissionLocked()
}

// PermissionPickEx #50:多返回一个 view=true 表示选中了「查看完整 diff」。
func (b *inputBox) PermissionPickEx() (allow, always, view bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.permOpen {
		return false, false, false
	}
	switch b.permSel {
	case 0:
		return true, false, false
	case 1:
		return true, true, false
	case 3:
		if b.permReq.Diff != "" {
			return false, false, true
		}
	}
	return false, false, false
}

// PermissionActive 报告模态是否真的画在屏上(无 alt-screen 时 OpenPermission
// 直接 no-op,按键走文本模式)。
func (b *inputBox) PermissionActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.permOpen
}

// PermissionPick 取当前选中项:0 允许一次 / 1 总是允许 / 2 拒绝。
func (b *inputBox) PermissionPick() (allow, always, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.permOpen {
		return false, false, false
	}
	switch b.permSel {
	case 0:
		return true, false, true
	case 1:
		return true, true, true
	default:
		return false, false, true
	}
}

// ClosePermission 收模态:原来输入框在场就重画输入框,否则清掉保留区。
func (b *inputBox) ClosePermission() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.permOpen {
		return
	}
	b.permOpen = false
	// 显光标在 alt==nil 判断之前:模态期间 drawFooterRows 发了 ?25l,
	// 若开模态后窗口缩到 line-mode(alt 被置空),原先的提前 return 会让
	// ?25h 永远发不出去,光标就此消失。
	fmt.Fprint(b.out, "\x1b[?25h")
	if b.alt == nil {
		return
	}
	if b.permWasActive && b.active {
		// alt 下终端光标本应隐藏(框自画光标);恢复框时重新藏起来,
		// 否则实心光标叠在自画光标旁重影(框常驻后此路径成高频,用户 2026-11-24)。
		fmt.Fprint(b.out, "\x1b[?25l")
		b.draw(b.lastBuffer, b.lastCursor)
		b.permWasActive = false
		return
	}
	b.permWasActive = false
	fmt.Fprint(b.out, b.clearFooter())
	// 模态顶行若落在正文区,清行后再按账本还原,逐行复原被盖住的内容。
	b.restoreBodyLocked()
	b.height, b.active = 0, false
}

// drawPermissionLocked 渲染并画模态(调用方持锁)。
func (b *inputBox) drawPermissionLocked() {
	if !b.permOpen || b.alt == nil {
		return
	}
	rows := renderPermission(b.th, b.termWidth()-1, permModalInfo{
		req: b.permReq, reason: b.permReason, scope: b.permScope, inDefault: b.permInDefault,
	}, b.permSel, b.alt.height-b.alt.regionBottom()) // 预算 = 底栏行数,渲染层按重要性让位
	b.drawFooterRows(rows)
}

// drawFooterRows 把模态底对齐画进底栏(光标隐藏)。
// #65:只清模态实际占用的行,不再无条件清空 9 行底栏上限——模态上方的
// 正文行必须留着,收起时由 transcript 账本还原。
func (b *inputBox) drawFooterRows(rows []string) {
	footer := b.alt.height - b.alt.regionBottom()
	if len(rows) > footer {
		rows = rows[len(rows)-footer:]
	}
	top := b.alt.height - len(rows) + 1
	if min := b.alt.regionTop() + 1; top < min {
		top = min
	}
	var sb strings.Builder
	sb.WriteString("\x1b[?25l") // 模态期间隐藏光标,避免停在选项行尾
	for r := top; r <= b.alt.height; r++ {
		sb.WriteString(clearRow(r))
	}
	for i, r := range rows {
		sb.WriteString(at(top+i, 1))
		sb.WriteString(r)
	}
	fmt.Fprint(b.out, sb.String())
	// 记下实际顶行:收起时据此判断是否需要还原被临时盖住的正文。
	b.height, b.topRow, b.drawnTop = len(rows), top, top
}

// draft.go — alt-screen 下 agent 干活期间的预打字草稿显示(#38)。
//
// 草稿只是显示层:parser 缓冲是真值,回合结束后 DrawPrompt 自然接回。
// 草稿行画在底部保留区第一行,不进 transcript、不碰滚动区,也不 \r 清行。
package main

import (
	"fmt"
	"strings"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/tui"
)

// Draft 把预打字显示在底部保留区的第一行(#38)。返回 false = 当前不在
// alt-screen,调用方应退回逐字回显(line-mode 预打字不能静默吞掉)。
func (b *inputBox) Draft(buffer string, cursor int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil {
		return false
	}
	if b.frame != nil {
		b.frame.BeginFrame()
		defer b.frame.EndFrame()
	}
	row := b.alt.bodyBottom() + 1 // #65:紧凑底栏首行,不压正文
	prompt := displayPrompt(b.th)
	width := b.termWidth() - 1
	text := tui.FitHead(prompt+buffer, width)
	// cursor 是 rune 下标:光标列按前缀的显示宽度算,CJK/emoji 才不会偏。
	runes := []rune(buffer)
	if cursor > len(runes) {
		cursor = len(runes)
	}
	col := uniseg.StringWidth(prompt) + uniseg.StringWidth(string(runes[:cursor])) + 1
	if width > 0 && col > width {
		col = width
	}
	var sb strings.Builder
	sb.WriteString(clearRow(row))
	sb.WriteString(at(row, 1) + text)
	sb.WriteString(at(row, col))
	// 键位提示行已移除(用户 2026-11-23):文本提示统一归 /help 与 ? 面板,
	// 草稿行下方不再追加打断键位行;需清掉上一帧可能残留的行。
	sb.WriteString(clearRow(row + 1))
	fmt.Fprint(b.out, sb.String())
	b.draftOn = true
	return true
}

// ShowQueue 底部保留区的队列预览(#44C):最多 2 条 + "+N";选中项 ▸ 标记。
// 空队列清掉该行。仅 alt-screen 有此行,line-mode no-op。
//
// #65:队列位置不再由本函数硬编码(旧实现写 regionBottom()+2 落进正文,
// drawAlt 又画在 bodyBottom()+2 的输入行上)。状态存进 queueItems/queueSel
// 后走同一条 draw → drawAlt 路径排版:队列独占框下方一行,顶行随之上移,
// 编辑行不被覆盖;清队列时框回到 4 行,被盖住的正文按账本还原。
func (b *inputBox) ShowQueue(items []string, sel int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil {
		return
	}
	if len(items) == 0 {
		b.queueItems, b.queueSel, b.queueOn = nil, 0, false
	} else {
		b.queueItems = append([]string(nil), items...)
		b.queueSel, b.queueOn = sel, true
	}
	if b.frame != nil {
		b.frame.BeginFrame()
		defer b.frame.EndFrame()
	}
	b.draw(b.lastBuffer, b.lastCursor)
}

// queueText 队列预览行文本(调用方持锁):先把语义说清——已排队、本轮结束后
// 按序发送(#65,以前只有一个「队列」)——再列最多 2 条 + "+N";选中项 ▸
// 标记(↑↓ 移动,Del 删除)。80 列下整行放得下。
func (b *inputBox) queueText() string {
	head := queueNote(len(b.queueItems))
	parts := make([]string, 0, 3)
	for i := 0; i < len(b.queueItems) && i < 2; i++ {
		mark := " "
		if i == b.queueSel {
			mark = "▸"
		}
		parts = append(parts, fmt.Sprintf("%s[%d] %s", mark, i+1, tui.FitHead(b.queueItems[i], 16)))
	}
	if len(b.queueItems) > 2 {
		parts = append(parts, fmt.Sprintf("+%d", len(b.queueItems)-2))
	}
	return tui.FitHeadANSI(head+"  "+strings.Join(parts, "  "), b.termWidth()-1)
}

// ClearDraft 收掉预打字草稿行(回合结束时;缓冲本身不动)。
func (b *inputBox) ClearDraft() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil || !b.draftOn {
		return
	}
	fmt.Fprint(b.out, clearRow(b.alt.bodyBottom()+1))
	b.draftOn = false
}

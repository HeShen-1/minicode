// draft.go — alt-screen 下 agent 干活期间的预打字草稿显示(#38)。
//
// 草稿只是显示层:parser 缓冲是真值,回合结束后 DrawPrompt 自然接回。
// 草稿行画在底部保留区第一行,不进 transcript、不碰滚动区,也不 \r 清行。
package main

import (
	"fmt"
	"strings"

	"github.com/rivo/uniseg"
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
	row := b.alt.regionBottom() + 1
	prompt := displayPrompt(b.th)
	width := b.termWidth() - 1
	text := fitHead(prompt+buffer, width)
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
	fmt.Fprint(b.out, sb.String())
	b.draftOn = true
	return true
}

// ClearDraft 收掉预打字草稿行(回合结束时;缓冲本身不动)。
func (b *inputBox) ClearDraft() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil || !b.draftOn {
		return
	}
	fmt.Fprint(b.out, clearRow(b.alt.regionBottom()+1))
	b.draftOn = false
}

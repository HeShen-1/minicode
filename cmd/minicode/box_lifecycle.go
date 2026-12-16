// box_lifecycle.go — 输入框一侧的生命周期配套(#65):系统提示与排队消息回显
// 经 transcript 落进正文流,不碰输入框。
package main

import (
	"fmt"
	"io"
)

// SetLayout 换固定布局快照(#35/#38):主 goroutine 改窗时整体替换。
func (b *inputBox) SetLayout(alt *altLayout, trans *transcript, vis int) {
	b.mu.Lock()
	wasAlt := b.alt != nil
	b.alt, b.trans, b.vis = alt, trans, vis
	if wasAlt && alt == nil {
		// 退回主屏 line-mode 时主屏上无旧 alt 框：清零旧框高/回退行，防止 redrawSeq 上移叠画双顶边。
		b.height, b.prevUp, b.topRow, b.drawnTop = 0, 0, 0, 0
	}
	if b.permOpen { // #65:问询挂着时布局变了,模态与文本三段式互换,问询不断
		switch {
		case alt == nil && !b.permText:
			// 模态随 alt-screen 一起消失。按键仍由权限路由收,但得让人看见
			// 该答什么:补出文本三段式。
			b.permText = true
			fmt.Fprint(b.out, permPromptText(b.permReq, b.permReason))
		case alt != nil && b.permText:
			// 布局回来(或 line-mode 期间长出固定布局):文本形态换成模态。
			b.permText = false
			b.drawPermissionLocked()
		}
	}
	b.mu.Unlock()
}

// transcriptOut 固定布局下 transcript 的写出口;line-mode 返回 nil(调用方照旧
// 直写屏幕)。权限提示、排队消息的回显都从这里走:记账(回看里也在)+ 锚定
// (不依赖光标停在哪——落槌后光标停在输入框内,直接写会写进输入行)。
func (b *inputBox) transcriptOut() io.Writer {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.alt == nil || b.trans == nil {
		return nil
	}
	return b.trans.writer()
}

// Echo 把一行回显写进 transcript(提示符字形 + chip 样式),输入框原样不动。
// 给排队消息用:它真正发出去的那一刻才回显,此时用户可能正在框里预打字。
func (b *inputBox) Echo(text string) {
	w := b.transcriptOut()
	if w == nil {
		return
	}
	b.mu.Lock()
	rows, plain, trans := b.echoRows(text), b.th.Name == "plain", b.trans
	b.mu.Unlock()
	if !plain {
		trans.gap() // 回合分块:新提问前留一个空行
	}
	for _, r := range rows {
		if _, err := io.WriteString(w, r+"\n"); err != nil {
			return
		}
	}
}

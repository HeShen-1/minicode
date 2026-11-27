// box_lifecycle.go — 输入框一侧的生命周期配套(#65):系统提示与排队消息回显
// 经 transcript 落进正文流,不碰输入框。
package main

import (
	"io"
)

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

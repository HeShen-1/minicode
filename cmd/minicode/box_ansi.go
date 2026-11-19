// box_ansi.go — 光标控制序列(重画/收框/清场)与 SGR 剥离,纯函数,可单测。
// 从 box.go 拆出,输出零变化(#v2 C 阶段前置重构)。
package main

import (
	"fmt"
	"strings"
)

// redrawSeq 原地重画:先回到 prevH 行的顶(prevH>1 时上移),逐行清行写新行,
// 最后把光标放回内容行打字点(从底边行上移 upFromBottom 行——底边与
// 命令菜单都算在内——再定位列)。
func redrawSeq(rows []string, prevH, prevUp, cursorCol, upFromBottom int) string {
	var b strings.Builder
	// 光标停在上次渲染的内容行:回到框顶只需 contentRows = prevH-1-prevUp,
	// 不是 prevH-1(多走 prevUp 行会整框逐键漂移,屏上叠幽灵帧)。
	if n := prevH - 1 - prevUp; n > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", n)
	}
	for i, r := range rows {
		b.WriteString("\r\x1b[2K")
		b.WriteString(r)
		if i < len(rows)-1 {
			b.WriteString("\r\n")
		}
	}
	// 高度收缩(菜单收窄/关闭):旧渲染多出的尾部行整段清掉。
	if prevH > len(rows) {
		b.WriteString("\x1b[J")
	}
	// 光标归位:离开底边回到最后一行内容,再定位列
	if upFromBottom < 1 {
		upFromBottom = 1
	}
	fmt.Fprintf(&b, "\x1b[%dA\r", upFromBottom)
	if cursorCol > 0 {
		fmt.Fprintf(&b, "\x1b[%dC", cursorCol)
	}
	return b.String()
}

// collapseSeq 提交时收框:把框区域改写成回显文本(首行带 prompt,续行对齐
// 缩进),多余物理行整段抹除(ED),光标落在最后一行文本末尾——后续
// answerPrefix 的 "\n" 语义与旧路径完全一致。
func collapseSeq(textRows []string, prevH, prevUp int) string {
	var b strings.Builder
	if n := prevH - 1 - prevUp; n > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", n)
	}
	n := prevH
	if len(textRows) > n {
		n = len(textRows)
	}
	for i := 0; i < n; i++ {
		b.WriteString("\r\x1b[2K")
		if i < len(textRows) {
			b.WriteString(textRows[i])
		}
		if i < n-1 {
			b.WriteString("\r\n")
		}
	}
	// 先从底部行首 ED 抹掉全部残留,再落到回显末行的下一行行首——
	// 收框自带行分隔:斜杠提交不走 answerPrefix,后续输出从回显下一行
	// 开始,绝不盖掉回显(旧实现两条路都把光标留在回显行上)。
	b.WriteString("\x1b[J")
	if n > len(textRows) {
		fmt.Fprintf(&b, "\x1b[%dA", n-len(textRows))
	}
	b.WriteString("\r\n")
	return b.String()
}

// clearSeq 整框消失(EOF 退场):清掉全部物理行并把光标送回框顶,
// 后续退出语落在框原来的位置,不留三行空白。
func clearSeq(prevH, prevUp int) string {
	var b strings.Builder
	if n := prevH - 1 - prevUp; n > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", n)
	}
	for i := 0; i < prevH; i++ {
		b.WriteString("\r\x1b[2K")
		if i < prevH-1 {
			b.WriteString("\r\n")
		}
	}
	if prevH > 1 {
		fmt.Fprintf(&b, "\x1b[%dA", prevH-1)
	}
	b.WriteString("\x1b[J")
	return b.String()
}

// ansiStrip 剥掉 SGR 等 CSI 序列,取纯文本(宽度计算用)。
func ansiStrip(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				i = j + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

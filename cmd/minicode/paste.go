// paste.go — 大段粘贴折叠(#40)。
//
// bracketed paste 一次塞进 50 行 YAML 会把底部保留区与回显铺满。超过阈值的
// 粘贴在编辑缓冲里用一个原子「chip」表示:[Pasted #1 · N 行 · M 字]。chip
// 是真值的代理——原文仍完整保存,提交/落盘/发模型都用原文,只有屏幕显示折叠。
package main

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/theme"
)

// chipMarkerBase 是 chip 在 editBuffer.runes 里占位的私有区码位。它只占一个
// rune,所以光标移动一步跳过、Backspace/Delete 整块删掉,天然原子。真正的
// 原文存在 editBuffer.chips 里,只有这个码位命中表才被当作 chip(用户敲到
// 同码位但表里没有 → 普通字符)。
const chipMarkerBase rune = 0xF0000

// pasteChip 是一块被折叠的粘贴原文。
type pasteChip struct {
	num  int    // 递增编号(缓冲清空后重置)
	text string // 完整原文(换行已归一为 \n)
}

// label 折叠后的单行展示。
func (c pasteChip) label() string {
	return fmt.Sprintf("[Pasted #%d · %d 行 · %d 字]", c.num, pasteLineCount(c.text), utf8.RuneCountInString(c.text))
}

// pasteLineCount 统计粘贴文本的内容行数:末尾 \n 不算多出一行。
func pasteLineCount(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// shouldFoldPaste 判断是否需要折叠(#40):min<=0 关闭;行数达到阈值才折叠。
func shouldFoldPaste(s string, min int) bool {
	return min > 0 && pasteLineCount(s) >= min
}

// chipPrefix / chipSuffix 是折叠标签的定界符,渲染层据此给标签单独上 faint,
// 不误伤同一行里用户手敲的文字。
const (
	chipPrefix = "[Pasted #"
	chipSuffix = "]"
)

// styleChipLabels 给行内所有 chip 标签套 faint(#40):主题给了 Faint 色用色,
// plain 用 faint 属性;非 TTY 不经这里,逐字节不变。转义序列不占显示宽。
func styleChipLabels(s string, th theme.Theme) string {
	st := lipgloss.NewStyle()
	if th.Colors.Faint != "" {
		st = st.Foreground(lipgloss.Color(th.Colors.Faint))
	} else if th.FaintAttr {
		st = st.Faint(true)
	} else {
		return s
	}
	var b strings.Builder
	rest := s
	for {
		i := strings.Index(rest, chipPrefix)
		if i < 0 {
			b.WriteString(rest)
			break
		}
		j := strings.Index(rest[i:], chipSuffix)
		if j < 0 {
			b.WriteString(rest)
			break
		}
		j += i + len(chipSuffix)
		b.WriteString(rest[:i])
		b.WriteString(st.Render(rest[i:j]))
		rest = rest[j:]
	}
	return b.String()
}

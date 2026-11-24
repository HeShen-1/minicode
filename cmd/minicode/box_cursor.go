// box_cursor.go — 输入框自画光标(alt-screen 无光标根因修复)。
//
// 背景:EnterAlt 发 ?25l 藏掉终端光标后,历史上没有任何代码再画光标,
// alt-screen 带框主题(plain/phosphor/spectrum)全屏重绘时用户看不到
// 打字点;只有 paperwhite(input_frame=none 走 line-mode)靠终端光标幸免。
// 规格 .claude/tui-preview.html 的 `▸ INPUT █` 明确要求块状光标。
//
// 方案:终端光标保持隐藏(重画不闪跳),由渲染层在打字点画主题化字形。
// 字形/颜色来自主题令牌 Cursor("█" / "█ #FF60FF");未配置时自动回落
// 主题色(Selection → Accent → 反色格),所以未来新主题默认就有光标。
// 这是纯渲染层改动:不碰任何光标控制序列;line-mode 终端光标可见,
// 自画会重影,调用方只在 alt-screen(终端光标已藏)下启用。
package main

import (
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
)

// cursorStyleFor 解析主题光标令牌 → (字形, 带色样式)。
// 取色优先级:令牌自带色 → Selection → Accent → 反色格(plain)。
// 令牌解析失败不可能发生(Validate 已拦),此处兜底退 "█"。
func cursorStyleFor(th theme.Theme) (string, lipgloss.Style) {
	glyph, color, _ := theme.ParseCursor(th.Cursor)
	if glyph == "" {
		glyph = "█"
	}
	if color == "" {
		color = th.Selection
	}
	if color == "" {
		color = th.Colors.Accent
	}
	st := lipgloss.NewStyle()
	if color != "" {
		return glyph, st.Foreground(lipgloss.Color(color))
	}
	// plain(以及任何没给颜色的自定义主题):反色空格块,与历史菜单
	// 选中行同一套强调手段,不引入新色。
	return " ", st.Reverse(true)
}

// insertCursor 把光标字形插进(可能带 SGR 的)行内容 displayCol 列处。
// 按 grapheme 累加显示宽定位,宽字符/组合字符不被劈开;插入后原字符右移
// 一格(光标是「块」,不是替换)。displayCol ≥ 行宽(光标在行尾)直接追加。
// 行内放不下(inner 已满)时替换光标前最后一个 grapheme,保证光标可见。
func insertCursor(s string, displayCol int, glyph string, st lipgloss.Style, inner int) string {
	cur := st.Render(glyph)
	gw := max(uniseg.StringWidth(glyph), 1)
	toks := cursorTokens(s)
	if textWidth(toks)+gw > inner {
		toks = dropBefore(toks, displayCol)
	}
	var b strings.Builder
	col := 0
	done := false
	for _, tk := range toks {
		if tk.escape {
			b.WriteString(tk.s)
			continue
		}
		if !done {
			// 在这个 grapheme 之前插:目标列 ≤ 当前列,或插进去会越过目标列。
			if col >= displayCol {
				b.WriteString(cur)
				done = true
			}
		}
		b.WriteString(tk.s)
		col += tk.w
	}
	if !done {
		b.WriteString(cur)
	}
	return b.String()
}

// cursorTok 是行内容的一个片段:要么是转义序列(SGR/OSC,零宽),要么是
// 一个 grapheme。
type cursorTok struct {
	s      string
	w      int
	escape bool
}

// ansiTokens 把带 ANSI 的串拆成 token 序列。转义序列识别与 ansiStrip 同口径
// (CSI + OSC),保证宽度计算一致。
func cursorTokens(s string) []cursorTok {
	var toks []cursorTok
	var text strings.Builder
	flush := func() {
		if text.Len() == 0 {
			return
		}
		gr := uniseg.NewGraphemes(text.String())
		for gr.Next() {
			toks = append(toks, cursorTok{s: gr.Str(), w: max(uniseg.StringWidth(gr.Str()), 1)})
		}
		text.Reset()
	}
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				flush()
				toks = append(toks, cursorTok{s: s[i : j+1], escape: true})
				i = j + 1
				continue
			}
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == ']' {
			start := i
			j, done := i+2, false
			for ; j < len(s); j++ {
				if s[j] == 0x07 {
					i, done = j+1, true
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					i, done = j+2, true
					break
				}
			}
			if done {
				flush()
				toks = append(toks, cursorTok{s: s[start:i], escape: true})
				continue
			}
			// 无终界:与 ansiStrip 一致,整段丢弃
			return toks
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		text.WriteString(s[i : i+size])
		i += size
	}
	flush()
	return toks
}

func textWidth(toks []cursorTok) int {
	w := 0
	for _, tk := range toks {
		if !tk.escape {
			w += tk.w
		}
	}
	return w
}

// dropBefore 删除 displayCol 之前(含)的最后一个非转义 token,给光标让位。
func dropBefore(toks []cursorTok, displayCol int) []cursorTok {
	col := 0
	last := -1
	for i, tk := range toks {
		if tk.escape {
			continue
		}
		if col+tk.w > displayCol {
			break
		}
		last = i
		col += tk.w
	}
	if last < 0 {
		return toks
	}
	out := make([]cursorTok, 0, len(toks)-1)
	out = append(out, toks[:last]...)
	out = append(out, toks[last+1:]...)
	return out
}

// box_cursor.go — 输入框自画光标(alt-screen 无光标根因修复)。
//
// 背景:EnterAlt 发 ?25l 藏掉终端光标后,历史上没有任何代码再画光标,
// alt-screen 带框主题(plain/phosphor/spectrum)全屏重绘时用户看不到
// 打字点;只有 paperwhite(input_frame=none 走 line-mode)靠终端光标幸免。
// 规格见 .claude/tui-preview.html「输入光标」节。
//
// 方案(#67):终端光标保持隐藏(重画不闪跳、输入法候选框位置不变),由渲染层
// 在打字点画一个「反色覆盖格」——给打字点所在的那一个 grapheme 叠加高亮,
// 不插入字符、不移动任何字符。此前的做法是往行里插一个块字符、把右侧文字
// 推开一格,导致看到的字符位置与提交后的不一致,中文/宽字符旁尤其别扭。
// 块色来自主题令牌 Cursor 的颜色段;未配置时自动回落主题色(Selection →
// Accent → 纯反色),所以未来新主题默认就有光标。令牌的字形段不再渲染,
// 只为既有主题文件兼容而保留。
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

// cursorStyleFor 解析主题光标令牌 → 覆盖格样式:取到的颜色作前景 + 反色
// (块是主题色,被覆盖的字形用终端背景色画出)。
// 取色优先级:令牌自带色 → Selection → Accent → 纯反色(plain)。
// 令牌的字形段(#67 起不再渲染)在这里被丢弃;令牌解析失败不可能发生
// (Validate 已拦)。
func cursorStyleFor(th theme.Theme) lipgloss.Style {
	_, color, _ := theme.ParseCursor(th.Cursor)
	if color == "" {
		color = th.Selection
	}
	if color == "" {
		color = th.Colors.Accent
	}
	// 无色(plain 以及任何没给颜色的自定义主题)只用反色,与历史菜单选中行
	// 同一套强调手段,不引入新色。
	return lipgloss.NewStyle().Reverse(true).Foreground(lipgloss.Color(color))
}

// overlayCursor 把光标覆盖到(可能带 SGR 的)行内容 displayCol 列处的 grapheme
// 上,返回新内容与覆盖格实际落在的显示列(供隐藏的终端光标定位,alt 退出
// 瞬间不跳)。按 grapheme 累加显示宽定位,宽字符/组合字符整体覆盖不劈开。
// displayCol 越过行尾:行内还有空位就在行尾覆盖一个空格;行已写满
// (宽度 ≥ inner)则回退覆盖最后一个 grapheme——光标保持可见,且不再像
// 插入块字符那样把字符挤掉。覆盖格不改变行的显示宽度。
func overlayCursor(s string, displayCol int, st lipgloss.Style, inner int) (string, int) {
	toks := cursorTokens(s)
	target, last, width := -1, -1, 0
	for i, tk := range toks {
		if tk.escape {
			continue
		}
		// 覆盖「包含」displayCol 的 grapheme:光标落在宽字符/组合字中间时
		// (布局按 rune 记列)整体覆盖那一个 grapheme,不劈开。
		if target < 0 && width+tk.w > displayCol {
			target = i
		}
		last = i
		width += tk.w
	}
	atEnd := target < 0 && width < inner
	if target < 0 && !atEnd {
		target = last // 行满:回退覆盖前一个 grapheme
	}

	var b strings.Builder
	var active []string // 覆盖点之前仍然生效的 SGR 序列
	col, landed, done := 0, 0, false
	for i, tk := range toks {
		if tk.escape {
			b.WriteString(tk.s)
			if sgr, ok := cursorSGR(tk.s); ok {
				if cursorSGRReset(sgr) {
					active = nil
				} else {
					active = append(active, tk.s)
				}
			}
			continue
		}
		if !done && i == target {
			// 先清掉原样式再上覆盖样式,格内不残留原片段的前景/背景;
			// 格后把仍生效的 SGR 接回去,右侧文字(chip 标签后半截等)颜色不变。
			landed = col
			b.WriteString("\x1b[0m")
			b.WriteString(st.Render(tk.s))
			for _, a := range active {
				b.WriteString(a)
			}
			done = true
		} else {
			b.WriteString(tk.s)
		}
		col += tk.w
	}
	if atEnd {
		landed = width
		b.WriteString("\x1b[0m")
		b.WriteString(st.Render(" "))
	}
	return b.String(), landed
}

// cursorSGR 判定一个转义序列是否为 SGR(CSI … m),是则返回参数段。
func cursorSGR(seq string) (string, bool) {
	if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
		return seq[2 : len(seq)-1], true
	}
	return "", false
}

// cursorSGRReset 判定 SGR 参数是否为整段复位(空或全 0):复位后之前
// 的样式不再生效,不能在覆盖格后接回。
func cursorSGRReset(params string) bool {
	if params == "" {
		return true
	}
	for _, p := range strings.Split(params, ";") {
		if strings.TrimLeft(p, "0") != "" {
			return false
		}
	}
	return true
}

// cursorTok 是行内容的一个片段:要么是转义序列(SGR/OSC,零宽),要么是
// 一个 grapheme。
type cursorTok struct {
	s      string
	w      int
	escape bool
}

// ansiTokens 把带 ANSI 的串拆成 token 序列。转义序列识别与 tui.Strip 同口径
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
			// 无终界:与 tui.Strip 一致,整段丢弃
			return toks
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		text.WriteString(s[i : i+size])
		i += size
	}
	flush()
	return toks
}

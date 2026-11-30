// transcript_viewer_color.go — 全场查看器的带色行处理(#69)。
//
// Ctrl-O 查看器以前把每一行剥成纯文本:工具行的主题色、展开明细里的 diff
// 增删色与语法色全部丢失,和实时画面对不上。现在行表保留原始 SGR,颜色
// 相关的换算集中在这个文件:折行、剥工具标记、搜索高亮、选中反色。
// 只有 `[` 灌回与 `v` 导出这两个出口仍按剥色文本出(见 transcript_viewer.go)。
package main

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// wrapViewerRows 把一条带 SGR 的逻辑行按查看器宽度折成物理行,每段前面加
// indent(#69)。折行复用实时 transcript 的 wrapDisplay:按显示宽度计、
// grapheme 不劈开,续行开头重放已生效的 SGR、结尾复位。indent 放在 SGR
// 之前,缩进本身不着色,也不吃掉续行重放的颜色。width 给 0 或负数时
// 缩进已占满一行,仍至少留一格给内容,防止死循环。
func wrapViewerRows(text, indent string, id blockID, width int) []transcriptRow {
	if width < 1 {
		width = 1
	}
	lines := wrapDisplay(text, width)
	pairViewerLinks(lines)
	var rows []transcriptRow
	for _, ln := range lines {
		rows = append(rows, transcriptRow{indent + ln, id})
	}
	return rows
}

// pairViewerLinks 让每个物理行自成一对 OSC 8 链接(#69),原地修改:链接跨折行
// 边界时,上一行行尾补闭链,下一行行首(缩进之后)重放开链;逻辑行末尾仍开着
// (上游截断)也补闭链。查看器按行滚动、按行叠选中/命中标记,链接状态不能
// 从一行漏到另一行。
func pairViewerLinks(lines []string) {
	const close8 = "\x1b]8;;\x1b\\"
	opener := "" // 当前未闭合的开链序列;空串 = 不在链接里
	for k, ln := range lines {
		for _, tok := range ansiTokens(ln) {
			if strings.HasPrefix(tok, "\x1b]") {
				opener = tui.Osc8Track(opener, tok)
			}
		}
		if opener == "" {
			continue
		}
		lines[k] += close8
		if k+1 < len(lines) {
			lines[k+1] = opener + lines[k+1]
		}
	}
}

// stripToolMark 去掉工具行自身的展开标记:行尾 ▸/▾ 与 task 标题的前导 ▸。
// 只对确实可展开的工具块调用,普通正文不会经过这里。标记可能包在主题的
// SGR 里(`行 + dim(" ▸")`),所以按 token 处理而不是对整串做后缀判断
// (#69:行要带着主题色进查看器,标记却必须剥干净)。
func stripToolMark(s string) string {
	toks := ansiTokens(s)
	// 尾部:只跳过 SGR 与纯空白,再剥掉一个 ▸/▾ 及其前导空格。OSC 8 闭链虽然
	// 不可见,却是正文骨架:把它当转义序列一并跳过,这一行之后的帧就全落进链接里。
	trimTail := func(toks []string) []string {
		for len(toks) > 0 {
			last := toks[len(toks)-1]
			if isSGR(last) || (!strings.HasPrefix(last, "\x1b") && strings.TrimSpace(last) == "") {
				toks = toks[:len(toks)-1]
				continue
			}
			return toks
		}
		return toks
	}
	toks = trimTail(toks)
	if len(toks) > 0 && !strings.HasPrefix(toks[len(toks)-1], "\x1b") { // 标记只会是正文 token
		last := strings.TrimRight(toks[len(toks)-1], " ")
		last = strings.TrimSuffix(strings.TrimSuffix(last, "▸"), "▾")
		if t := strings.TrimRight(last, " "); t != "" {
			toks[len(toks)-1] = t
		} else {
			toks = toks[:len(toks)-1]
		}
	}
	toks = trimTail(toks)
	// 前部:跳过 SGR 与纯空白,再剥掉一个前导「▸ 」。
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if strings.HasPrefix(tok, "\x1b") || strings.TrimSpace(tok) == "" {
			continue
		}
		if strings.HasPrefix(tok, "▸ ") {
			toks[i] = tok[len("▸ "):]
		}
		break
	}
	return strings.Join(toks, "")
}

// styleOpen 取一个 lipgloss 样式的「开启序列」:不含内容与结尾复位,供
// 手工拼装 SGR 用——行里还有自己的颜色,不能让 Render 把整行重画一遍。
func styleOpen(st lipgloss.Style) string {
	const probe = "\x00"
	r := st.Render(probe)
	if i := strings.Index(r, probe); i >= 0 {
		r = r[:i]
	}
	return r
}

// markRowSelected 给选中块的第一行叠反色强调(#69)。行内自己的 SGR 复位
// 会把反色一起截断,所以每个复位后面立刻重放开序列:整行保持反色,
// 行色仍然透出来;行尾再补一次复位,不泄到相邻行与图例。
func markRowSelected(text string, th theme.Theme) string {
	open := styleOpen(reverseStyle(th))
	text = strings.ReplaceAll(text, "\x1b[0m", "\x1b[0m"+open)
	text = strings.ReplaceAll(text, "\x1b[m", "\x1b[m"+open)
	return open + text + "\x1b[0m"
}

// highlightMatch 把行内命中子串用 Accent 高亮(纯函数,rune 安全;#69 改为
// SGR 感知)。匹配按剥色后的文本做,命中可以跨越颜色边界;高亮之后复位
// 并重放该处已生效的 SGR,行的余下部分回到自己原来的颜色——以前高亮
// 的复位会把后面整段 permanently 改成默认色。plain 无 Accent 时退反色。
func highlightMatch(text, q string, th theme.Theme) string {
	if q == "" {
		return text
	}
	plain := []rune(tui.Strip(text))
	needle := []rune(strings.ToLower(q))
	if len(needle) == 0 {
		return text
	}
	lower := []rune(strings.ToLower(string(plain)))
	if len(lower) != len(plain) {
		return text // 大小写折叠改变了 rune 数:下标对不上,宁可不高亮
	}
	mark := make([]bool, len(plain))
	for i := 0; i+len(needle) <= len(lower); {
		hit := true
		for k := range needle {
			if lower[i+k] != needle[k] {
				hit = false
				break
			}
		}
		if !hit {
			i++
			continue
		}
		for k := range needle {
			mark[i+k] = true
		}
		i += len(needle)
	}

	st := lipgloss.NewStyle()
	if th.Colors.Accent != "" {
		st = st.Foreground(lipgloss.Color(th.Colors.Accent))
	} else {
		st = st.Reverse(true)
	}
	open := styleOpen(st)

	var b, sgr strings.Builder
	idx, inHit := 0, false
	for _, tok := range ansiTokens(text) {
		if strings.HasPrefix(tok, "\x1b") {
			if !isSGR(tok) {
				b.WriteString(tok)
				continue
			}
			if tok == "\x1b[m" || tok == "\x1b[0m" {
				sgr.Reset()
			} else {
				sgr.WriteString(tok)
			}
			if !inHit {
				b.WriteString(tok)
			}
			continue
		}
		// 按 rune 前进:mark 与剥色文本都按 rune 计。按字素前进会在多 rune 字素
		// (emoji+VS16、国旗、ZWJ 序列)后面错位,高亮落到命中右边一两个字上。
		for _, r := range tok {
			hit := idx < len(mark) && mark[idx]
			switch {
			case hit && !inHit:
				b.WriteString(open)
				inHit = true
			case !hit && inHit:
				b.WriteString("\x1b[0m")
				b.WriteString(sgr.String())
				inHit = false
			}
			b.WriteRune(r)
			idx++
		}
	}
	if inHit {
		b.WriteString("\x1b[0m")
		b.WriteString(sgr.String())
	}
	return b.String()
}

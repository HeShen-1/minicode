// Package mdrender 是回答正文的迷你 markdown 渲染器(#31 后续:实机反馈
// "输出内容没有渲染 markdown")。
//
// 为什么不用 glamour:依赖面重、样式体系自带一套与主题令牌脱节;这里只需要
// 覆盖 agent 回答的高频结构(标题/粗斜体/行内码/列表/引用/围栏码块/链接),
// ~两百行零新依赖,颜色全部来自 theme.Theme——「配置即产品」的同一条路。
//
// 语义:renderMarkdown 是纯函数(块 → 样式化多行字符串);只做结构化与
// 行内标记,**不重排段落**(流式场景逐段打印,重排会把已流出屏幕的行收回,
// 行式终端做不到)。plain 主题(颜色全空)同样生效:结构在、颜色无——
// 管道路径不走这里,TTY 的 plain 拿到的是"纯净结构"。
package mdrender

import (
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
)

// styles 从主题令牌组装的一次性样式组。
type styles struct {
	body, bold, italic, code, quote, codeBlock, link, hr, bullet, heading1 lipgloss.Style
}

func stylesOf(th theme.Theme) styles {
	st := func(color string, opts ...func(lipgloss.Style) lipgloss.Style) lipgloss.Style {
		s := lipgloss.NewStyle()
		if color != "" {
			s = s.Foreground(lipgloss.Color(color))
		}
		for _, o := range opts {
			s = o(s)
		}
		return s
	}
	inl := func(s lipgloss.Style) lipgloss.Style { return s.Inline(true) } // 行内样式:跳过 Render 的按词折行(CJK 会被拆成逐字运行)
	return styles{
		body:      inl(st(th.Colors.Fg)),
		bold:      inl(st(th.Colors.Fg, func(s lipgloss.Style) lipgloss.Style { return s.Bold(true) })),
		italic:    inl(st(th.Colors.Fg, func(s lipgloss.Style) lipgloss.Style { return s.Italic(true) })),
		code:      inl(st(th.Colors.Accent)),
		quote:     st(th.Colors.Dim),
		codeBlock: st(th.Colors.Dim),
		link:      inl(st(th.Colors.Dim)),
		hr:        st(th.Colors.Faint),
		bullet:    st(th.Colors.Accent),
		heading1:  inl(st(th.Colors.Accent, func(s lipgloss.Style) lipgloss.Style { return s.Bold(true) })),
	}
}

// Render 把一个 markdown 块(一至多行,已由调用方按段落切好)渲染成
// 样式化多行字符串。行前不加缩进层级管理:列表/引用自带前缀。
func Render(block string, th theme.Theme) string {
	st := stylesOf(th)
	var out []string
	inCode := false
	var codeBuf []string
	codeLang := "" // #56:围栏语言 → 词法白名单(md/go/py/ts)

	flushCode := func() {
		for _, l := range codeBuf {
			// #56:codeBlock 是 dim 底;关键字/字符串/注释令牌叠在其上。
			// plain 主题 HighlightSyntax 原样返回,输出逐字节不变。
			out = append(out, "  "+st.codeBlock.Render(th.HighlightSyntax(l, codeLang)))
		}
		codeBuf = nil
		codeLang = ""
	}

	lines := strings.Split(block, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// 围栏码块:``` 开/关,内部原样(dim + 两空格缩进)
		if strings.HasPrefix(trimmed, "```") {
			if inCode {
				flushCode()
				inCode = false
			} else {
				inCode = true
				codeLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			}
			continue
		}
		if inCode {
			codeBuf = append(codeBuf, line)
			continue
		}

		// 表格(用户 2026-11-24 反馈"markdown 未渲染"):表头行 + 紧随的
		// |---| 分隔行 + 若干数据行,整体按列宽对齐;分隔行画成横线。
		// 必须整表一次排:列宽取决于全部行,逐行来不了。
		if isTableLine(trimmed) && i+1 < len(lines) && isTableSep(lines[i+1]) {
			j := i + 2
			for j < len(lines) && isTableLine(strings.TrimSpace(lines[j])) {
				j++
			}
			out = append(out, renderTable(lines[i:j], st)...)
			i = j - 1
			continue
		}

		switch {
		case trimmed == "":
			out = append(out, "")
		case isHR(trimmed):
			out = append(out, st.hr.Render(strings.Repeat("─", 40)))
		case strings.HasPrefix(trimmed, "#"):
			// 终端没有字号;层级用颜色分层:H1 走 Accent,H2+ 走正文粗体。
			// (试过 lipgloss 的 Underline:它对 CJK 逐字拆运行,输出碎成单字,弃用)
			level, rest := headingLevel(trimmed)
			h := st.bold.Render(inline(rest, st))
			if level == 1 {
				h = st.heading1.Render(inline(rest, st))
			}
			out = append(out, h)
		case isListItem(trimmed):
			marker, rest := splitListItem(trimmed)
			prefix := "  " + st.bullet.Render("•") + " "
			if marker != "-" && marker != "*" && marker != "+" { // 有序列表:保留编号(用户 2026-11-24 反馈"markdown 未渲染")
				prefix = "  " + st.bullet.Render(marker) + " "
			}
			if task, ok := splitTask(rest); ok { // 任务列表:☐/☑ 代替 [ ]/[x]
				box := "☐"
				if task.done {
					box = "☑"
				}
				prefix += st.bullet.Render(box) + " "
				rest = task.text
			}
			out = append(out, prefix+inline(rest, st))
		case strings.HasPrefix(trimmed, ">"):
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
			out = append(out, "  "+st.quote.Render("│ "+inline(rest, st)))
		default:
			out = append(out, st.body.Render(inline(line, st)))
		}
	}
	flushCode() // 未闭合的码块:整段按码块吐出
	// 收尾去空行(段落打印的边界由调用方控制)
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

// inline 行内标记:**粗**、*斜*、`码`、[文](址)。全部按字节索引匹配、
// 按 rune 边界推进(2026-11-18 首版把字节下标当 rune 下标用,CJK 三字节
// 直接错切出残缺标记);不认识的标记原样保留。
func inline(s string, st styles) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		switch {
		case s[i] == '`':
			if j := strings.IndexByte(rest[1:], '`'); j >= 0 {
				b.WriteString(st.code.Render(rest[1 : 1+j]))
				i += 1 + j + 1
				continue
			}
			b.WriteByte('`')
			i++
		case strings.HasPrefix(rest, "**"):
			if j := strings.Index(rest[2:], "**"); j >= 0 {
				b.WriteString(st.bold.Render(rest[2 : 2+j]))
				i += 2 + j + 2
				continue
			}
			b.WriteString("**")
			i += 2
		case s[i] == '*':
			if j := strings.IndexByte(rest[1:], '*'); j >= 1 && rest[1] != ' ' && rest[j] != ' ' {
				b.WriteString(st.italic.Render(rest[1 : 1+j]))
				i += 1 + j + 1
				continue
			}
			b.WriteByte('*')
			i++
		case s[i] == '[':
			if text, url, n, ok := parseLink(rest); ok {
				b.WriteString(text + " " + st.link.Render("("+url+")"))
				i += n
				continue
			}
			b.WriteByte('[')
			i++
		default:
			_, size := utf8.DecodeRuneInString(rest)
			b.WriteString(rest[:size])
			i += size
		}
	}
	return b.String()
}

// parseLink 解 [text](url) 开头的串:返回文本、址、消耗字节数。
func parseLink(rest string) (text, url string, consumed int, ok bool) {
	cb := strings.IndexByte(rest, ']')
	if cb <= 0 || cb+1 >= len(rest) || rest[cb+1] != '(' {
		return "", "", 0, false
	}
	cp := strings.IndexByte(rest[cb+1:], ')')
	if cp < 1 {
		return "", "", 0, false
	}
	return rest[1:cb], rest[cb+2 : cb+1+cp], cb + 1 + cp + 1, true
}

func isHR(s string) bool {
	if len(s) < 3 {
		return false
	}
	return strings.Trim(s, "-") == "" || strings.Trim(s, "*") == "" || strings.Trim(s, "=") == ""
}

func headingLevel(s string) (int, string) {
	n := 0
	for n < len(s) && s[n] == '#' {
		n++
	}
	if n > 6 {
		n = 6
	}
	return n, strings.TrimSpace(s[n:])
}

func isListItem(s string) bool {
	_, rest := splitListItem(s)
	return rest != ""
}

// taskItem 任务列表项:- [ ] 待办 / - [x] 完成。
type taskItem struct {
	done bool
	text string
}

// splitTask 识别 "[ ] xxx" / "[x] xxx"(大小写不敏感),不匹配返回 ok=false。
func splitTask(s string) (taskItem, bool) {
	if len(s) < 4 || s[0] != '[' || s[2] != ']' {
		return taskItem{}, false
	}
	switch s[1] {
	case ' ':
		return taskItem{done: false, text: strings.TrimPrefix(s[3:], " ")}, true
	case 'x', 'X':
		return taskItem{done: true, text: strings.TrimPrefix(s[3:], " ")}, true
	}
	return taskItem{}, false
}

// isTableLine 表格行:以 | 开头、以 | 结尾(首尾空白已去)。
func isTableLine(s string) bool {
	return len(s) >= 2 && s[0] == '|' && s[len(s)-1] == '|'
}

// isTableSep 表格分隔行:|---|:---:| 之类,只含 -、:、| 与空白。
func isTableSep(line string) bool {
	s := strings.TrimSpace(line)
	if !isTableLine(s) {
		return false
	}
	return strings.Trim(s, "-:| ") == ""
}

// tableCells 拆一行表格的单元格:去首尾 |,按 | 切,每格去空白。
func tableCells(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	parts := strings.Split(s, "|")
	cells := make([]string, len(parts))
	for i, p := range parts {
		cells[i] = strings.TrimSpace(p)
	}
	return cells
}

// renderTable 整表对齐:算列宽(按显示宽度,CJK 占 2 列)→ 表头加粗 →
// 分隔行画成 ─ 横线 → 数据行按列宽补空格。列间 " │ " 分隔。
func renderTable(lines []string, st styles) []string {
	rows := make([][]string, 0, len(lines)-1)
	rows = append(rows, tableCells(lines[0])) // 表头
	for _, l := range lines[2:] {             // 跳过分隔行
		rows = append(rows, tableCells(l))
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return nil
	}
	// 先渲染每个单元格的行内标记,再按渲染后显示宽度对齐(样式序列零宽)。
	rendered := make([][]string, len(rows))
	for i, r := range rows {
		rendered[i] = make([]string, cols)
		for c := 0; c < cols; c++ {
			txt := ""
			if c < len(r) {
				txt = inline(r[c], st)
			}
			if i == 0 {
				txt = st.bold.Render(txt)
			}
			rendered[i][c] = txt
		}
	}
	widths := make([]int, cols)
	for _, r := range rendered {
		for c, cell := range r {
			if w := uniseg.StringWidth(ansi.Strip(cell)); w > widths[c] {
				widths[c] = w
			}
		}
	}
	var out []string
	for i, r := range rendered {
		var sb strings.Builder
		sb.WriteString("  ")
		for c, cell := range r {
			pad := widths[c] - uniseg.StringWidth(ansi.Strip(cell))
			sb.WriteString(cell + strings.Repeat(" ", pad))
			if c < cols-1 {
				sb.WriteString(" │ ")
			}
		}
		out = append(out, sb.String())
		if i == 0 { // 表头下方横线:按列宽逐段画,视觉上与列对齐
			var hr strings.Builder
			hr.WriteString("  ")
			for c := 0; c < cols; c++ {
				hr.WriteString(st.hr.Render(strings.Repeat("─", widths[c])))
				if c < cols-1 {
					hr.WriteString("─┼─")
				}
			}
			out = append(out, hr.String())
		}
	}
	return out
}

func splitListItem(s string) (marker, rest string) {
	indent := 0
	for indent < len(s) && s[indent] == ' ' {
		indent++
	}
	body := s[indent:]
	switch {
	case strings.HasPrefix(body, "- "), strings.HasPrefix(body, "* "), strings.HasPrefix(body, "+ "):
		return body[:1], body[2:]
	default:
		// 数字列表 "1. "
		dot := strings.Index(body, ". ")
		if dot > 0 && dot <= 3 && strings.Trim(body[:dot], "0123456789") == "" {
			return body[:dot+1], body[dot+2:]
		}
	}
	return "", ""
}

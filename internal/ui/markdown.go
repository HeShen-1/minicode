package ui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// RenderMarkdown 渲染已定稿的 Markdown 段落（蓝图 §5.1）。
// 先对输入做全路径控制符净化，再处理标题、行内代码/粗斜体、代码块、列表、引用与表格；
// 超宽表格、未闭合围栏与超长行自动降级为整洁折行纯文本，确保不破坏原生 scrollback。
func RenderMarkdown(raw string, width int, pal Palette) string {
	clean := SanitizeBlock(raw)
	if strings.TrimSpace(clean) == "" {
		return ""
	}
	if width < 10 {
		width = 10
	}

	lines := strings.Split(clean, "\n")
	var out []string

	for i := 0; i < len(lines); {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// 1) 代码围栏 ```lang ... ```
		if strings.HasPrefix(trimmed, "```") {
			lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			end := findClosingFence(lines, i+1)
			if end < 0 {
				// 未闭合围栏优雅降级为缩进纯文本，避免吞掉或破坏后续段落。
				for j := i; j < len(lines); j++ {
					out = append(out, WrapLines(lines[j], width)...)
				}
				break
			}
			out = append(out, renderCodeBlock(lang, lines[i+1:end], width, pal)...)
			i = end + 1
			continue
		}

		// 2) Markdown 表格（需至少表头 + 分隔行，窄屏或超宽自动降级纯文本）
		if i+1 < len(lines) && isTableRow(trimmed) && isTableSep(strings.TrimSpace(lines[i+1])) {
			j := i + 2
			for j < len(lines) && isTableRow(strings.TrimSpace(lines[j])) {
				j++
			}
			out = append(out, renderTable(lines[i:j], width, pal)...)
			i = j
			continue
		}

		// 3) 空行
		if trimmed == "" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			i++
			continue
		}

		// 4) 标题 (# / ## / ###)：剥离原始 # 标记，按层级施加克制粗体+强调色阶
		if level, heading, ok := parseHeading(trimmed); ok {
			rendered := renderInlineStyled(heading, pal, headingStyle(level, pal))
			out = append(out, WrapLines(rendered, width)...)
			i++
			continue
		}

		// 5) 引用 (> ...)
		if strings.HasPrefix(trimmed, ">") {
			body := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
			gutter := pal.Gutter.Render("│ ")
			bodyWidth := max(4, width-2)
			for _, wl := range WrapLines(renderInline(body, pal), bodyWidth) {
				out = append(out, gutter+pal.Muted.Render(wl))
			}
			i++
			continue
		}

		// 6) 无序 / 有序列表（缩进过大直接降级纯文本，防止每折行重复巨型缩进导致内存放大）
		if bullet, body, ok := parseListItem(line, width); ok {
			indentWidth := ansi.StringWidth(bullet)
			bodyWidth := max(4, width-indentWidth)
			wrapped := WrapLines(renderInline(body, pal), bodyWidth)
			if len(wrapped) == 0 {
				out = append(out, pal.Muted.Render(bullet))
			} else {
				pad := strings.Repeat(" ", indentWidth)
				out = append(out, pal.Muted.Render(bullet)+wrapped[0])
				for _, wl := range wrapped[1:] {
					out = append(out, pad+wl)
				}
			}
			i++
			continue
		}

		// 7) 普通段落行
		out = append(out, WrapLines(renderInline(line, pal), width)...)
		i++
	}

	// 去掉首尾多余空行，避免提交到 scrollback 时堆叠空白。
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

func findClosingFence(lines []string, start int) int {
	for i := start; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
			return i
		}
	}
	return -1
}

func renderCodeBlock(lang string, body []string, width int, pal Palette) []string {
	var out []string
	gutter := pal.Gutter.Render("  │ ")
	codeWidth := max(4, width-4)
	if lang != "" {
		out = append(out, pal.Muted.Render("  "+FitWidth(lang, max(4, width-2))))
	}
	if len(body) == 0 {
		out = append(out, gutter)
		return out
	}
	for _, line := range body {
		if line == "" {
			out = append(out, gutter)
			continue
		}
		for _, wl := range WrapLines(line, codeWidth) {
			out = append(out, gutter+pal.Code.Render(wl))
		}
	}
	return out
}

func parseHeading(trimmed string) (int, string, bool) {
	level := 0
	for level < len(trimmed) && level < 6 && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(trimmed[level+1:]), true
}

func parseListItem(line string, width int) (prefix, body string, ok bool) {
	leading := len(line) - len(strings.TrimLeft(line, " "))
	maxIndent := width / 2
	if maxIndent < 4 {
		maxIndent = 4
	}
	if leading >= maxIndent {
		return "", "", false
	}
	rest := line[leading:]
	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*') && rest[1] == ' ' {
		pref := strings.Repeat(" ", leading) + "• "
		if ansi.StringWidth(pref) >= maxIndent {
			return "", "", false
		}
		return pref, strings.TrimSpace(rest[2:]), true
	}
	dot := strings.IndexByte(rest, '.')
	if dot > 0 && dot <= 3 && dot+1 < len(rest) && rest[dot+1] == ' ' {
		allDigits := true
		for k := 0; k < dot; k++ {
			if rest[k] < '0' || rest[k] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			pref := strings.Repeat(" ", leading) + rest[:dot+2]
			if ansi.StringWidth(pref) >= maxIndent {
				return "", "", false
			}
			return pref, strings.TrimSpace(rest[dot+2:]), true
		}
	}
	return "", "", false
}

func isTableRow(trimmed string) bool {
	return strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") && strings.Count(trimmed, "|") >= 2
}

func isTableSep(trimmed string) bool {
	if !isTableRow(trimmed) {
		return false
	}
	cells := splitTableCells(trimmed)
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		c = strings.TrimSpace(c)
		if len(c) < 2 {
			return false
		}
		for _, r := range c {
			if r != '-' && r != ':' {
				return false
			}
		}
	}
	return true
}

// splitTableCells 按真正未转义的 '|' 拆单元格：统计 '|' 前连续反斜杠数，
// 奇数个反斜杠转义 '|' 为字面字符，偶数个反斜杠（如 a\\|b）保留字面反斜杠并将 '|' 作为列分隔符。
func splitTableCells(row string) []string {
	row = strings.TrimSpace(row)
	if strings.HasPrefix(row, "|") {
		row = row[1:]
	}
	if hasUnescapedTrailingPipe(row) {
		row = row[:len(row)-1]
	}
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(row); i++ {
		if row[i] == '\\' {
			j := i
			for j < len(row) && row[j] == '\\' {
				j++
			}
			if j < len(row) && row[j] == '|' {
				bs := j - i
				cur.WriteString(strings.Repeat(`\`, bs/2))
				if bs%2 == 1 {
					cur.WriteByte('|')
					i = j
				} else {
					i = j - 1
				}
				continue
			}
			cur.WriteString(row[i:j])
			i = j - 1
			continue
		}
		if row[i] == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(row[i])
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

func hasUnescapedTrailingPipe(s string) bool {
	if s == "" || s[len(s)-1] != '|' {
		return false
	}
	bs := 0
	for i := len(s) - 2; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 0
}

func renderTable(rawRows []string, width int, pal Palette) []string {
	header := splitTableCells(rawRows[0])
	sepCells := splitTableCells(rawRows[1])
	cols := len(header)
	if cols == 0 || len(sepCells) != cols {
		return renderPlainFallback(rawRows, width)
	}
	rows := make([][]string, 0, len(rawRows)-1)
	rows = append(rows, header)
	for _, r := range rawRows[2:] {
		cells := splitTableCells(r)
		// 列数不一致时绝不静默丢列，直接降级原始文本安全折行。
		if len(cells) != cols {
			return renderPlainFallback(rawRows, width)
		}
		rows = append(rows, cells)
	}

	colW := make([]int, cols)
	for _, r := range rows {
		for c, cell := range r {
			if w := ansi.StringWidth(cell); w > colW[c] {
				colW[c] = w
			}
		}
	}
	totalW := (cols - 1) * 3 // " │ "
	for _, w := range colW {
		totalW += w
	}

	// 窄屏或超宽表格降级为干净纯文本，杜绝错乱断行与末列自动折行产生的空行。
	if width < 30 || totalW >= width {
		return renderPlainFallback(rawRows, width)
	}

	var out []string
	padCell := func(s string, w int, styleHeader bool) string {
		pad := max(0, w-ansi.StringWidth(s))
		if styleHeader {
			return pal.Heading.Render(s) + strings.Repeat(" ", pad)
		}
		return s + strings.Repeat(" ", pad)
	}

	sep := pal.Gutter.Render(" │ ")
	for rIdx, r := range rows {
		cells := make([]string, cols)
		for c, cell := range r {
			cells[c] = padCell(cell, colW[c], rIdx == 0)
		}
		out = append(out, strings.Join(cells, sep))
		if rIdx == 0 {
			div := make([]string, cols)
			for c, w := range colW {
				div[c] = strings.Repeat("─", max(1, w))
			}
			out = append(out, pal.Gutter.Render(strings.Join(div, "─┼─")))
		}
	}
	return out
}

func renderPlainFallback(rawRows []string, width int) []string {
	var out []string
	for _, r := range rawRows {
		out = append(out, WrapLines(r, width)...)
	}
	return out
}

func headingStyle(level int, pal Palette) anyStyle {
	switch level {
	case 1:
		return pal.Brand
	case 2:
		return pal.Heading
	default:
		return pal.HeadingSub
	}
}

// renderInline 渲染行内 `code`、**bold**、*italic*；未闭合标记按字面保留。
func renderInline(s string, pal Palette) string {
	return renderInlineStyled(s, pal, nil)
}

func renderInlineStyled(s string, pal Palette, base anyStyle) string {
	var b strings.Builder
	writePlain := func(chunk string) {
		if chunk == "" {
			return
		}
		if base != nil {
			b.WriteString(base.Render(chunk))
		} else {
			b.WriteString(chunk)
		}
	}
	plainStart := 0
	for i := 0; i < len(s); {
		switch {
		case s[i] == '`':
			end := strings.IndexByte(s[i+1:], '`')
			if end > 0 {
				writePlain(s[plainStart:i])
				code := s[i+1 : i+1+end]
				b.WriteString(pal.InlineCode.Render(code))
				i += end + 2
				plainStart = i
				continue
			}
		case strings.HasPrefix(s[i:], "**"):
			end := strings.Index(s[i+2:], "**")
			if end > 0 {
				writePlain(s[plainStart:i])
				b.WriteString(pal.Bold.Render(s[i+2 : i+2+end]))
				i += end + 4
				plainStart = i
				continue
			}
		case s[i] == '*':
			end := strings.IndexByte(s[i+1:], '*')
			if end > 0 {
				writePlain(s[plainStart:i])
				b.WriteString(pal.Italic.Render(s[i+1 : i+1+end]))
				i += end + 2
				plainStart = i
				continue
			}
		}
		i++
	}
	writePlain(s[plainStart:])
	return b.String()
}

// splitMarkdownCommitIndex 返回流式未提交缓冲中可安全增量提交进 scrollback 的字节前缀长度。
// 仅在顶层空行边界（处于围栏代码块 ``` / ~~~ 之外且已有非空内容）处切分，避免截断未闭合代码块或未完成表格。
func splitMarkdownCommitIndex(s string) int {
	inFence := false
	var fenceChar byte
	fenceLen := 0
	hasContent := false
	commitIdx := 0

	for i := 0; i < len(s); {
		nl := strings.IndexByte(s[i:], '\n')
		if nl < 0 {
			break
		}
		lineEnd := i + nl
		line := strings.TrimSuffix(s[i:lineEnd], "\r")
		trimmed := strings.TrimSpace(line)

		if !inFence {
			if ch, n, ok := parseFenceOpen(trimmed); ok {
				inFence, fenceChar, fenceLen = true, ch, n
				hasContent = true
			} else if trimmed == "" {
				if hasContent {
					commitIdx = lineEnd + 1
				}
			} else {
				hasContent = true
			}
		} else if isFenceClose(trimmed, fenceChar, fenceLen) {
			inFence = false
		}
		i = lineEnd + 1
	}
	return commitIdx
}

func parseFenceOpen(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0, false
	}
	return ch, n, true
}

func isFenceClose(trimmed string, ch byte, minLen int) bool {
	if len(trimmed) < minLen {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

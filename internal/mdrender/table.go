package mdrender

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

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

// renderTable 整表自适应排版：按显示宽度计算列宽；当 maxWidth > 0 且总宽超限时，
// 优先收缩最宽列并在单元格内部做 SGR 安全的软换行，确保表头分隔线与列竖线
// 永不因终端自动折行而断裂错位。
func renderTable(lines []string, st styles, maxWidth int) []string {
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
	for c := range widths {
		if widths[c] < 1 {
			widths[c] = 1
		}
	}
	if maxWidth > 0 {
		widths = fitTableWidths(widths, maxWidth)
	}

	colSep := st.hr.Render(" │ ")
	crossSep := st.hr.Render("─┼─")

	var out []string
	for i, r := range rendered {
		wrapped := make([][]string, cols)
		rowHeight := 1
		for c, cell := range r {
			wrapped[c] = wrapStyledCell(cell, widths[c])
			if len(wrapped[c]) > rowHeight {
				rowHeight = len(wrapped[c])
			}
		}
		for sub := 0; sub < rowHeight; sub++ {
			var sb strings.Builder
			sb.WriteString("  ")
			for c := 0; c < cols; c++ {
				part := ""
				if sub < len(wrapped[c]) {
					part = wrapped[c][sub]
				}
				pad := widths[c] - uniseg.StringWidth(ansi.Strip(part))
				if pad < 0 {
					pad = 0
				}
				sb.WriteString(part)
				if c < cols-1 || pad > 0 {
					// 末列若无右竖线可省略尾随空格，减少终端行尾 pending-wrap 风险
					if c < cols-1 {
						sb.WriteString(strings.Repeat(" ", pad))
					}
				}
				if c < cols-1 {
					sb.WriteString(colSep)
				}
			}
			out = append(out, sb.String())
		}
		if i == 0 {
			var hr strings.Builder
			hr.WriteString("  ")
			for c := 0; c < cols; c++ {
				hr.WriteString(st.hr.Render(strings.Repeat("─", widths[c])))
				if c < cols-1 {
					hr.WriteString(crossSep)
				}
			}
			out = append(out, hr.String())
		}
	}
	return out
}

// fitTableWidths 把列宽压缩进终端可用宽度（留 1 列防 pending-wrap）：
// 每次从当前最宽的列减 1，尽量保全窄列（如「方向」「状态」）不被挤碎。
func fitTableWidths(natural []int, maxWidth int) []int {
	cols := len(natural)
	out := append([]int(nil), natural...)
	// 2 列左缩进 + (cols-1)*3 列分隔符 + 1 列右余量
	overhead := 2 + (cols-1)*3 + 1
	avail := maxWidth - overhead
	if avail < cols {
		avail = cols
	}
	sum := 0
	for _, w := range out {
		sum += w
	}
	if sum <= avail {
		return out
	}
	minCol := 6
	if avail/cols < minCol {
		minCol = max(1, avail/cols)
	}
	for sum > avail {
		best := -1
		for c, w := range out {
			if w > minCol && (best < 0 || w > out[best]) {
				best = c
			}
		}
		if best < 0 {
			// 所有列都到下限仍超宽，放开到 1 列兜底
			for c, w := range out {
				if w > 1 && (best < 0 || w > out[best]) {
					best = c
				}
			}
		}
		if best < 0 {
			break
		}
		out[best]--
		sum--
	}
	return out
}

// wrapStyledCell 按显示列宽折行单个单元格，保留跨行 SGR 样式且绝不劈开 CJK/grapheme。
func wrapStyledCell(s string, width int) []string {
	if width < 1 {
		width = 1
	}
	if uniseg.StringWidth(ansi.Strip(s)) <= width {
		return []string{s}
	}
	var lines []string
	var cur strings.Builder
	var activeSGR strings.Builder
	cells := 0
	hasStyle := false

	flush := func() {
		if hasStyle {
			cur.WriteString("\x1b[0m")
		}
		lines = append(lines, cur.String())
		cur.Reset()
		if activeSGR.Len() > 0 {
			cur.WriteString(activeSGR.String())
			hasStyle = true
		} else {
			hasStyle = false
		}
		cells = 0
	}

	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			end := i + 2
			for end < len(s) && !(s[end] >= '@' && s[end] <= '~') {
				end++
			}
			if end < len(s) {
				tok := s[i : end+1]
				cur.WriteString(tok)
				if s[end] == 'm' {
					if tok == "\x1b[m" || tok == "\x1b[0m" {
						activeSGR.Reset()
					} else {
						activeSGR.WriteString(tok)
						hasStyle = true
					}
				}
				i = end + 1
				continue
			}
		}
		// 扫描到下一个 ESC 前的纯文本段
		nextEsc := strings.IndexByte(s[i:], '\x1b')
		seg := s[i:]
		if nextEsc > 0 {
			seg = s[i : i+nextEsc]
		} else if nextEsc == 0 {
			// 孤立 ESC 字节
			cur.WriteByte(s[i])
			i++
			continue
		}
		g := uniseg.NewGraphemes(seg)
		for g.Next() {
			cl := g.Str()
			w := uniseg.StringWidth(cl)
			if w < 1 {
				w = 1
			}
			if cells > 0 && cells+w > width {
				flush()
				// 折行后吞掉行首多余空格，避免续行缩进歪斜
				if cl == " " {
					continue
				}
			}
			cur.WriteString(cl)
			cells += w
		}
		i += len(seg)
	}
	if cur.Len() > 0 || len(lines) == 0 {
		if hasStyle && !strings.HasSuffix(cur.String(), "\x1b[0m") && !strings.HasSuffix(cur.String(), "\x1b[m") {
			cur.WriteString("\x1b[0m")
		}
		lines = append(lines, cur.String())
	}
	return lines
}

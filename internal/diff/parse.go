package diff

import "fmt"

// Line 是结构化 diff 的一行(#50):Kind 取 ' ' 上下文 / '-' 删除 / '+' 新增 /
// '@' hunk 头 / '~' 跳行占位(Text 里仍是 … 字符)。OldNo/NewNo 是还原出的旧/新文件行号(0 = 该侧无行)。
type Line struct {
	Kind  byte
	OldNo int
	NewNo int
	Text  string // 正文(不含前缀字符;hunk 头则是完整 @@ 行)
}

// Parse 返回带行号与 hunk 头的结构化 diff(#50)。渲染层(权限摘要、工具块、
// Ctrl+O、全屏查看器)共用它,避免四处各写一份行号/折叠逻辑。
// 大输入退化为一行摘要(与 Text 同口径),不撑爆界面。
func Parse(oldText, newText string) []Line {
	all, ok := rawOps(oldText, newText)
	if !ok || len(all) == 0 {
		if oldText == newText {
			return nil
		}
		return []Line{{Kind: '~', Text: summary(countLines(oldText), countLines(newText))}}
	}
	// 每个位置对应的旧/新文件行号(1 基)。
	oldAt, newAt := make([]int, len(all)+1), make([]int, len(all)+1)
	oldNo, newNo := 1, 1
	for i, o := range all {
		oldAt[i], newAt[i] = oldNo, newNo
		switch o.kind {
		case ' ':
			oldNo++
			newNo++
		case '-':
			oldNo++
		case '+':
			newNo++
		}
	}
	oldAt[len(all)], newAt[len(all)] = oldNo, newNo

	var changes []int
	for i, o := range all {
		if o.kind != ' ' {
			changes = append(changes, i)
		}
	}
	var out []Line
	prevEnd := 0
	for p := 0; p < len(changes); {
		first := changes[p]
		last := first
		for p+1 < len(changes) && changes[p+1]-last <= contextLines*2 {
			p++
			last = changes[p]
		}
		start := first - contextLines
		if start < 0 {
			start = 0
		}
		if start > prevEnd {
			out = append(out, Line{Kind: '~', Text: "…"})
		} else if start < prevEnd {
			start = prevEnd
		}
		end := last + 1 + contextLines
		if end > len(all) {
			end = len(all)
		}
		oldCount, newCount := 0, 0
		for i := start; i < end; i++ {
			switch all[i].kind {
			case ' ':
				oldCount++
				newCount++
			case '-':
				oldCount++
			case '+':
				newCount++
			}
		}
		oStart, nStart := oldAt[start], newAt[start]
		if oldCount == 0 {
			oStart--
		}
		if newCount == 0 {
			nStart--
		}
		out = append(out, Line{Kind: '@',
			Text: fmt.Sprintf("@@ -%d,%d +%d,%d @@", oStart, oldCount, nStart, newCount)})
		for i := start; i < end; i++ {
			o, n := oldAt[i], newAt[i]
			if all[i].kind == '+' {
				o = 0 // 新增行没有旧文件行号
			}
			if all[i].kind == '-' {
				n = 0 // 删除行没有新文件行号
			}
			out = append(out, Line{Kind: all[i].kind, OldNo: o, NewNo: n, Text: all[i].text})
		}
		prevEnd = end
		p++
	}
	if len(out) > maxOutput {
		out = append(out[:maxOutput], Line{Kind: '~', Text: "…"})
	}
	return out
}

// ParseAll 返回不折叠的完整结构化 diff(#50 z 展开):一个 hunk 头 + 全部行,
// 带旧/新行号。与 Parse 的 ±3 上下文窗口互补,由查看器的 z 切换。
func ParseAll(oldText, newText string) []Line {
	all, ok := rawOps(oldText, newText)
	if !ok || len(all) == 0 {
		if oldText == newText {
			return nil
		}
		return []Line{{Kind: '~', Text: summary(countLines(oldText), countLines(newText))}}
	}
	oldAt, newAt := make([]int, len(all)+1), make([]int, len(all)+1)
	oldNo, newNo := 1, 1
	for i, o := range all {
		oldAt[i], newAt[i] = oldNo, newNo
		switch o.kind {
		case ' ':
			oldNo++
			newNo++
		case '-':
			oldNo++
		case '+':
			newNo++
		}
	}
	out := make([]Line, 0, len(all)+1)
	out = append(out, Line{Kind: '@', Text: fmt.Sprintf("@@ -1,%d +1,%d @@", countLines(oldText), countLines(newText))})
	for i, o := range all {
		on, nn := oldAt[i], newAt[i]
		if o.kind == '+' {
			on = 0
		}
		if o.kind == '-' {
			nn = 0
		}
		out = append(out, Line{Kind: o.kind, OldNo: on, NewNo: nn, Text: o.text})
	}
	return out
}

// rawOps 是 Text 与 Parse 共用的行级比较核心:失败(超大/无变更)返回 ok=false。
// 刻意不复用 Text 的输出拼装,保证既有 diff 字符串逐字节不变。
func rawOps(oldText, newText string) ([]op, bool) {
	oldLines, newLines := splitLines(oldText), splitLines(newText)
	if len(oldLines)+len(newLines) > maxLines {
		return nil, false
	}
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	midOld := oldLines[prefix : len(oldLines)-suffix]
	midNew := newLines[prefix : len(newLines)-suffix]
	if len(midOld)*len(midNew) > maxCells {
		return nil, false
	}
	ops := lcsOps(midOld, midNew)
	all := make([]op, 0, len(oldLines)+len(newLines))
	for _, s := range oldLines[:prefix] {
		all = append(all, op{' ', s})
	}
	all = append(all, ops...)
	for _, s := range oldLines[len(oldLines)-suffix:] {
		all = append(all, op{' ', s})
	}
	for _, o := range all {
		if o.kind != ' ' {
			return all, true
		}
	}
	return nil, false
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return len(splitLines(s))
}

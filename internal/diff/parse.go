package diff

import (
	"fmt"
	"strings"
)

// Line 是结构化 diff 的一行(#50):Kind 取 ' ' 上下文 / '-' 删除 / '+' 新增 /
// '@' hunk 头 / '~' 跳行占位(Text 里仍是 … 字符)。OldNo/NewNo 是还原出的旧/新文件行号(0 = 该侧无行)。
type Line struct {
	Kind  byte
	OldNo int
	NewNo int
	Text  string // 正文(不含前缀字符;hunk 头则是完整 @@ 行)
}

// Stats 报告原文字节变化及完整的行级增删数(#97)。
// 预算内的比较若发现原文字节不同但逻辑行序列相同(如增删末尾 LF),
// 则 Changed、CountsKnown 均为 true,Added、Removed 均为 0。
// 超预算的改动 CountsKnown 为 false。#98 应保留变更说明,避免仅显示 +0 -0。
type Stats struct {
	Changed     bool
	Added       int
	Removed     int
	CountsKnown bool // false 时 Added/Removed 不可用(#97)。
}

// Parse 返回带行号与 hunk 头的有界结构化 diff(#50)。
func Parse(oldText, newText string) []Line {
	lines, _ := ParseWithStats(oldText, newText)
	return lines
}

// ParseWithStats 在裁剪展示行前取得全量统计(#97)。仅增删非空原文的末尾
// LF 且逻辑行序列相同时,返回变更摘要与已知 0/0;空原文变为 "\n" 是新增
// 一行(#98)。超预算则标记计数不可信。
func ParseWithStats(oldText, newText string) ([]Line, Stats) {
	all, stats := rawOps(oldText, newText)
	if len(all) == 0 {
		return changedSummary(oldText, newText, stats), stats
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
	return out, stats
}

// ParseAll 返回不折叠的完整结构化 diff(#50 z 展开):一个 hunk 头 + 全部行,
// 带旧/新行号。与 Parse 的 ±3 上下文窗口互补,由查看器的 z 切换。
// 仅末尾 LF 改动同样保留摘要,以呈现 ParseWithStats 所报告的字节变化。
func ParseAll(oldText, newText string) []Line {
	all, stats := rawOps(oldText, newText)
	if len(all) == 0 {
		return changedSummary(oldText, newText, stats)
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

// changedSummary 保留仅末尾 LF 变化时既有的已修改提示(#97)。
func changedSummary(oldText, newText string, stats Stats) []Line {
	if !stats.Changed {
		return nil
	}
	return []Line{{Kind: '~', Text: summary(countLines(oldText), countLines(newText))}}
}

// rawOps 共用一次行级比较。只有超预算时行数不可信(#97)。
func rawOps(oldText, newText string) ([]op, Stats) {
	if oldText == newText {
		return nil, Stats{CountsKnown: true}
	}
	stats := Stats{Changed: true}
	oldLines, newLines := splitLines(oldText), splitLines(newText)
	if len(oldLines)+len(newLines) > maxLines {
		return nil, stats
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
		return nil, stats
	}
	ops, added, removed := lcsOps(midOld, midNew)
	stats.Added, stats.Removed, stats.CountsKnown = added, removed, true
	if added == 0 && removed == 0 {
		return nil, stats
	}

	all := make([]op, 0, len(oldLines)+len(newLines))
	for _, s := range oldLines[:prefix] {
		all = append(all, op{' ', s})
	}
	all = append(all, ops...)
	for _, s := range oldLines[len(oldLines)-suffix:] {
		all = append(all, op{' ', s})
	}
	return all, stats
}

func countLines(s string) int {
	n := strings.Count(s, "\n")
	if s != "" && s[len(s)-1] != '\n' {
		n++
	}
	return n
}

package ui

import "strings"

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

// uncommittedFinalizedSuffix 从 EventTextFinalized 的全量文本中剥离已增量提交过的前缀：
//  1. 精确字节前缀命中直接切片；
//  2. 回退为按非空修剪行逐行对齐，遇到首个未匹配行即停止，既不因段落空行重排重复打印已落盘行，
//     也绝不吞掉后续新增正文行。
func uncommittedFinalizedSuffix(committed, finalText string) string {
	if committed == "" {
		return finalText
	}
	if strings.HasPrefix(finalText, committed) {
		return finalText[len(committed):]
	}

	commLines := nonEmptyTrimmedLines(committed)
	if len(commLines) == 0 {
		return finalText
	}

	ci := 0
	cutOffset := 0
	firstLine := ""
	firstLineEnd := -1
	for i := 0; i < len(finalText) && ci < len(commLines); {
		nl := strings.IndexByte(finalText[i:], '\n')
		lineEnd := len(finalText)
		nextStart := len(finalText)
		if nl >= 0 {
			lineEnd = i + nl
			nextStart = lineEnd + 1
		}
		trimmed := strings.TrimSpace(strings.TrimSuffix(finalText[i:lineEnd], "\r"))
		if trimmed == "" {
			i = nextStart
			continue
		}
		if firstLineEnd < 0 {
			firstLine = trimmed
			firstLineEnd = nextStart
		}
		if trimmed == commLines[ci] || (ci == 0 && len(commLines) == 1 && strings.HasPrefix(trimmed, commLines[0])) {
			ci++
			cutOffset = nextStart
			i = nextStart
			continue
		}
		break
	}

	if cutOffset == 0 && firstLineEnd > 0 && isLineRevision(firstLine, commLines[0]) {
		cutOffset = firstLineEnd
	}
	return strings.TrimLeft(finalText[cutOffset:], "\r\n")
}

func nonEmptyTrimmedLines(s string) []string {
	var out []string
	for _, raw := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(strings.TrimSuffix(raw, "\r")); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func isLineRevision(line, committedLine string) bool {
	if line == "" || committedLine == "" {
		return false
	}
	if strings.HasPrefix(line, committedLine) || strings.HasPrefix(committedLine, line) {
		return true
	}
	f1 := strings.Fields(line)
	f2 := strings.Fields(committedLine)
	return len(f1) > 0 && len(f2) > 0 && f1[0] == f2[0]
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

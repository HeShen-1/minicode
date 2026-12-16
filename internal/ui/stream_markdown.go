package ui

import "strings"

// splitMarkdownCommitIndex 返回流式未提交缓冲中可安全增量提交进 scrollback 的字节前缀长度。
// 仅在顶层空行边界（处于围栏代码块 ``` / ~~~ 之外且已有非空内容）处切分，避免截断未闭合代码块或未完成表格。
func splitMarkdownCommitIndex(s string) int {
	ends := splitMarkdownBlockEnds(s)
	if len(ends) == 0 {
		return 0
	}
	return ends[len(ends)-1]
}

// splitMarkdownBlockEnds 返回字符串中所有已完结顶层块（处于代码围栏 ``` / ~~~ 之外且非空）在空行之后的结束字节偏移。
func splitMarkdownBlockEnds(s string) []int {
	inFence := false
	var fenceChar byte
	fenceLen := 0
	hasContent := false
	var ends []int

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
					ends = append(ends, lineEnd+1)
					hasContent = false
				} else if len(ends) > 0 {
					// 合并连续空行到上一个已完成块的尾部偏移，避免把多余空行误计为新块。
					ends[len(ends)-1] = lineEnd + 1
				}
			} else {
				hasContent = true
			}
		} else if isFenceClose(trimmed, fenceChar, fenceLen) {
			inFence = false
		}
		i = lineEnd + 1
	}
	return ends
}

// trimCommittedMarkdownPrefix 从 EventTextFinalized 的全量文本中剥离已增量提交过的前缀段落，
// 即便终稿对已提交段落做了微调或首尾修剪，也绝不重复打印已落入 scrollback 的段落。
func trimCommittedMarkdownPrefix(finalText, committedPrefix string) string {
	if committedPrefix == "" {
		return finalText
	}
	if strings.HasPrefix(finalText, committedPrefix) {
		return finalText[len(committedPrefix):]
	}
	trimmedCommit := strings.TrimSpace(committedPrefix)
	if trimmedCommit == "" {
		return finalText
	}
	if strings.TrimSpace(finalText) == trimmedCommit {
		return ""
	}
	leftTrimmed := strings.TrimLeft(finalText, " \t\r\n")
	if strings.HasPrefix(leftTrimmed, trimmedCommit) {
		rest := leftTrimmed[len(trimmedCommit):]
		if rest == "" || rest[0] == '\n' || rest[0] == '\r' {
			return strings.TrimLeft(rest, "\r\n")
		}
	}
	committedBlocks := len(splitMarkdownBlockEnds(committedPrefix))
	if committedBlocks <= 0 {
		return ""
	}
	finalEnds := splitMarkdownBlockEnds(finalText)
	if len(finalEnds) < committedBlocks {
		return ""
	}
	return finalText[finalEnds[committedBlocks-1]:]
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

// Package sessions 是会话事件流落盘(#16):一会话一 JSONL 文件,
// append-only,逐行一个事件(session_meta / turn_start / message / turn_end / compact)。
// 本包只做写路径;列表与 resume 属于 #19。
// 事件设计的关键约束:重放 = 逐事件重建 []llm.Message,零 IR 转换成本——
// message 事件直接内嵌 IR 消息,compact 事件直接内嵌替换后的消息。
package sessions

import (
	"regexp"
	"strings"
	"time"
	"unicode"
)

var multiDash = regexp.MustCompile(`-{2,}`)

// FileName 会话文件名:时间戳 + 首问摘要(最多 30 个 rune,消毒为文件名安全字符)。
// 例:20261116-153045_怎么解析-JSON-文件.jsonl
func FileName(now time.Time, firstQuestion string) string {
	return now.Format("20060102-150405") + "_" + sanitizeSummary(firstQuestion) + ".jsonl"
}

// sanitizeSummary 把首问压成 30 rune 的文件名安全摘要:
// 字母/数字/-/_/. 保留,其余(空格、路径分隔符、标点)一律变 '-',收尾再修边。
func sanitizeSummary(q string) string {
	var sb strings.Builder
	n := 0
	for _, r := range q {
		if n >= 30 {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('-')
		}
		n++
	}
	s := multiDash.ReplaceAllString(strings.Trim(sb.String(), "-."), "-")
	if s == "" {
		return "session"
	}
	return s
}

// ProjectSlug 项目 slug:cwd 全路径小写、非字母数字压成 '-'。
// 用全路径而不是目录名:不同目录下的同名项目不混档。
func ProjectSlug(projectPath string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(projectPath) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('-')
		}
	}
	if s := strings.Trim(sb.String(), "-"); s != "" {
		return multiDash.ReplaceAllString(s, "-")
	}
	return "unknown"
}

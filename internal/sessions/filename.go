package sessions

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var multiDash = regexp.MustCompile(`-{2,}`)

// FileName 保留旧调用签名，文件名只使用时间戳和固定标签。
func FileName(now time.Time, _ string) string {
	return now.Format("20060102-150405") + "_session.jsonl"
}

func projectDir(canonical string) string {
	hash := sha256.Sum256([]byte(canonical))
	return fmt.Sprintf("project-%s-%x", sanitizeSummary(filepath.Base(canonical)), hash[:6])
}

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

// ProjectSlug 仅用于查找旧格式的目录。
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

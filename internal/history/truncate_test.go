package history

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/HeShen-1/mini-agent/internal/config"
)

func TestTruncateSmallPassesThrough(t *testing.T) {
	small := "一行\n两行\n"
	if got := Truncate(small); got != small {
		t.Fatalf("small text should pass through, got %q", got)
	}
}

func TestTruncateCutsAndMarks(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < config.MaxToolLines+20; i++ {
		sb.WriteString("x\n")
	}
	got := Truncate(sb.String())
	if !strings.Contains(got, "已截断") {
		t.Fatalf("want truncation marker, got tail %q", got[len(got)-60:])
	}
	if n := strings.Count(got, "\n"); n > config.MaxToolLines+2 {
		t.Fatalf("truncated text still too long: %d newlines", n)
	}
}

// 截断点落在多字节字符中间会产出裸 \xe8 类无效字节(2026-11-17 验收发现)。
func TestTruncateRuneSafe(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < config.MaxToolLines*2; i++ {
		sb.WriteString(strings.Repeat("验收截断", 50)) // 全 3 字节 rune,必超 MaxToolChars
		sb.WriteString("\n")
	}
	got := Truncate(sb.String())
	if !utf8.ValidString(got) {
		t.Fatalf("截断产出无效 UTF-8(把多字节字符拦腰砍断了)")
	}
}

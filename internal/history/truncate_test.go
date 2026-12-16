package history

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/HeShen-1/minicode/internal/config"
)

func TestTruncateSmallPassesThrough(t *testing.T) {
	small := "一行\n两行\n"
	if got := Truncate(small); got != small {
		t.Fatalf("small text should pass through, got %q", got)
	}
}

// 行数不超但字符超(如一条长 JSON 行 / 40 行宽 grep 输出):旧实现
// lines[:50] 对 2 行切片直接 panic,把整个 agent 带崩。必须按字符安全截断(留头+留尾)、不 panic。
func TestTruncateCharsOverflowFewLines(t *testing.T) {
	in := strings.Repeat("长", 2000) + "\nTAIL_ERROR_LINE" // 2 行,6000+ 字节
	got := Truncate(in)
	if !strings.Contains(got, "已截断") || !utf8.ValidString(got) {
		t.Fatalf("应按字符截断并保持 UTF-8 合法, got tail %q", got[len(got)-40:])
	}
	if !strings.Contains(got, "TAIL_ERROR_LINE") {
		t.Fatalf("头尾截断应保留末尾关键行, got %q", got[len(got)-80:])
	}
	if len(got) >= len(in) {
		t.Fatalf("截断后长度应显著小于原文: got=%d orig=%d", len(got), len(in))
	}
}

// 行数超限时同时保留开头上下文与末尾报错堆栈,省略中间行。
func TestTruncatePreservesHeadAndTail(t *testing.T) {
	t.Cleanup(func() { SetLimits(config.MaxToolLines, config.MaxToolChars) })
	SetLimits(10, 4000)
	var sb strings.Builder
	sb.WriteString("HEADER_LINE_0\n")
	for i := 1; i < 99; i++ {
		sb.WriteString("middle noise line\n")
	}
	sb.WriteString("FAIL: TestCriticalAssertion failed at line 99")
	got := Truncate(sb.String())
	if !strings.Contains(got, "HEADER_LINE_0") {
		t.Fatalf("应保留开头行, got:\n%s", got)
	}
	if !strings.Contains(got, "FAIL: TestCriticalAssertion") {
		t.Fatalf("应保留末尾报错行, got:\n%s", got)
	}
	if !strings.Contains(got, "省略中间") {
		t.Fatalf("应标注省略中间行数, got:\n%s", got)
	}
}

// SetLimits:[agent].tool_output_max_* 注入后 Truncate 按新上限工作;0 不改。
func TestTruncateSetLimits(t *testing.T) {
	t.Cleanup(func() { SetLimits(config.MaxToolLines, config.MaxToolChars) })
	SetLimits(10, 1000)
	if l, c := Limits(); l != 10 || c != 1000 {
		t.Fatalf("Limits = %d/%d", l, c)
	}
	SetLimits(0, 0)
	if l, c := Limits(); l != 10 || c != 1000 {
		t.Fatalf("0 不得改动上限, Limits = %d/%d", l, c)
	}
	in := strings.Repeat("a\n", 12)
	if got := Truncate(in); strings.Count(got, "a\n") != 10 || !strings.Contains(got, "已截断") {
		t.Fatalf("应按 10 行截断, got %q", got)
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

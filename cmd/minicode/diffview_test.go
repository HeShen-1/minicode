package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

// #50:plain 纯前缀字符、无色无行号;富主题带行号栏与令牌色。
func TestRenderDiffTokens(t *testing.T) {
	old, new := "a\nb\nc\n", "a\nB\nc\n"
	withTheme(t, theme.Plain())
	plain := strings.Join(renderDiff(old, new, false, true), "\n")
	if ansi.Strip(plain) != plain {
		t.Fatalf("plain 不该有颜色码: %q", plain)
	}
	if strings.Contains(plain, "│") {
		t.Fatalf("plain 不该出行号栏: %q", plain)
	}
	if !strings.Contains(plain, "-b") || !strings.Contains(plain, "+B") {
		t.Fatalf("plain 应保留 ± 前缀: %q", plain)
	}

	withTheme(t, theme.Spectrum())
	rich := strings.Join(renderDiff(old, new, false, true), "\n")
	if ansi.Strip(rich) == rich {
		t.Fatalf("富主题应有令牌色: %q", rich)
	}
	if !strings.Contains(ansi.Strip(rich), "│") {
		t.Fatalf("富主题应有行号栏: %q", rich)
	}
}

// #50:权限摘要 ≤3 行;展开 z 后全文比折叠版行数多。
func TestDiffSummaryAndExpand(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var b strings.Builder
	for i := 0; i < 40; i++ {
		b.WriteString("line\n")
	}
	text := "-old\n+new\n"
	if got := diffSummaryLines(text); len(got) > 3 {
		t.Fatalf("摘要应 ≤3 行, got %d", len(got))
	}
	old, new := b.String(), strings.Replace(b.String(), "line\n", "LINE\n", 1)
	folded := renderDiff(old, new, false, true)
	full := renderDiff(old, new, true, true)
	if len(full) <= len(folded) {
		t.Fatalf("展开应比折叠多: full=%d folded=%d", len(full), len(folded))
	}
}

// 文本 diff 的行号(评审修复):跳行「…」之后的行号从文本恢复不出来,
// 留空栏不给错数;@@ 头按声明的起点重新锚定两侧行号。
func TestDiffLinesFromTextNumbering(t *testing.T) {
	text := "-a\n b\n+c\n…\n d\n+e\n"
	lines := diffLinesFromText(text)
	if len(lines) != 6 {
		t.Fatalf("行数, got %d", len(lines))
	}
	// 跳行前:行号按各自侧递增。
	if lines[0].Kind != '-' || lines[0].OldNo != 1 || lines[0].NewNo != 0 {
		t.Fatalf("首行应为 old 1, got %+v", lines[0])
	}
	if lines[2].Kind != '+' || lines[2].NewNo != 2 || lines[2].OldNo != 0 {
		t.Fatalf("+ 行应为 new 2, got %+v", lines[2])
	}
	// 跳行本身是 '~' 块。
	if lines[3].Kind != '~' {
		t.Fatalf("… 应为 ~ 块, got %+v", lines[3])
	}
	// 跳行之后:行号不可推,空栏(0 = 渲染留空)。
	if lines[4].OldNo != 0 || lines[5].NewNo != 0 {
		t.Fatalf("跳行后不得给错数, got %+v %+v", lines[4], lines[5])
	}

	// @@ 头重新锚定(unified 输入)。
	lines = diffLinesFromText("@@ -10,3 +20,3 @@\n ctx\n-old\n+new\n")
	if lines[1].OldNo != 10 || lines[2].OldNo != 11 {
		t.Fatalf("@@ 应重置 old 侧起点, got %+v %+v", lines[1], lines[2])
	}
	if lines[1].NewNo != 20 || lines[3].NewNo != 21 {
		t.Fatalf("@@ 应重置 new 侧起点, got %+v %+v", lines[1], lines[3])
	}
}

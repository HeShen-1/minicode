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

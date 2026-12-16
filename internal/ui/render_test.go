package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

func TestSanitizeControlChars(t *testing.T) {
	malicious := "\x1b[31mred\x1b[0m\x1b]52;c;ZGF0YQ==\x07\x1b]8;;https://evil.test\x1b\\link\x1b]8;;\x1b\\\u202espoof\r\nok\x07\x08\t1"
	block := SanitizeBlock(malicious)
	if strings.Contains(block, "\x1b") || strings.Contains(block, "\x07") || strings.Contains(block, "\r") || strings.Contains(block, "\u202e") {
		t.Fatalf("SanitizeBlock leaked control characters: %q", block)
	}
	if !strings.Contains(block, "red") || !strings.Contains(block, "link") || !strings.Contains(block, "ok") {
		t.Fatalf("SanitizeBlock lost visible text: %q", block)
	}

	inline := SanitizeInline("line1\n\x1b[1mline2\x1b[0m")
	if strings.Contains(inline, "\n") || strings.Contains(inline, "\x1b") {
		t.Fatalf("SanitizeInline leaked newline or escape: %q", inline)
	}
	if inline != "line1 line2" {
		t.Fatalf("SanitizeInline = %q, want %q", inline, "line1 line2")
	}
}

func TestRenderHeaderSingleLine(t *testing.T) {
	pal := NewPalette(true)
	for _, w := range []int{80, 40, 20} {
		got := RenderHeader("claude-sonnet", "default", "/home/river/orca/workspaces/minicode/m1-tui-prototype", w, pal)
		if strings.Contains(got, "\n") {
			t.Fatalf("width %d: header must be single line, got %q", w, got)
		}
		if cw := ansi.StringWidth(got); cw > w {
			t.Fatalf("width %d: header width %d exceeds limit: %q", w, cw, ansi.Strip(got))
		}
		if !strings.Contains(ansi.Strip(got), "minicode") {
			t.Fatalf("width %d: header missing brand name: %q", w, ansi.Strip(got))
		}
	}
}

func TestRenderMarkdownWidthAndDegradation(t *testing.T) {
	pal := NewPalette(false)
	md := strings.Join([]string{
		"# Title 标题",
		"",
		"- item with `code` and **bold** and *italic* 中文宽字符 🚀",
		"> quoted note",
		"",
		"| Name | Value |",
		"| --- | --- |",
		"| alpha | 123 |",
		"",
		"```go",
		"fmt.Println(\"hello\")",
		"```",
	}, "\n")

	for _, w := range []int{80, 40, 24} {
		out := RenderMarkdown(md, w, pal)
		for idx, line := range strings.Split(out, "\n") {
			if cw := ansi.StringWidth(line); cw > w {
				t.Errorf("width %d line %d exceeds width (%d > %d): %q", w, idx, cw, w, ansi.Strip(line))
			}
		}
		plain := ansi.Strip(out)
		if !strings.Contains(plain, "Title 标题") || !strings.Contains(plain, "alpha") {
			t.Errorf("width %d missing expected content: %q", w, plain)
		}
		// 宽屏走表格对齐分隔线，窄屏降级纯文本不画断裂竖线表格。
		if w == 80 && !strings.Contains(plain, "─┼─") {
			t.Errorf("width 80 expected aligned table divider, got:\n%s", plain)
		}
		if w == 24 && strings.Contains(plain, "─┼─") {
			t.Errorf("width 24 expected table plain-text degradation, got:\n%s", plain)
		}
	}

	// 未闭合代码围栏必须降级纯文本，不能吞掉内容。
	unclosed := "```go\nfunc broken() {\n  return\n"
	out := RenderMarkdown(unclosed, 40, pal)
	if !strings.Contains(ansi.Strip(out), "func broken()") {
		t.Fatalf("unclosed fence lost code text: %q", ansi.Strip(out))
	}
}

func TestRenderToolCommitBoundedDiffAndBilingualHint(t *testing.T) {
	var oldB, newB strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&oldB, "old %02d\n", i)
		fmt.Fprintf(&newB, "new %02d\n", i)
	}
	lines, stats := diff.ParseWithStats(oldB.String(), newB.String())

	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		for _, isDark := range []bool{false, true} {
			pal := NewPalette(isDark)
			msg := i18n.For(lang)
			rendered := RenderToolCommit(runner.ToolEvent{
				CallID: "c1",
				Name:   "edit_file",
				Status: sessions.ToolOK,
				Diff: &runner.SemanticDiff{
					Path:  "internal/ui/model.go",
					Lines: lines,
					Stats: stats,
				},
			}, 60, pal, msg)

			plain := ansi.Strip(rendered)
			// 双语下工具名恒为英文 Edit。
			if !strings.Contains(plain, "Edit internal/ui/model.go") {
				t.Fatalf("lang=%s dark=%v missing stable English tool name: %q", lang, isDark, plain)
			}
			// 必须携带 +/- 符号而非只靠颜色。
			if !strings.Contains(plain, " + new 01") && !strings.Contains(plain, " - old 01") {
				t.Fatalf("lang=%s dark=%v diff missing +/- markers:\n%s", lang, isDark, plain)
			}
			// 超过 maxInlineDiffLines 必须输出隐藏行数提示与 minicode inspect。
			if !strings.Contains(plain, "minicode inspect") {
				t.Fatalf("lang=%s dark=%v expected hidden lines hint:\n%s", lang, isDark, plain)
			}
			for _, l := range strings.Split(rendered, "\n") {
				if cw := ansi.StringWidth(l); cw > 60 {
					t.Errorf("lang=%s line exceeds width 60 (%d): %q", lang, cw, ansi.Strip(l))
				}
			}
		}
	}

	// 失败工具必须带 ✗ 标记并净化报错内容。
	failOut := ansi.Strip(RenderToolCommit(runner.ToolEvent{
		CallID: "c2",
		Name:   "run_command",
		Text:   "go test\n\x1b[31mFAIL\x1b[0m",
		Status: sessions.ToolFailed,
	}, 60, NewPalette(true), i18n.For(i18n.LangEN)))
	if !strings.HasPrefix(failOut, "✗ Bash") {
		t.Fatalf("failed tool should start with '✗ Bash', got: %q", failOut)
	}
	if strings.Contains(failOut, "\x1b") {
		t.Fatalf("failed tool output leaked ANSI: %q", failOut)
	}
}

func TestCanRememberRequest(t *testing.T) {
	cases := []struct {
		name        string
		req         permission.Request
		wantSession bool
		wantAlways  bool
	}{
		{
			name:        "simple safe command",
			req:         permission.Request{Action: permission.ActionExecute, Command: "go test ./internal/ui/..."},
			wantSession: true,
			wantAlways:  true,
		},
		{
			name:        "compound command disallowed",
			req:         permission.Request{Action: permission.ActionExecute, Command: "go test ./... && echo ok"},
			wantSession: false,
			wantAlways:  false,
		},
		{
			name:        "piped command disallowed",
			req:         permission.Request{Action: permission.ActionExecute, Command: "go test ./... | tee out.log"},
			wantSession: false,
			wantAlways:  false,
		},
		{
			name:        "redirected command disallowed",
			req:         permission.Request{Action: permission.ActionExecute, Command: "echo hi > out.txt"},
			wantSession: false,
			wantAlways:  false,
		},
		{
			name:        "blacklisted rm -rf disallowed",
			req:         permission.Request{Action: permission.ActionExecute, Command: "rm -rf /tmp/demo"},
			wantSession: false,
			wantAlways:  false,
		},
		{
			name:        "blacklisted sudo disallowed",
			req:         permission.Request{Action: permission.ActionExecute, Command: "sudo ls"},
			wantSession: false,
			wantAlways:  false,
		},
		{
			name:        "unparseable command disallowed",
			req:         permission.Request{Action: permission.ActionExecute, Command: `echo "unclosed`},
			wantSession: false,
			wantAlways:  false,
		},
		{
			name:        "file write session only",
			req:         permission.Request{Action: permission.ActionWrite, RelPath: "foo.go"},
			wantSession: true,
			wantAlways:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotS, gotA := CanRememberRequest(tc.req)
			if gotS != tc.wantSession || gotA != tc.wantAlways {
				t.Fatalf("CanRememberRequest = (%v, %v), want (%v, %v)", gotS, gotA, tc.wantSession, tc.wantAlways)
			}
		})
	}
}

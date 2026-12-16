package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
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

	// 在 Strip 之前的原始渲染输出上校验：模型正文、工具输出与文件名中的恶意序列不得透传。
	pal := NewPalette(true)
	rawMD := RenderMarkdown("safe \x1b]52;c;ZGF0YQ==\x07 \x1b]8;;https://evil.test\x1b\\click\x1b]8;;\x1b\\ \x1b[31minjected\x1b[0m \u202eabc", 80, pal)
	for _, forbidden := range []string{"\x1b]52", "\x1b]8;;", "\x1b[31m", "\x07", "\u202e"} {
		if strings.Contains(rawMD, forbidden) {
			t.Fatalf("raw RenderMarkdown leaked untrusted sequence %q in %q", forbidden, rawMD)
		}
	}

	rawTool := RenderToolCommit(runner.ToolEvent{
		CallID: "c-evil",
		Name:   "run_command",
		Text:   "cmd\n\x1b]52;c;YWJj\x07\x1b[31mFAIL\x1b[0m\u202e",
		Status: sessions.ToolFailed,
	}, 60, pal, i18n.For(i18n.LangEN))
	for _, forbidden := range []string{"\x1b]52", "\x1b[31mFAIL", "\x07", "\u202e"} {
		if strings.Contains(rawTool, forbidden) {
			t.Fatalf("raw RenderToolCommit leaked untrusted sequence %q in %q", forbidden, rawTool)
		}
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

func TestRenderMarkdownHugeIndentAndEscapedPipeTable(t *testing.T) {
	pal := NewPalette(true)

	// 回归 P1-5：超大前导缩进列表不可按折行数平方级放大内存。
	bomb := strings.Repeat(" ", 4096) + "- " + strings.Repeat("x", 4096)
	rendered := RenderMarkdown(bomb, 80, pal)
	if len(rendered) > len(bomb)*3 {
		t.Fatalf("huge-indent markdown amplified size: input=%d output=%d", len(bomb), len(rendered))
	}
	for idx, line := range strings.Split(rendered, "\n") {
		if cw := ansi.StringWidth(line); cw > 80 {
			t.Fatalf("huge-indent line %d width %d > 80", idx, cw)
		}
	}

	// 回归 P1-5：单元格含转义 \|（奇数反斜杠）保留在单元格内，含偶数反斜杠 a\\|b 正常作为列分隔符且不降级原文。
	escapedTable := strings.Join([]string{
		"| Expr | Meaning | Tail |",
		"| --- | --- | --- |",
		`| a \| b | pipe | KEEP_TAIL |`,
		`| a \\\| b | slashpipe | KEEP_ODD |`,
	}, "\n")
	plain := ansi.Strip(RenderMarkdown(escapedTable, 80, pal))
	if !strings.Contains(plain, "─┼─") || !strings.Contains(plain, "a | b") || !strings.Contains(plain, `a \| b`) || !strings.Contains(plain, "KEEP_TAIL") || !strings.Contains(plain, "KEEP_ODD") {
		t.Fatalf("escaped-pipe table lost content or degraded unexpectedly:\n%s", plain)
	}

	evenBackslashTable := strings.Join([]string{
		"| col1 | col2 |",
		"| --- | --- |",
		`| a\\|b |`,
	}, "\n")
	plainEven := ansi.Strip(RenderMarkdown(evenBackslashTable, 80, pal))
	if !strings.Contains(plainEven, "─┼─") {
		t.Fatalf("even-backslash a\\\\|b should split into 2 aligned columns, not degrade to raw:\n%s", plainEven)
	}
	if !strings.Contains(plainEven, `a\`) || !strings.Contains(plainEven, "│ b") {
		t.Fatalf("even-backslash table columns incorrect:\n%s", plainEven)
	}

	// 列数不一致的畸形表格必须降级原文保留全部列，不可截断丢列。
	mismatched := strings.Join([]string{
		"| A | B |",
		"| --- | --- |",
		"| 1 | 2 | EXTRA_COL |",
	}, "\n")
	plainBad := ansi.Strip(RenderMarkdown(mismatched, 80, pal))
	if !strings.Contains(plainBad, "EXTRA_COL") {
		t.Fatalf("mismatched table dropped trailing column:\n%s", plainBad)
	}
}

func TestRenderApprovalBarNarrowVisibilityAndNonColorSelection(t *testing.T) {
	pal := NewPalette(true)
	req := permission.PromptRequest{
		SessionID: "s1",
		CallID:    "c1",
		Request: permission.Request{
			Tool:    "run_command",
			Action:  permission.ActionExecute,
			Command: "go test ./internal/ui/...",
		},
		Reason: "Run tests in default mode",
	}

	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		msg := i18n.For(lang)
		ap := newApprovalState(ApprovalTarget{TurnID: 1, SessionID: "s1", CallID: "c1", GateID: "g1"}, req, "draft", nil, msg)

		// 切到 Always（索引 3）并在 40 列窄屏渲染：全部 4 个选项必须 100% 可见，且选中项带无色标记 ▸。
		ap.Selected = 3
		raw := RenderApprovalBar(ap, 40, 12, pal, msg)
		for idx, line := range strings.Split(raw, "\n") {
			if cw := ansi.StringWidth(line); cw > 40 {
				t.Errorf("lang=%s approval line %d width %d > 40: %q", lang, idx, cw, ansi.Strip(line))
			}
		}
		plain := ansi.Strip(raw)
		for _, want := range []string{"[n]", "[y]", "[s]", "[a]", msg.PermDeny, msg.PermOnce, msg.PermSession, msg.PermAlways} {
			if !strings.Contains(plain, want) {
				t.Fatalf("lang=%s narrow 40-col approval hid option %q:\n%s", lang, want, plain)
			}
		}
		wantSelected := fmt.Sprintf("▸[a] %s", msg.PermAlways)
		if !strings.Contains(plain, wantSelected) {
			t.Fatalf("lang=%s plain stripped approval missing non-color marker %q:\n%s", lang, wantSelected, plain)
		}
		if strings.Contains(plain, "▸[n]") {
			t.Fatalf("lang=%s unselected Deny should not carry ▸ marker:\n%s", lang, plain)
		}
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
			if !strings.Contains(plain, "Edit internal/ui/model.go") {
				t.Fatalf("lang=%s dark=%v missing stable English tool name: %q", lang, isDark, plain)
			}
			if !strings.Contains(plain, " + new 01") && !strings.Contains(plain, " - old 01") {
				t.Fatalf("lang=%s dark=%v diff missing +/- markers:\n%s", lang, isDark, plain)
			}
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
}

func TestCanRememberRequest(t *testing.T) {
	cases := []struct {
		name        string
		req         permission.Request
		wantSession bool
		wantAlways  bool
	}{
		{"simple safe command", permission.Request{Action: permission.ActionExecute, Command: "go test ./internal/ui/..."}, true, true},
		{"compound command disallowed", permission.Request{Action: permission.ActionExecute, Command: "go test ./... && echo ok"}, false, false},
		{"piped command disallowed", permission.Request{Action: permission.ActionExecute, Command: "go test ./... | tee out.log"}, false, false},
		{"redirected command disallowed", permission.Request{Action: permission.ActionExecute, Command: "echo hi > out.txt"}, false, false},
		{"blacklisted rm -rf disallowed", permission.Request{Action: permission.ActionExecute, Command: "rm -rf /tmp/demo"}, false, false},
		{"blacklisted sudo disallowed", permission.Request{Action: permission.ActionExecute, Command: "sudo ls"}, false, false},
		{"unparseable command disallowed", permission.Request{Action: permission.ActionExecute, Command: `echo "unclosed`}, false, false},
		{"file write session only", permission.Request{Action: permission.ActionWrite, RelPath: "foo.go"}, true, false},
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

func TestMarkdownHeadingsInlineCodeAndCompactTables(t *testing.T) {
	for _, isDark := range []bool{false, true} {
		pal := NewPalette(isDark)

		h1 := RenderMarkdown("# Primary Heading", 80, pal)
		h2 := RenderMarkdown("## Secondary Heading", 80, pal)
		h3 := RenderMarkdown("### Tertiary Heading", 80, pal)
		if strings.Contains(ansi.Strip(h1), "#") || strings.Contains(ansi.Strip(h2), "#") || strings.Contains(ansi.Strip(h3), "#") {
			t.Fatalf("dark=%v headings must strip raw # markers: %q / %q / %q", isDark, ansi.Strip(h1), ansi.Strip(h2), ansi.Strip(h3))
		}
		if h1 == h2 && pal.Brand.String() != pal.Heading.String() {
			t.Fatalf("dark=%v expected H1/H2 distinct styling: h1=%q h2=%q", isDark, h1, h2)
		}

		// 行内代码剥离反引号，围栏代码块保留字面反引号，未闭合单反引号原样保留。
		inlineMD := strings.Join([]string{
			"Call `tea.Println` and keep unmatched ` backtick.",
			"",
			"```go",
			"// literal `backticks` inside fence",
			"```",
		}, "\n")
		out := RenderMarkdown(inlineMD, 80, pal)
		lines := strings.Split(out, "\n")
		if strings.Contains(ansi.Strip(lines[0]), "`tea.Println`") {
			t.Fatalf("dark=%v inline code should strip backticks: %q", isDark, ansi.Strip(lines[0]))
		}
		if !strings.Contains(ansi.Strip(lines[0]), "tea.Println") || !strings.Contains(ansi.Strip(lines[0]), "unmatched ` backtick") {
			t.Fatalf("dark=%v inline code or unmatched backtick corrupted: %q", isDark, ansi.Strip(lines[0]))
		}
		if !strings.Contains(ansi.Strip(out), "literal `backticks` inside fence") {
			t.Fatalf("dark=%v fenced code block lost literal backticks:\n%s", isDark, ansi.Strip(out))
		}

		// 表格分隔线后必须紧邻首行数据，不能有多余空行。
		tableMD := "| ColA | ColB |\n| --- | --- |\n| r1a | r1b |\n| r2a | r2b |"
		tablePlain := ansi.Strip(RenderMarkdown(tableMD, 80, pal))
		tLines := strings.Split(tablePlain, "\n")
		divIdx := -1
		for i, l := range tLines {
			if strings.Contains(l, "─┼─") {
				divIdx = i
				break
			}
		}
		if divIdx < 0 || divIdx+1 >= len(tLines) {
			t.Fatalf("expected table divider and row, got:\n%s", tablePlain)
		}
		if !strings.Contains(tLines[divIdx+1], "r1a") {
			t.Fatalf("stray blank/unexpected line between divider and first data row:\n%s", tablePlain)
		}
	}
}

func TestDiffUnifiedOrderDeletionsBeforeAdditions(t *testing.T) {
	pal := NewPalette(true)
	msg := i18n.For(i18n.LangEN)

	// diff.ParseWithStats 输出同 hunk 变更，以及显式构造 + 在 - 之前的行都应按 - 先于 + 渲染。
	oldS := "keep\noldOne\noldTwo\ntail\n"
	newS := "keep\nnewOne\nnewTwo\ntail\n"
	lines, stats := diff.ParseWithStats(oldS, newS)
	rendered := RenderToolCommit(runner.ToolEvent{
		CallID: "e1",
		Name:   "edit_file",
		Status: sessions.ToolOK,
		Diff:   &runner.SemanticDiff{Path: "a.go", Lines: lines, Stats: stats},
	}, 80, pal, msg)
	plain := ansi.Strip(rendered)
	delIdx := strings.Index(plain, "- oldOne")
	addIdx := strings.Index(plain, "+ newOne")
	if delIdx < 0 || addIdx < 0 || delIdx >= addIdx {
		t.Fatalf("expected deletions before additions in unified diff:\n%s", plain)
	}

	mixed := []diff.Line{
		{Kind: '@', Text: "@@ -1,2 +1,2 @@"},
		{Kind: '+', NewNo: 1, Text: "added_first_in_slice"},
		{Kind: '-', OldNo: 1, Text: "removed_second_in_slice"},
	}
	outLines := renderDiffLines(mixed, 10, 60, pal, msg)
	joined := ansi.Strip(strings.Join(outLines, "\n"))
	if strings.Index(joined, "- removed_second_in_slice") >= strings.Index(joined, "+ added_first_in_slice") {
		t.Fatalf("expected normalized - before +:\n%s", joined)
	}
}

func TestRenderUserPromptBreathingRoomAndTurnFooter(t *testing.T) {
	pal := NewPalette(true)
	msg := i18n.For(i18n.LangEN)

	prompt := RenderUserPrompt("hello world", 60, pal)
	if !strings.HasPrefix(prompt, "\n") {
		t.Fatalf("expected leading blank line before user prompt, got %q", prompt)
	}
	if !strings.Contains(ansi.Strip(prompt), "› hello world") {
		t.Fatalf("missing prompt content: %q", ansi.Strip(prompt))
	}

	// TurnOK 不得重复打印 token 汇总（已由底部状态栏承载）。
	okFooter := RenderTurnFooter(&runner.TurnResult{
		Outcome: runner.TurnOK,
		Usage:   llm.Usage{Input: 1240, Output: 380},
	}, 80, pal, msg)
	if okFooter != "" {
		t.Fatalf("TurnOK footer must be empty to avoid duplicate token line, got %q", ansi.Strip(okFooter))
	}

	for _, outcome := range []runner.TurnOutcome{
		runner.TurnInterrupted,
		runner.TurnPermissionDenied,
		runner.TurnBudgetExceeded,
		runner.TurnFailed,
	} {
		got := RenderTurnFooter(&runner.TurnResult{Outcome: outcome}, 80, pal, msg)
		if strings.TrimSpace(ansi.Strip(got)) == "" {
			t.Fatalf("non-OK outcome %q must still render explicit footer", outcome)
		}
	}
}

func TestRenderTurnFooterWrapsLongErrorUpToFourLines(t *testing.T) {
	pal := NewPalette(true)
	msg := i18n.For(i18n.LangEN)

	// 2-3 line wrapped error preserves the full error reason without mid-sentence chop.
	res := &runner.TurnResult{
		Outcome: runner.TurnFailed,
		Err:     fmt.Errorf("missing API key for provider default: set ANTHROPIC_API_KEY or configure ~/.config/minicode/config.toml"),
	}
	out := RenderTurnFooter(res, 44, pal, msg)
	plain := ansi.Strip(out)
	lines := strings.Split(plain, "\n")
	if len(lines) < 2 || len(lines) > 4 {
		t.Fatalf("expected 2..4 wrapped lines, got %d:\n%s", len(lines), plain)
	}
	if !strings.HasPrefix(lines[0], "✗ ") || !strings.HasPrefix(lines[1], "  ") {
		t.Fatalf("expected '✗ ' prefix and '  ' continuation indent:\n%s", plain)
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w > 44 {
			t.Errorf("line %d exceeds width 44 (%d): %q", i, w, l)
		}
	}
	joined := strings.Join(lines, " ")
	if !strings.Contains(joined, "ANTHROPIC_API_KEY") || !strings.Contains(joined, "config.toml") {
		t.Fatalf("wrapped error lost key details:\n%s", plain)
	}

	// Extremely long errors are capped at 4 lines with ellipsis on line 4.
	huge := &runner.TurnResult{
		Outcome: runner.TurnFailed,
		Err:     errors.New(strings.Repeat("verylongreason ", 30)),
	}
	capped := ansi.Strip(RenderTurnFooter(huge, 40, pal, msg))
	capLines := strings.Split(capped, "\n")
	if len(capLines) != 4 {
		t.Fatalf("expected cap at 4 lines, got %d:\n%s", len(capLines), capped)
	}
	for i, l := range capLines {
		if w := ansi.StringWidth(l); w > 40 {
			t.Errorf("capped line %d exceeds width 40 (%d): %q", i, w, l)
		}
	}
	if !strings.HasSuffix(capLines[3], "…") {
		t.Fatalf("capped 4th line must end with ellipsis: %q", capLines[3])
	}
}

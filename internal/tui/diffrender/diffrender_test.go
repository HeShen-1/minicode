package diffrender_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/diffrender"
)

// #97:在同一份输入上交错调用,确认主题和词法语言只来自当次入参。
func TestRenderThemeAndLanguage(t *testing.T) {
	lines := []diff.Line{
		{Kind: '~', Text: "…"},
		{Kind: '@', Text: "@@ -8,2 +10,2 @@"},
		{Kind: '-', OldNo: 8, Text: "func f()"},
		{Kind: '+', NewNo: 10, Text: "def f(): # comment"},
		{Kind: ' ', OldNo: 9, NewNo: 11, Text: "context"},
	}
	spectrum, paperwhite := theme.Spectrum(), theme.Paperwhite()
	for _, tc := range []struct {
		name                     string
		th                       theme.Theme
		lang                     string
		coloredGo, coloredPython bool
	}{
		{"spectrum go", spectrum, "go", true, false},
		{"paperwhite python", paperwhite, "py", true, true},
		{"plain python", theme.Plain(), "py", false, false},
		{"spectrum without language", spectrum, "", false, false},
		{"spectrum go again", spectrum, "go", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := diffrender.Render(lines, diffrender.Options{Theme: tc.th, Lang: tc.lang, WithNo: true})
			if len(rows) != len(lines) {
				t.Fatalf("rendered %d rows, want %d", len(rows), len(lines))
			}
			if tc.th.Name == "plain" {
				want := []string{"…", "@@ -8,2 +10,2 @@", "-func f()", "+def f(): # comment", " context"}
				if !slices.Equal(rows, want) {
					t.Fatalf("plain rows = %q, want %q", rows, want)
				}
				return
			}
			want := []string{"…", "@@ -8,2 +10,2 @@", "    8       │ -func f()", "         10 │ +def f(): # comment", "    9    11 │  context"}
			sgr := regexp.MustCompile("\x1b\\[[0-9;]*m")
			foreground := regexp.MustCompile("^\x1b\\[(?:38;2;[0-9]+;[0-9]+;[0-9]+|0?)m$")
			for i, row := range rows {
				if ansi.Strip(row) != want[i] {
					t.Fatalf("row %d = %q, want %q", i, row, want[i])
				}
				for _, seq := range sgr.FindAllString(row, -1) {
					if !foreground.MatchString(seq) {
						t.Errorf("row %d emitted a non-foreground SGR: %q", i, seq)
					}
				}
				if i > 0 && !strings.HasSuffix(row, ansi.ResetStyle) {
					t.Errorf("row %d did not reset its color: %q", i, row)
				}
			}
			color := func(value, text string) string {
				return lipgloss.NewStyle().Foreground(lipgloss.Color(value)).Render(text)
			}
			if rows[0] != "…" || rows[1] != color(tc.th.DiffHunk, lines[1].Text) {
				t.Error("hunk and omission should use different presentation")
			}
			if got := strings.Contains(rows[2], color(tc.th.SyntaxKeyword, "func")); got != tc.coloredGo {
				t.Errorf("Go keyword color = %t, want %t in %q", got, tc.coloredGo, rows[2])
			}
			if got := strings.Contains(rows[3], color(tc.th.SyntaxKeyword, "def")); got != tc.coloredPython {
				t.Errorf("Python keyword color = %t, want %t in %q", got, tc.coloredPython, rows[3])
			}
			if got := strings.Contains(rows[3], color(tc.th.SyntaxComment, "# comment")); got != tc.coloredPython {
				t.Errorf("Python comment color = %t, want %t in %q", got, tc.coloredPython, rows[3])
			}
		})
	}
}

func TestRenderWidth(t *testing.T) {
	lines := []diff.Line{{Kind: '+', NewNo: 38, Text: "中👩‍💻文" + strings.Repeat("宽", 40)}}
	for _, tc := range []struct {
		width  int
		prefix string
	}{
		{60, "   38 │ +中👩‍💻文"},
		{59, "+中👩‍💻文"},
		{5, "+中…"},
	} {
		opts := diffrender.Options{Theme: theme.Spectrum(), WithNo: true, Width: tc.width}
		row := diffrender.Render(lines, opts)[0]
		plain := ansi.Strip(row)
		if !strings.HasPrefix(plain, tc.prefix) || !strings.HasSuffix(plain, "…") || ansi.StringWidth(row) > tc.width {
			t.Errorf("width %d yielded %q (%d columns), want prefix %q and bounded ellipsis",
				tc.width, plain, ansi.StringWidth(row), tc.prefix)
		}
		if !strings.HasSuffix(row, ansi.ResetStyle) {
			t.Errorf("truncated row did not reset color: %q", row)
		}
	}
}

// #97:ASCII 起始的 keycap 和原始 TAB 都曾让终端行越过宽度预算。
func TestRenderWidthKeycapsAndTabs(t *testing.T) {
	spectrum, plain := theme.Spectrum(), theme.Plain()
	for _, tc := range []struct {
		name  string
		th    theme.Theme
		text  string
		width int
		want  string
	}{
		{"keycap narrow", spectrum, "1️⃣abc", 3, "+…"},
		{"keycaps with line numbers", spectrum, strings.Repeat("1️⃣", 30), 60, "   38 │ +" + strings.Repeat("1️⃣", 25) + "…"},
		{"tab spectrum", spectrum, "\t中", 4, "+  …"},
		{"tab plain", plain, "\t中", 4, "+  …"},
		{"only the change marker fits", spectrum, "x", 1, "+"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := diffrender.Options{Theme: tc.th, WithNo: true, Width: tc.width}
			row := diffrender.Render([]diff.Line{{Kind: '+', NewNo: 38, Text: tc.text}}, opts)[0]
			if got := ansi.StringWidth(row); got > tc.width {
				t.Errorf("visible width = %d, budget = %d, row = %q", got, tc.width, row)
			}
			if got := ansi.Strip(row); got != tc.want {
				t.Errorf("row = %q, want %q", got, tc.want)
			}
			if strings.ContainsRune(row, '\t') || (tc.th.Name == "plain" && strings.ContainsRune(row, '\x1b')) {
				t.Errorf("unexpected control character in %q", row)
			}
		})
	}
}

// #97:词法段关闭 SGR 后,差异前景仍应覆盖普通正文。
func TestRenderSyntaxKeepsDiffForeground(t *testing.T) {
	th := theme.Spectrum()
	lines := []diff.Line{
		{Kind: '+', Text: "var value = \"abc\" + tail // note"},
		{Kind: '-', Text: "var value = \"abc\" + tail // note"},
	}
	for _, missingStringColor := range []bool{false, true} {
		opts := diffrender.Options{Theme: th, Lang: "go"}
		if missingStringColor {
			opts.Theme.SyntaxString = ""
		}
		rows := diffrender.Render(lines, opts)
		for i, diffColor := range []string{th.DiffAdd, th.DiffDel} {
			paint := func(color, text string) string {
				return lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(text)
			}
			stringColor := opts.Theme.SyntaxString
			if stringColor == "" {
				stringColor = diffColor
			}
			want := paint(diffColor, string(lines[i].Kind)) +
				paint(th.SyntaxKeyword, "var") +
				paint(diffColor, " value = ") +
				paint(stringColor, "\"abc\"") +
				paint(diffColor, " + tail ") +
				paint(th.SyntaxComment, "// note")
			if got := rows[i]; got != want {
				t.Errorf("row %d = %q, want %q", i, got, want)
			}
		}
	}
}

func TestRenderEscapesSourceControls(t *testing.T) {
	lines := []diff.Line{
		{Kind: '+', Text: "\x1b[41mdanger\a\r\u009b42m"},
		{Kind: '@', Text: "@@ \x1b[41mdanger"},
		{Kind: '~', Text: "…\x1b[41mdanger"},
	}
	sgr := regexp.MustCompile("\x1b\\[[0-9;]*m")
	onlyForeground := regexp.MustCompile("^\x1b\\[(?:38;2;[0-9]+;[0-9]+;[0-9]+|0?)m$")
	for _, width := range []int{0, 32} {
		for _, th := range []theme.Theme{theme.Spectrum(), theme.Plain()} {
			rows := diffrender.Render(lines, diffrender.Options{Theme: th, Width: width})
			want := []string{"+^[[41mdanger42m", "@@ ^[[41mdanger", "…^[[41mdanger"}
			for i, row := range rows {
				if got := ansi.Strip(row); got != want[i] {
					t.Errorf("%s width %d row %d = %q, want %q", th.Name, width, i, got, want[i])
				}
				for _, seq := range sgr.FindAllString(row, -1) {
					if th.Name == "plain" || !onlyForeground.MatchString(seq) {
						t.Errorf("unexpected SGR %q in %q", seq, row)
					}
				}
				if strings.ContainsAny(sgr.ReplaceAllString(row, ""), "\x1b\a\r\u009b") {
					t.Errorf("source controls leaked into row %q", row)
				}
			}
		}
	}
}

// #97:颜色重置可能把 Unicode 前置字符与后续关键字分成两个簇。
func TestRenderWidthAfterSyntaxColor(t *testing.T) {
	th := theme.Spectrum()
	line := diff.Line{Kind: '+', NewNo: 38, Text: "\u0600var abc" + strings.Repeat("x", 45)}
	opts := diffrender.Options{Theme: th, Width: 60, WithNo: true, Lang: "go"}
	row := diffrender.Render([]diff.Line{line}, opts)[0]
	if width := ansi.StringWidth(row); width > opts.Width {
		t.Fatalf("styled row occupies %d columns, budget is %d: %q", width, opts.Width, row)
	}
	add := lipgloss.NewStyle().Foreground(lipgloss.Color(th.DiffAdd))
	_, tail, _ := strings.Cut(ansi.Strip(row), "var")
	if !strings.HasPrefix(tail, " abc") || !strings.HasSuffix(tail, "…") ||
		!strings.Contains(row, th.HighlightSyntax("var", "go")+add.Render(tail)) {
		t.Fatalf("truncation lost the expected diff or syntax foreground: %q", row)
	}
}

// #98:裁剪只改变可见范围,不改变标识符和省略号的词法归属。
func TestRenderTruncatesAfterTokenizing(t *testing.T) {
	th := theme.Spectrum()
	for _, legacy := range []bool{false, true} {
		opts := diffrender.Options{Theme: th, Width: 8, Lang: "go", LegacyToolDetail: legacy}
		id := diffrender.Render([]diff.Line{{Kind: '+', Text: "returnValue"}}, opts)[0]
		if strings.Contains(id, th.HighlightSyntax("return", "go")) || ansi.Strip(id) != "+return…" {
			t.Errorf("legacy %t: truncated identifier changed category: %q", legacy, id)
		}
		opts.Width = 6
		row := diffrender.Render([]diff.Line{{Kind: '+', Text: "return tail"}}, opts)[0]
		keyword := lipgloss.NewStyle().Foreground(lipgloss.Color(th.SyntaxKeyword)).Render("retu…")
		if !strings.Contains(row, keyword) || ansi.StringWidth(row) > opts.Width {
			t.Errorf("legacy %t: keyword truncation lost foreground: %q", legacy, row)
		}
	}
}

func TestRenderKeepsFittingCombiningText(t *testing.T) {
	text := strings.Repeat("a\u0301", 96) + "x"
	opts := diffrender.Options{Theme: theme.Spectrum(), Width: 112}
	row := diffrender.Render([]diff.Line{{Kind: '+', Text: text}}, opts)[0]
	if ansi.Strip(row) != "+"+text {
		t.Errorf("fitting graphemes were truncated: %q", row)
	}
}

func TestRenderMixedUnicodeTerminalWidth(t *testing.T) {
	source := strings.Repeat("1️⃣\t中👩‍💻\u0600var ", 32)
	clean := strings.Repeat("1️⃣    中👩‍💻var ", 32)
	for _, width := range []int{40, 52, 60, 80} {
		opts := diffrender.Options{Theme: theme.Spectrum(), Lang: "go", Width: width - 1}
		row := diffrender.Render([]diff.Line{{Kind: '+', Text: source}}, opts)[0]
		body := strings.TrimSuffix(strings.TrimPrefix(ansi.Strip(row), "+"), "…")
		if !strings.HasPrefix(ansi.Strip(row), "+") || !strings.HasSuffix(ansi.Strip(row), "…") ||
			!strings.HasPrefix(clean, body) ||
			max(ansi.StringWidth(row), ansi.StringWidthWc(row)) >= width {
			t.Fatalf("width %d: unsafe preview %q", width, row)
		}
		rest := clean[len(body):]
		if strings.HasPrefix(rest, "\ufe0f") || strings.HasPrefix(rest, "\u20e3") ||
			strings.HasPrefix(rest, "\u200d") || strings.HasPrefix(rest, "💻") {
			t.Fatalf("width %d: truncated inside a grapheme: %q", width, row)
		}
	}
}

func TestCompactPreviewWindow(t *testing.T) {
	lines := []diff.Line{
		{Kind: '~', Text: "…"},
		{Kind: '@', Text: "@@ -99,4 +99,4 @@"},
		{Kind: ' ', OldNo: 99, NewNo: 99, Text: "context"},
		{Kind: '+', NewNo: 100, Text: "中👩‍💻" + strings.Repeat("x", 2<<20)},
		{Kind: '-', OldNo: 100, Text: "old"},
		{Kind: ' ', OldNo: 101, NewNo: 101, Text: "context"},
		{Kind: ' ', OldNo: 102, NewNo: 102, Text: "context"},
		{Kind: ' ', OldNo: 103, NewNo: 103, Text: "context"},
		{Kind: '~', Text: "…"},
		{Kind: '+', NewNo: 1000, Text: "distant"},
	}
	for _, width := range []int{60, 59} {
		opts := diffrender.Options{Theme: theme.Spectrum(), Width: width}
		rows := diffrender.Compact(lines, opts, 4)
		if len(rows) != 4 || rows[3] != "…" {
			t.Fatalf("want three preview rows and one omission: %q", rows)
		}
		for _, row := range rows {
			if ansi.StringWidth(row) > width || strings.Contains(row, "\x1b[48;") {
				t.Errorf("width/style contract broken: %q", row)
			}
		}
		prefix := "+中👩‍💻"
		if width == 60 {
			prefix = "      100 │ " + prefix
		}
		if !strings.HasPrefix(ansi.Strip(rows[1]), prefix) || !strings.HasSuffix(ansi.Strip(rows[1]), "…") ||
			!strings.HasSuffix(ansi.Strip(rows[2]), "-old") {
			t.Errorf("width %d: incomplete compact diff %q", width, rows)
		}
	}
	plainTheme := theme.Plain()
	plainTheme.DiffDel = theme.Spectrum().DiffDel // #98:同名主题覆盖也应保持 plain 输出。
	plain := diffrender.Compact(lines[4:5], diffrender.Options{Theme: plainTheme, Width: 60}, 6)
	if !slices.Equal(plain, []string{"-old"}) {
		t.Errorf("short plain preview: %q", plain)
	}
}

func BenchmarkRenderLongLine(b *testing.B) {
	lines := []diff.Line{{Kind: '+', Text: strings.Repeat("x", 2<<20)}}
	opts := diffrender.Options{Theme: theme.Spectrum(), Width: 80}
	b.ResetTimer()
	for range b.N {
		diffrender.Render(lines, opts)
	}
}

// #97:工具卡保留 #56 的嵌套 SGR 字节,供回看与历史淘汰复用。
func TestRenderLegacyToolDetail(t *testing.T) {
	th := theme.Spectrum()
	add := lipgloss.NewStyle().Foreground(lipgloss.Color(th.DiffAdd))
	for _, tc := range []struct {
		lang, text string
	}{
		{"go", "var x = 1"},
		{"py", "def greet(): # comment"},
		{"ts", "let message = \"hello\""},
		{"md", "use \x60code\x60 in text"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			opts := diffrender.Options{Theme: th, Lang: tc.lang, LegacyToolDetail: true}
			lines := []diff.Line{{Kind: '+', Text: tc.text}}
			legacy := diffrender.Render(lines, opts)[0]
			want := add.Render("+" + th.HighlightSyntax(tc.text, tc.lang))
			if legacy != want {
				t.Errorf("legacy row = %q, want baseline bytes %q", legacy, want)
			}
		})
	}
}

package tailbox

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

func TestRenderUnicodeSeparators(t *testing.T) {
	th, _ := theme.Builtin("spectrum")
	for _, sep := range []rune{'\u2028', '\u2029'} {
		for _, width := range []int{10, 40, 52, 60, 80} {
			for _, heavy := range []bool{false, true} {
				t.Run(fmt.Sprintf("%U/%d/heavy=%t", sep, width, heavy), func(t *testing.T) {
					prefix := strings.Repeat("x", width-7)
					input, want := prefix+string(sep)+"x", prefix+"…"
					if heavy {
						input = strings.Repeat("x"+string(sep), width)
						want = strings.Repeat("x ", width)[:width-7] + "…"
					}
					var buf Buffer
					for _, c := range []byte(input) {
						buf.Write(Stdout, []byte{c})
					}
					rows := Render(buf.Snapshot(1), Options{Theme: th, Width: width, MaxLines: 1})
					if len(rows) != 1 || tui.Strip(rows[0]) != "  └─ "+want || tui.TerminalWidth(rows[0]) != width-1 {
						t.Fatalf("got %q, want %q at width %d", rows, "  └─ "+want, width-1)
					}
				})
			}
		}
	}
}

func TestRender(t *testing.T) {
	plain, _ := theme.Builtin("plain")
	plain.Colors.Dim = "#123456"
	plain.Colors.Err = "#987654"
	spectrum, _ := theme.Builtin("spectrum")
	lines := []Line{{Text: "zero"}, {Text: "中é👩‍💻1️⃣"}, {Text: "last"}}
	for _, tc := range []struct {
		name  string
		input []Line
		opts  Options
		want  []string
	}{
		{"running", lines, Options{Theme: spectrum, Width: 80, MaxLines: 2}, []string{"  └─ 中é👩‍💻1️⃣", "  │  last"}},
		{"collapsed", lines, Options{Theme: spectrum, Width: 80, MaxLines: 2, Collapsed: true}, nil},
		{"error", lines, Options{Theme: spectrum, Width: 80, MaxLines: 6, IsError: true}, []string{"  └─ zero", "  │  中é👩‍💻1️⃣", "  │  last"}},
		{"plain", lines, Options{Theme: plain, Width: 80, MaxLines: 1, IsError: true}, []string{"  └─ last"}},
		{"narrow", lines, Options{Theme: spectrum, Width: 3, MaxLines: 2}, []string{"…", "…"}},
		{"no columns", lines, Options{Theme: spectrum, Width: 1, MaxLines: 2}, []string{"", ""}},
		{"no output", nil, Options{Theme: spectrum, Width: 80, MaxLines: 2}, nil},
		{"disabled", lines, Options{Theme: spectrum, Width: 80}, nil},
		{"emoji cluster", []Line{{Text: "yo👩‍💻end"}}, Options{Theme: plain, Width: 11, MaxLines: 1}, []string{"  └─ yo…"}},
		{"combining cluster", []Line{{Text: "éééend"}}, Options{Theme: plain, Width: 10, MaxLines: 1}, []string{"  └─ ééé…"}},
		{"bounded prefix", []Line{{Text: "abcd👩‍", Truncated: true}}, Options{Theme: plain, Width: 80, MaxLines: 1}, []string{"  └─ abcd…"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Render(tc.input, tc.opts)
			var visible []string
			for _, row := range got {
				visible = append(visible, tui.Strip(row))
				if tui.TerminalWidth(row) > tc.opts.Width-1 {
					t.Errorf("width guard failed for %q", row)
				}
				if tc.opts.Theme.Name == "plain" && strings.Contains(row, "\x1b") {
					t.Errorf("plain contains ANSI: %q", row)
				}
			}
			if !slices.Equal(visible, tc.want) {
				t.Fatalf("got %q, want %q", visible, tc.want)
			}
		})
	}
}

func TestRenderInterleavedThemes(t *testing.T) {
	spectrum, _ := theme.Builtin("spectrum")
	phosphor, _ := theme.Builtin("phosphor")
	lines := []Line{{Text: "中文1️⃣👩‍💻"}}
	a := Options{Theme: spectrum, Width: 52, MaxLines: 1}
	b := Options{Theme: phosphor, Width: 52, MaxLines: 1, IsError: true}
	rowA, rowB := Render(lines, a)[0], Render(lines, b)[0]
	if rowA == rowB || !strings.Contains(rowA, "\x1b[38;") || !strings.Contains(rowB, "\x1b[38;") {
		t.Fatalf("expected distinct theme foregrounds: %q, %q", rowA, rowB)
	}
	if rowA != Render(lines, a)[0] || rowB != Render(lines, b)[0] ||
		strings.Contains(rowA, "\x1b[48;") || strings.Contains(rowB, "\x1b[48;") {
		t.Fatalf("theme leaked or used a background: %q, %q", rowA, rowB)
	}
}

package tailbox

import (
	"fmt"
	"slices"
	"testing"
)

func TestDiagnosticBudgetUsesVisibleStderr(t *testing.T) {
	for _, last := range []string{" \t\u00a0\n", "\x1b[31m \t\x1b[m", "\u200d\ufe0f", "new diagnosis"} {
		b := NewDetailBuffer()
		for i := range 6 {
			b.Write(Stderr, []byte(fmt.Sprintf("diag%d\n", i)))
		}
		padding := "\x1b[31m \t\u00a0\u2028\x1b[m"
		for range 6 {
			b.Write(Stderr, []byte(padding+"\n"))
		}
		if got := b.Snapshot(1); len(got) != 1 || got[0].Text != "     \u00a0 " {
			t.Fatalf("running whitespace layout changed: %+v", got)
		}
		b.Write(Stderr, []byte(last))
		for i := range 50 {
			b.Write(Stdout, []byte(fmt.Sprintf("out%d\n", i)))
		}
		b.End(Stderr)
		want := []Line{{Text: "diag0"}, {Text: "diag1"}, {Text: "diag2"}, {Text: "diag3"}, {Text: "diag4"}, {Text: "diag5"}}
		if last == "new diagnosis" {
			want = append(want[1:], Line{Text: last})
		}
		if got := b.FailureSnapshot(6); !slices.Equal(got, want) {
			t.Errorf("last=%q: got %+v, want %+v", last, got, want)
		}
		detail := b.FailureSnapshot(30)
		if len(detail) != 30 || !slices.Equal(detail[:6], want) || detail[29].Text != "out49" {
			t.Errorf("last=%q detail %+v", last, detail)
		}
	}
}

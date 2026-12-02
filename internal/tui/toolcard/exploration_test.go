package toolcard

import (
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

func TestExplorationShowsSignificantPatternCharacters(t *testing.T) {
	cfg := Config{Theme: theme.Spectrum()}
	for _, tc := range []struct{ pattern, shown string }{
		{"Draft:", "Draft:"},
		{"a b", "a b"},
		{" ", `" "`},
		{"  ", `"  "`},
		{" lead", `" lead"`},
		{"trail ", `"trail "`},
		{"a\tb", `"a\tb"`},
		{"a\nb", `"a\nb"`},
		{"a\u00a0b", `"a\u00a0b"`},
		{"a\x1b[31mb", `"a\x1b[31mb"`},
		{`" "`, `"\" \""`},
	} {
		t.Run(tc.shown, func(t *testing.T) {
			st := State{Name: "grep", Input: map[string]any{"pattern": tc.pattern, "path": "docs/guide.md", "mode": "count"}}
			want := "grep(" + tc.shown + ", path=docs/guide.md, mode=count)"
			for _, got := range []string{ExplorationRunning(cfg, st), ExplorationFailure(cfg, st), ExplorationTitle(cfg, st)} {
				if !strings.Contains(tui.Strip(got), want) {
					t.Errorf("want %q in %q", want, tui.Strip(got))
				}
			}
		})
	}
}

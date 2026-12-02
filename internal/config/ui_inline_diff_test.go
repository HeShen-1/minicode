package config

import (
	"strings"
	"testing"
)

func TestInlineDiffLinesConfig(t *testing.T) {
	for _, tc := range []struct {
		name, option, invalid string
		want                  int
	}{
		{"default", "", "", 6},
		{"off", "inline_diff_lines = 0", "", 0},
		{"min", "inline_diff_lines = 4", "", 4},
		{"max", "inline_diff_lines = 8", "", 8},
		{"negative", "inline_diff_lines = -1", "ui.inline_diff_lines", 0},
		{"too few", "inline_diff_lines = 3", "ui.inline_diff_lines", 0},
		{"too many", "inline_diff_lines = 9", "ui.inline_diff_lines", 0},
		{"fractional", "inline_diff_lines = 6.5", "ui.inline_diff_lines", 0},
		{"quoted", "inline_diff_lines = \"6\"", "ui.inline_diff_lines", 0},
		{"boolean", "inline_diff_lines = true", "ui.inline_diff_lines", 0},
		{"unknown", "inline_diff_line = 6", "ui.inline_diff_line", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeToml(t, "[ui]\n"+tc.option+"\n")
			ui, err := LoadUI()
			if tc.invalid != "" {
				if err == nil || !strings.Contains(err.Error(), tc.invalid) {
					t.Fatalf("want named error %q, got %v", tc.invalid, err)
				}
				if tc.name == "unknown" && !strings.Contains(err.Error(), "|inline_diff_lines|") {
					t.Fatalf("unknown-key hint must list inline_diff_lines: %v", err)
				}
			} else if err != nil || ui.InlineDiffLines != tc.want {
				t.Fatalf("inline_diff_lines = %d, want %d, err=%v", ui.InlineDiffLines, tc.want, err)
			}
		})
	}
}

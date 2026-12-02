package config

import (
	"strings"
	"testing"
)

func TestCommandTailLinesConfig(t *testing.T) {
	for _, tc := range []struct {
		name, option, invalid string
		want                  int
	}{
		{"default", "", "", 4},
		{"off", "command_tail_lines = 0", "", 0},
		{"min", "command_tail_lines = 3", "", 3},
		{"max", "command_tail_lines = 5", "", 5},
		{"negative", "command_tail_lines = -1", "ui.command_tail_lines", 0},
		{"too few", "command_tail_lines = 2", "ui.command_tail_lines", 0},
		{"too many", "command_tail_lines = 6", "ui.command_tail_lines", 0},
		{"fractional", "command_tail_lines = 6.5", "ui.command_tail_lines", 0},
		{"quoted", "command_tail_lines = \"6\"", "ui.command_tail_lines", 0},
		{"boolean", "command_tail_lines = true", "ui.command_tail_lines", 0},
		{"unknown", "command_tail_line = 6", "ui.command_tail_line", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeToml(t, "[ui]\n"+tc.option+"\n")
			ui, err := LoadUI()
			if tc.invalid != "" {
				if err == nil || !strings.Contains(err.Error(), tc.invalid) {
					t.Fatalf("want named error %q, got %v", tc.invalid, err)
				}
				if tc.name == "unknown" && !strings.Contains(err.Error(), "|command_tail_lines|") {
					t.Fatalf("unknown-key hint must list command_tail_lines: %v", err)
				}
			} else if err != nil || ui.CommandTailLines != tc.want {
				t.Fatalf("command_tail_lines = %d, want %d, err=%v", ui.CommandTailLines, tc.want, err)
			}
		})
	}
}

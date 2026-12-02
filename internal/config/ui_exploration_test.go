package config

import (
	"strings"
	"testing"
)

func TestGroupExplorationConfig(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		want       bool
		bad        bool
	}{
		{"", "", true, false},
		{"group_exploration", "true", true, false},
		{"group_exploration", "false", false, false},
		{"group_exploration", "1", false, true},
		{"group_exploration", "\"true\"", false, true},
		{"group_explorations", "true", false, true},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			text := "[ui]\ncommand_tail_lines=3\ninline_diff_lines=8\ntask_progress=false\nhyperlinks=false\n"
			if tc.key != "" {
				text += tc.key + "=" + tc.value + "\n"
			}
			writeToml(t, text)
			ui, err := LoadUI()
			if tc.bad {
				if err == nil || !strings.Contains(err.Error(), "ui."+tc.key) {
					t.Fatalf("want named error for %s, got %v", tc.key, err)
				}
				return
			}
			if err != nil || ui.GroupExploration != tc.want ||
				ui.CommandTailLines != 3 || ui.InlineDiffLines != 8 || ui.TaskProgress || ui.Hyperlinks {
				t.Fatalf("unexpected UI config: %+v, %v", ui, err)
			}
		})
	}
}

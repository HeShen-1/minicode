package welcome

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

func TestRenderSunMoonIcon(t *testing.T) {
	plainRows := [4]string{" ▄█▛▀▘  ", "▐█  ▟█▙ ", "▐█  ▜█▛ ", " ▀█▙▄▖  "}
	for _, th := range []theme.Theme{
		theme.Plain(),
		theme.Eclipse(),
		theme.Eclipse().Overlay(theme.Theme{Name: "custom", Colors: theme.Colors{Fg: "#123456", Accent: "#ABCDEF"}}),
	} {
		t.Run(th.Name, func(t *testing.T) {
			cfg := Config{Theme: th, ShowKeyHints: true, HelpKey: "?"}
			lines := Render(50, cfg, Facts{})
			invariants(t, 50, cfg, lines)
			for i, prefix := range plainRows {
				if !strings.HasPrefix(ansi.Strip(lines[i]), prefix+"  ") {
					t.Errorf("第 %d 行图标和间距 = %q", i, lines[i])
				}
			}
			if !strings.HasPrefix(ansi.Strip(lines[4]), "  ? 键位面板") {
				t.Errorf("提示行应从左对齐: %q", lines[4])
			}
			narrow := Render(49, cfg, Facts{})
			invariants(t, 49, cfg, narrow)
			if !strings.HasPrefix(ansi.Strip(narrow[0]), "╭") {
				t.Errorf("49 列时应隐藏图标: %q", narrow[0])
			}
			if th.Name == "plain" {
				for _, row := range lines {
					if row != ansi.Strip(row) {
						t.Errorf("plain 应无 SGR: %q", row)
					}
				}
				return
			}
			fg, accent := sgr(th.Colors.Fg), sgr(th.Colors.Accent)
			wantPrefixes := [4]string{
				" " + fg + "▄█▛▀▘\x1b[m    ",
				fg + "▐█\x1b[m  " + accent + "▟█▙\x1b[m   ",
				fg + "▐█\x1b[m  " + accent + "▜█▛\x1b[m   ",
				" " + fg + "▀█▙▄▖\x1b[m    ",
			}
			for i, prefix := range wantPrefixes {
				if !strings.HasPrefix(lines[i], prefix) {
					t.Errorf("第 %d 行图标着色 = %q, want prefix %q", i, lines[i], prefix)
				}
			}
		})
	}
}

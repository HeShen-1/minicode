package keybind

import "testing"

func TestParseSpec(t *testing.T) {
	for _, s := range []string{"ctrl+j", " CTRL+J ", "alt+b", "shift+tab", "enter", "f12", "?"} {
		if _, err := Parse(s); err != nil {
			t.Fatalf("Parse(%q) 应合法: %v", s, err)
		}
	}
	for _, s := range []string{"", "ctrl+", "meta+x", "ctrl+ctrl+a", "ctrl+世界"} {
		if _, err := Parse(s); err == nil {
			t.Fatalf("Parse(%q) 应点名报错", s)
		}
	}
	if got, _ := Parse(" CTRL+J "); got != "ctrl+j" {
		t.Fatalf("应规范化为小写: %q", got)
	}
	if got := Display("ctrl+j"); got != "Ctrl-J" {
		t.Fatalf("显示形式: %q", got)
	}
}

func TestActionsCoverage(t *testing.T) {
	if len(Actions) < 10 || len(LegalActions()) != len(Actions) {
		t.Fatal("动作表与穷举清单不一致")
	}
	seen := map[string]bool{}
	for _, a := range Actions {
		if seen[a.Name] {
			t.Fatalf("重复动作名 %q", a.Name)
		}
		seen[a.Name] = true
		if _, err := Parse(a.Spec); err != nil {
			t.Fatalf("默认键位 %q 非法: %v", a.Spec, err)
		}
	}
}

package main

import (
	"testing"
)

func TestParserConfiguredKeyOverride(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	p.SetKeyActions(map[string]keyBehavior{
		"ctrl+y": func(p *inputParser) *inputEvent { return &inputEvent{Kind: evUndo} },
	})
	evs := p.feed([]byte{0x19}) // Ctrl-Y
	if len(evs) != 1 || evs[0].Kind != evUndo {
		t.Fatalf("配置键应分发到 evUndo: %+v", evs)
	}
	// 未配置的键仍走原路径(Ctrl-G → editor)。
	evs = p.feed([]byte{0x07})
	if len(evs) != 1 || evs[0].Kind != evEditor {
		t.Fatalf("未配置键应保持默认: %+v", evs)
	}
}

func TestDisplayKeyLabelUsesConfig(t *testing.T) {
	t.Setenv("MINI_AGENT_DIR", t.TempDir())
	if got := displayKeyLabel("Ctrl-J / Shift+Enter"); got != "Ctrl-J / Shift+Enter" {
		t.Fatalf("无配置应原样: %q", got)
	}
}

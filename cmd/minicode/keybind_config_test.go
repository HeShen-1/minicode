package main

import (
	"os"
	"path/filepath"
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

// 评审修复回归:面板/键位行消费启动期缓存,不再每帧读盘解析 toml。
func TestDisplayKeyLabelUsesCachedSwaps(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, ".minicode.toml"), []byte("[keys]\nundo = \"ctrl+y\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadKeyActions(); err != nil {
		t.Fatal(err)
	}
	if got := displayKeyLabel("Ctrl-/ 撤销"); got != "Ctrl-Y 撤销" {
		t.Fatalf("改动的键位应显示新键: %q", got)
	}
	if got := displayKeyLabel("Ctrl-J"); got != "Ctrl-J" {
		t.Fatalf("未改动的键位应原样: %q", got)
	}
}

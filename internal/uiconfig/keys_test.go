package uiconfig

import (
	"strings"
	"testing"
)

func TestLoadKeysDefaultsAndOverrides(t *testing.T) {
	writeConfig(t, "")
	keys, err := LoadKeys()
	if err != nil || keys["newline"] != "ctrl+j" || keys["help"] != "?" {
		t.Fatalf("默认键位: %+v err=%v", keys, err)
	}

	writeConfig(t, "[keys]\nnewline = \"ctrl+y\"\n")
	keys, err = LoadKeys()
	if err != nil || keys["newline"] != "ctrl+y" {
		t.Fatalf("覆盖未生效: %+v err=%v", keys, err)
	}
}

func TestLoadKeysRejectsBadConfig(t *testing.T) {
	for _, tc := range []struct {
		name, toml, want string
	}{
		{"unknown-action", "[keys]\nbogus = \"ctrl+a\"\n", "未知 action"},
		{"bad-spec", "[keys]\nnewline = \"meta+x\"\n", "修饰键"},
		{"fixed-key", "[keys]\nnewline = \"esc\"\n", "固定键"},
		{"collision", "[keys]\nnewline = \"ctrl+l\"\n", "同时绑定"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeConfig(t, tc.toml)
			if _, err := LoadKeys(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q error, got %v", tc.want, err)
			}
		})
	}
}

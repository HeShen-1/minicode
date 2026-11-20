package config

import "testing"

func TestEscEscUndoConfig(t *testing.T) {
	writeToml(t, "")
	spec, err := LoadUI()
	if err != nil || !spec.EscEscUndo {
		t.Fatalf("默认应开启双 Esc 撤销: %+v err=%v", spec, err)
	}

	writeToml(t, "[ui]\nesc_esc_undo = false\n")
	spec, err = LoadUI()
	if err != nil || spec.EscEscUndo {
		t.Fatalf("关闭应生效: %+v err=%v", spec, err)
	}
}

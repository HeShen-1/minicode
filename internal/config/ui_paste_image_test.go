package config

import "testing"

// [ui].paste_image 三档 + 非法值点名报错(配置即产品:绝不静默吞)。
func TestPasteImageConfig(t *testing.T) {
	writeToml(t, "")
	spec, err := LoadUI()
	if err != nil || spec.PasteImage != PasteImageAuto {
		t.Fatalf("缺省应为 auto: got %q err=%v", spec.PasteImage, err)
	}
	writeToml(t, "[ui]\npaste_image = \"Off\"\n") // 大小写不敏感
	spec, err = LoadUI()
	if err != nil || spec.PasteImage != PasteImageOff {
		t.Fatalf("off 应生效: got %q err=%v", spec.PasteImage, err)
	}
	writeToml(t, "[ui]\npaste_image = \"key\"\n")
	spec, err = LoadUI()
	if err != nil || spec.PasteImage != PasteImageKey {
		t.Fatalf("key 应生效: got %q err=%v", spec.PasteImage, err)
	}
	writeToml(t, "[ui]\npaste_image = \"sometimes\"\n")
	if _, err = LoadUI(); err == nil {
		t.Fatal("非法档位应报错")
	}
}

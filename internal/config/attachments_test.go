package config

import (
	"strings"
	"testing"
)

// #64:[attachments] 段。缺省全开(pi 经验值 2000px/4.5MB/JPEG80);非法值点名报错。
func TestLoadAttachmentsDefaults(t *testing.T) {
	writeToml(t, "")
	spec, err := LoadAttachments()
	if err != nil {
		t.Fatalf("缺省不该报错: %v", err)
	}
	want := AttachmentsSpec{Enabled: true, MaxBytes: DefaultAttachMaxBytes, MaxEdge: DefaultAttachMaxEdge,
		JPEGQuality: DefaultAttachJPEGQuality, AutoResize: true, SVGToPNG: true, Formats: ""}
	if spec != want {
		t.Fatalf("缺省形状不对:\n got %+v\nwant %+v", spec, want)
	}
	if DefaultAttachMaxEdge != 2000 || DefaultAttachMaxBytes != 4_500_000 || DefaultAttachJPEGQuality != 80 {
		t.Fatalf("默认值漂移: %d %d %d", DefaultAttachMaxEdge, DefaultAttachMaxBytes, DefaultAttachJPEGQuality)
	}
}

func TestLoadAttachmentsExplicit(t *testing.T) {
	writeToml(t, `[attachments]
enabled = true
max_bytes = 1000
max_edge = 512
jpeg_quality = 60
auto_resize = false
svg_to_png = false
formats = ".PNG, jpg ,jpeg,PNG"
`)
	spec, err := LoadAttachments()
	if err != nil {
		t.Fatalf("合法配置不该报错: %v", err)
	}
	if !spec.Enabled || spec.MaxBytes != 1000 || spec.MaxEdge != 512 || spec.JPEGQuality != 60 || spec.AutoResize || spec.SVGToPNG {
		t.Fatalf("显式值未生效: %+v", spec)
	}
	if spec.Formats != "png,jpg,jpeg" { // 去点、小写、去重、保序
		t.Fatalf("formats 归一化不对: %q", spec.Formats)
	}
	writeToml(t, "[attachments]\nenabled = false\n")
	spec, _ = LoadAttachments()
	if spec.Enabled {
		t.Fatalf("enabled=false 必须生效(指针字段区分缺省与显式 false)")
	}
}

func TestLoadAttachmentsErrors(t *testing.T) {
	cases := []struct {
		toml, key string
	}{
		{"[attachments]\nmax_bytes = -1\n", "attachments.max_bytes"},
		{"[attachments]\nmax_edge = -5\n", "attachments.max_edge"},
		{"[attachments]\njpeg_quality = 101\n", "attachments.jpeg_quality"},
		{"[attachments]\nformats = \"png, bmp\"\n", "bmp"},
	}
	for _, c := range cases {
		writeToml(t, c.toml)
		_, err := LoadAttachments()
		if err == nil || !strings.Contains(err.Error(), c.key) {
			t.Errorf("%q: 应点名报错含 %q, got %v", c.toml, c.key, err)
		}
	}
}

// 未知字段报错文案必须列出 [attachments] 合法键(配置即产品:用户能从报错里学会怎么配)。
func TestUnknownFieldListsAttachmentsKeys(t *testing.T) {
	writeToml(t, "[attachments]\nfoo = 1\n")
	_, err := LoadAttachments()
	if err == nil || !strings.Contains(err.Error(), "未知配置字段") || !strings.Contains(err.Error(), "attachments.enabled|max_bytes") {
		t.Fatalf("未知字段应报错且文案含 attachments 键清单, got %v", err)
	}
}

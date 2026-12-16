// attachments.go — [attachments] 段(#64):图片附件进模型前的处理参数。
// 独立文件不进 ui.go / config.go:两个都已过线,主题新文件是既定拆法。
// 配置即产品:开关、缩放、格式、SVG 转换全部可配,非法值点名报错。
package config

import (
	"fmt"
	"strings"
)

// attachmentsSpec 是 [attachments] 段的 toml 形状。指针字段区分「缺省」与「显式 false」;
// int 字段 0 = 缺省(与 ui.at_attach_max_bytes 同款约定)。
type attachmentsSpec struct {
	Enabled     *bool  `toml:"enabled"`      // nil/true=开;false=@ 引用与 read_file 遇图只给占位文案
	MaxBytes    int    `toml:"max_bytes"`    // 单图进模型前字节上限;0=默认 4500000(4.5MB)
	MaxEdge     int    `toml:"max_edge"`     // 长边像素上限;0=默认 2000
	JPEGQuality int    `toml:"jpeg_quality"` // 转码 JPEG 质量 1-100;0=默认 80
	AutoResize  *bool  `toml:"auto_resize"`  // nil/true=超限自动缩放;false=超限直接占位
	SVGToPNG    *bool  `toml:"svg_to_png"`   // nil/true=SVG 经外部工具转 PNG;false=占位
	Formats     string `toml:"formats"`      // 允许的扩展名,逗号分隔;空=全部已知(png,jpg,jpeg,gif,webp,svg)
}

// AttachmentsSpec 是 LoadAttachments 的导出形态(缺省已填,可直接喂 internal/attach)。
type AttachmentsSpec struct {
	Enabled     bool
	MaxBytes    int
	MaxEdge     int
	JPEGQuality int
	AutoResize  bool
	SVGToPNG    bool
	Formats     string
}

// 缺省值照抄 pi 的经验(#64 调研):2000px / 4.5MB / JPEG80。
const (
	DefaultAttachMaxBytes    = 4_500_000
	DefaultAttachMaxEdge     = 2000
	DefaultAttachJPEGQuality = 80
)

// KnownImageFormats 是 [attachments].formats 认得的扩展名清单(报错时点名用)。
var KnownImageFormats = []string{"png", "jpg", "jpeg", "gif", "webp", "svg"}

// LoadAttachments 解析 [attachments] 段。无文件/无段 → 全默认(开、自动缩放)。
// 负数、越界质量、未知扩展名一律显式报错,不静默回落。
func LoadAttachments() (AttachmentsSpec, error) {
	fc, err := loadFile()
	if err != nil {
		return AttachmentsSpec{}, err
	}
	return fc.Attachments.resolve()
}

func (a attachmentsSpec) resolve() (AttachmentsSpec, error) {
	if a.MaxBytes < 0 {
		return AttachmentsSpec{}, fmt.Errorf("attachments.max_bytes 不能为负( got %d)", a.MaxBytes)
	}
	if a.MaxEdge < 0 {
		return AttachmentsSpec{}, fmt.Errorf("attachments.max_edge 不能为负( got %d)", a.MaxEdge)
	}
	if a.JPEGQuality < 0 || a.JPEGQuality > 100 {
		return AttachmentsSpec{}, fmt.Errorf("attachments.jpeg_quality 必须在 1-100( got %d)", a.JPEGQuality)
	}
	enabled := true
	if a.Enabled != nil {
		enabled = *a.Enabled
	}
	autoResize := true
	if a.AutoResize != nil {
		autoResize = *a.AutoResize
	}
	svg := true
	if a.SVGToPNG != nil {
		svg = *a.SVGToPNG
	}
	formats, err := normalizeFormats(a.Formats)
	if err != nil {
		return AttachmentsSpec{}, err
	}
	return AttachmentsSpec{
		Enabled:     enabled,
		MaxBytes:    orDefault(a.MaxBytes, DefaultAttachMaxBytes),
		MaxEdge:     orDefault(a.MaxEdge, DefaultAttachMaxEdge),
		JPEGQuality: orDefault(a.JPEGQuality, DefaultAttachJPEGQuality),
		AutoResize:  autoResize,
		SVGToPNG:    svg,
		Formats:     formats,
	}, nil
}

func orDefault(v, d int) int {
	if v == 0 {
		return d
	}
	return v
}

// normalizeFormats 去空白、去点、小写、逗号归一;未知扩展名点名报错。空串保留为空(= 全部)。
func normalizeFormats(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	seen := map[string]bool{}
	var out []string
	for _, f := range strings.Split(s, ",") {
		f = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(f), ".")))
		if f == "" {
			continue
		}
		known := false
		for _, k := range KnownImageFormats {
			if k == f {
				known = true
			}
		}
		if !known {
			return "", fmt.Errorf("attachments.formats 含未知图片格式 %q(支持 %s)", f, strings.Join(KnownImageFormats, ", "))
		}
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return strings.Join(out, ","), nil
}

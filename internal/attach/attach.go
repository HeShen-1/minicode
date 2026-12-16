// Package attach 把图片文件变成模型可收的 llm.ImageData(#64)。
// 职责:探测 MIME(看魔数不看扩展名)→ 按配置缩放/转码 → 产出 ImageData 或占位。
// 与协议无关:anthropic / openai-compat 怎么摆图是适配器的事,这里只管把
// 字节整成两家都能吃的形状(JPEG/PNG/GIF,长边 ≤ max_edge)。
//
// 默认值照抄 pi 的经验(#64 调研:自动缩放 2000px/4.5MB/JPEG80,失败插占位):
// 大图白烧 token,且各家中转对单图大小都有硬上限,先缩再说。
package attach

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	_ "image/gif" // 解码器注册(jpeg/png 由上面显式 import 注册)

	"github.com/HeShen-1/minicode/internal/llm"
)

// Config 是进 IR 前的处理参数,由 internal/config 的 [attachments] 段填好。
type Config struct {
	Enabled     bool
	MaxBytes    int    // 单图进模型前的字节上限;超过缩放仍超 → 占位
	MaxEdge     int    // 长边像素上限;超过等比缩放
	JPEGQuality int    // 缩放/转码后的 JPEG 质量(1-100);PNG 保持 PNG(截图文字更清晰)
	AutoResize  bool   // false = 不缩放,只做格式转码
	SVGToPNG    bool   // SVG 经外部工具转 PNG(两家协议都不收 SVG)
	Formats     string // 允许的扩展名集合,逗号分隔;空 = 全部已知格式
}

// Default* 是 [attachments] 段缺省值(配置层引用,不重复定义)。
const (
	DefaultMaxBytes    = 4_500_000 // 4.5MB:pi 经验值,低于各家中转单图上限
	DefaultMaxEdge     = 2000
	DefaultJPEGQuality = 80
)

// DefaultConfig 返回启用自动缩放与 SVG 转码的默认图片附件配置。
func DefaultConfig() Config {
	return Config{
		Enabled:     true,
		MaxBytes:    DefaultMaxBytes,
		MaxEdge:     DefaultMaxEdge,
		JPEGQuality: DefaultJPEGQuality,
		AutoResize:  true,
		SVGToPNG:    true,
	}
}

// KnownFormats 是本包认得的图片扩展名(小写,不带点)。webp 只做透传不缩放:
// 标准库无解码器,各模型对 webp 支持不一,交给协议层自己拒绝。
var KnownFormats = []string{"png", "jpg", "jpeg", "gif", "webp", "svg"}

// IsImagePath 按扩展名判断是否图片(read_file / @ 引用的入口判定)。
func IsImagePath(path string) bool {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	for _, f := range KnownFormats {
		if f == ext {
			return true
		}
	}
	return false
}

// Allowed 按配置的 formats 白名单判断;空 = 全部已知格式。
func (c Config) Allowed(path string) bool {
	if !IsImagePath(path) {
		return false
	}
	if strings.TrimSpace(c.Formats) == "" {
		return true
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	for _, f := range strings.Split(c.Formats, ",") {
		if strings.EqualFold(strings.TrimSpace(f), ext) {
			return true
		}
	}
	return false
}

// Result 是一张图的处理结果:Image 非 nil = 成功;否则 Placeholder 是给模型看的占位文案。
type Result struct {
	Image       *llm.ImageData
	Placeholder string
	Err         error // 占位原因(日志用,不进模型)
}

// Load 读 path 并整成 ImageData。name 是模型可见的文件名(相对路径)。
// 任何失败都不炸:返回带 Placeholder 的 Result,让模型知道「这里有张图但看不了」。
func Load(path, name string, cfg Config) Result {
	data, err := os.ReadFile(path)
	if err != nil {
		return failed(name, fmt.Errorf("读取失败: %w", err))
	}
	if !cfg.AutoResize && len(data) > cfg.MaxBytes {
		return failed(name, fmt.Errorf("文件 %d 字节超过上限 %d(auto_resize=false)", len(data), cfg.MaxBytes))
	}
	mime := Sniff(data, path)
	switch mime {
	case "image/svg+xml":
		if !cfg.SVGToPNG {
			return failed(name, fmt.Errorf("SVG 未启用转换(svg_to_png=false)"))
		}
		png, err := svgToPNG(data, cfg.MaxEdge)
		if err != nil {
			return failed(name, fmt.Errorf("SVG 转换失败: %w", err))
		}
		data, mime = png, "image/png"
	case "":
		return failed(name, fmt.Errorf("无法识别的图片格式"))
	case "image/webp":
		// 标准库无 webp 解码器:原样透传,模型/中转不收由它们报错(或占位)
		return Result{Image: &llm.ImageData{MIME: mime, Base64: base64.StdEncoding.EncodeToString(data), Name: name}}
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return failed(name, fmt.Errorf("图片解码失败: %w", err))
	}
	b := img.Bounds()
	width, height := b.Dx(), b.Dy()
	out, outMime := data, mime
	var final image.Image = img
	if cfg.AutoResize {
		res, resMime, resImg := fitImage(img, mime, cfg)
		final = resImg
		if res != nil {
			out, outMime = res, resMime
		}
	}
	width, height = final.Bounds().Dx(), final.Bounds().Dy()
	if len(out) > cfg.MaxBytes {
		// 缩放后仍超(或未缩放):再降一档质量试一次;非 JPEG 形态(PNG/GIF 原样)直接占位
		if outMime == "image/jpeg" {
			out, _, _ = encodeJPEG(final, cfg.JPEGQuality/2)
		}
		if len(out) > cfg.MaxBytes {
			return failed(name, fmt.Errorf("处理后 %d 字节仍超过上限 %d", len(out), cfg.MaxBytes))
		}
	}
	return Result{Image: &llm.ImageData{
		MIME: outMime, Base64: base64.StdEncoding.EncodeToString(out),
		Width: width, Height: height, Name: name,
	}}
}

func failed(name string, err error) Result {
	return Result{
		Placeholder: fmt.Sprintf("[image: %s 无法加载: %v]", name, err),
		Err:         err,
	}
}

// Sniff 看魔数判 MIME;判不出且扩展名是 svg 时按 svg 算(SVG 是文本,无稳定魔数)。
// 判不出返回空串。
func Sniff(data []byte, path string) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	}
	head := bytes.TrimSpace(data)
	if len(head) >= 5 && (bytes.HasPrefix(bytes.ToLower(head), []byte("<?xml")) || bytes.HasPrefix(bytes.ToLower(head), []byte("<svg"))) &&
		strings.Contains(strings.ToLower(string(head[:min(len(head), 1024)])), "<svg") {
		return "image/svg+xml"
	}
	if strings.EqualFold(filepath.Ext(path), ".svg") {
		return "image/svg+xml"
	}
	return ""
}

// fitImage 按 MaxEdge 等比缩放;PNG 保持 PNG(截图/图表文字不糊),其余转 JPEG。
// 不需要缩放也不需要转码时返回 nil 字节(调用方沿用原文件字节,不重编码少损一次)。
// 返回的 image 是最终尺寸的图(供超限重编码用)。
func fitImage(img image.Image, mime string, cfg Config) ([]byte, string, image.Image) {
	b := img.Bounds()
	needResize := cfg.MaxEdge > 0 && (b.Dx() > cfg.MaxEdge || b.Dy() > cfg.MaxEdge)
	if !needResize && (mime == "image/png" || mime == "image/jpeg" || mime == "image/gif") {
		return nil, mime, img
	}
	if needResize {
		img = resize(img, cfg.MaxEdge)
	}
	if mime == "image/png" {
		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		return buf.Bytes(), "image/png", img
	}
	q, _, _ := encodeJPEG(img, cfg.JPEGQuality)
	return q, "image/jpeg", img
}

// encodeJPEG 以质量 q 编码;q 不在 [1,100] 回落默认 80。
func encodeJPEG(img image.Image, q int) ([]byte, string, int) {
	if q < 1 || q > 100 {
		q = DefaultJPEGQuality
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, toOpaque(img), &jpeg.Options{Quality: q})
	return buf.Bytes(), "image/jpeg", q
}

// toOpaque 把带 alpha 的图铺到白底:JPEG 无 alpha 通道,透明区直接变黑会毁截图。
func toOpaque(img image.Image) image.Image {
	if _, ok := img.(*image.YCbCr); ok {
		return img
	}
	b := img.Bounds()
	out := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if a == 0xffff {
				out.SetRGBA(x, y, colorRGBA(r, g, bl, a))
				continue
			}
			// 白底合成:dst = src + (1 - a) * white
			out.SetRGBA(x, y, colorRGBA(r+(0xffff-a), g+(0xffff-a), bl+(0xffff-a), 0xffff))
		}
	}
	return out
}

func colorRGBA(r, g, b, a uint32) color.RGBA {
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
}

// resize 长边等比缩到 maxEdge(双线性插值;标准库无 resize,这里手写——
// 够用:目的是省 token,不是印刷级质量)。
func resize(img image.Image, maxEdge int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxEdge && h <= maxEdge {
		return img
	}
	scale := float64(maxEdge) / float64(max(w, h))
	nw, nh := int(float64(w)*scale), int(float64(h)*scale)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy := (float64(y)+0.5)/scale - 0.5
		y0 := int(sy)
		if y0 < 0 {
			y0 = 0
		}
		y1 := y0 + 1
		if y1 >= h {
			y1 = h - 1
		}
		fy := sy - float64(y0)
		for x := 0; x < nw; x++ {
			sx := (float64(x)+0.5)/scale - 0.5
			x0 := int(sx)
			if x0 < 0 {
				x0 = 0
			}
			x1 := x0 + 1
			if x1 >= w {
				x1 = w - 1
			}
			fx := sx - float64(x0)
			var r, g, bl, a float64
			for _, p := range []struct {
				x, y int
				w    float64
			}{
				{x0 + b.Min.X, y0 + b.Min.Y, (1 - fx) * (1 - fy)},
				{x1 + b.Min.X, y0 + b.Min.Y, fx * (1 - fy)},
				{x0 + b.Min.X, y1 + b.Min.Y, (1 - fx) * fy},
				{x1 + b.Min.X, y1 + b.Min.Y, fx * fy},
			} {
				pr, pg, pb, pa := img.At(p.x, p.y).RGBA()
				r += float64(pr) * p.w
				g += float64(pg) * p.w
				bl += float64(pb) * p.w
				a += float64(pa) * p.w
			}
			out.SetRGBA(x, y, colorRGBA(uint32(r), uint32(g), uint32(bl), uint32(a)))
		}
	}
	return out
}

// svgConverters 按优先级排列的外部 SVG 栅格化工具;一个都没有 → 占位。
// 纯 Go 无可用 SVG 渲染器(依赖重、字体渲染差),外调是务实选择。
var svgConverters = []struct {
	bin  string
	args func(edge int) []string
}{
	{"rsvg-convert", func(edge int) []string {
		return []string{"--keep-aspect-ratio", "--max-width", fmt.Sprint(edge), "--max-height", fmt.Sprint(edge)}
	}},
	{"inkscape", func(edge int) []string { return []string{"--export-type=png", fmt.Sprintf("--export-width=%d", edge)} }},
	{"magick", func(edge int) []string {
		return []string{"-limit", "area", "64MP", "-limit", "memory", "64MiB", "-limit", "map", "64MiB", "-limit", "time", "3", "-", "-resize", fmt.Sprintf("%dx%d>", edge, edge), "png:-"}
	}},
	{"convert", func(edge int) []string {
		return []string{"-limit", "area", "64MP", "-limit", "memory", "64MiB", "-limit", "map", "64MiB", "-limit", "time", "3", "-", "-resize", fmt.Sprintf("%dx%d>", edge, edge), "png:-"}
	}},
}

func svgToPNG(data []byte, maxEdge int) ([]byte, error) {
	return svgToPNGContext(context.Background(), data, maxEdge)
}

func svgToPNGContext(ctx context.Context, data []byte, maxEdge int) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultClipboardTimeout)
		defer cancel()
	}
	if maxEdge <= 0 {
		maxEdge = DefaultMaxEdge
	}
	for _, c := range svgConverters {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := exec.LookPath(c.bin); err != nil {
			continue
		}
		out, err := runBoundedCommandWithStdin(ctx, data, c.bin, c.args(maxEdge)...)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if len(out) == 0 {
			continue
		}
		return out, nil
	}
	return nil, fmt.Errorf("未找到 SVG 转换工具(rsvg-convert / inkscape / magick / convert)")
}

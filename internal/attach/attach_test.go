package attach

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// makePNG 造一张 w×h 的测试图;透明=true 时整图 alpha=0(测白底合成)。
func makePNG(t *testing.T, w, h int, transparent bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if transparent {
				img.SetRGBA(x, y, color.RGBA{255, 0, 0, 0})
			} else {
				img.SetRGBA(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 128, 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func write(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func defaultCfg() Config {
	return Config{Enabled: true, MaxBytes: DefaultMaxBytes, MaxEdge: DefaultMaxEdge, JPEGQuality: DefaultJPEGQuality, AutoResize: true, SVGToPNG: true}
}

func TestLoadPNGNoResizeKeepsOriginalBytes(t *testing.T) {
	raw := makePNG(t, 10, 10, false)
	res := Load(write(t, "a.png", raw), "a.png", defaultCfg())
	if res.Image == nil {
		t.Fatalf("want image, got placeholder %q err=%v", res.Placeholder, res.Err)
	}
	got, err := base64.StdEncoding.DecodeString(res.Image.Base64)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("小图不应重编码,原字节应逐字节一致")
	}
	if res.Image.MIME != "image/png" || res.Image.Width != 10 || res.Image.Height != 10 || res.Image.Name != "a.png" {
		t.Fatalf("metadata wrong: %+v", res.Image)
	}
}

func TestLoadResizesLongEdge(t *testing.T) {
	raw := makePNG(t, 3000, 1500, false)
	cfg := defaultCfg()
	cfg.MaxEdge = 1000
	res := Load(write(t, "big.png", raw), "big.png", cfg)
	if res.Image == nil {
		t.Fatalf("want image, got %q err=%v", res.Placeholder, res.Err)
	}
	if res.Image.Width != 1000 || res.Image.Height != 500 {
		t.Fatalf("want 1000x500, got %dx%d", res.Image.Width, res.Image.Height)
	}
	got, _ := base64.StdEncoding.DecodeString(res.Image.Base64)
	img, err := png.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatalf("PNG 应保持 PNG: %v", err)
	}
	if img.Bounds().Dx() != 1000 {
		t.Fatalf("decoded width %d", img.Bounds().Dx())
	}
}

func TestLoadJPEGTransparentBecomesWhite(t *testing.T) {
	// GIF 走 JPEG 转码路径(GIF 原图无缩放也不重编码?——有:非 png/jpeg/gif 才转;这里用 GIF 原样透传验证)
	// 直接验证 toOpaque:透明像素应变白而非黑
	src := image.NewRGBA(image.Rect(0, 0, 1, 1))
	src.SetRGBA(0, 0, color.RGBA{0, 0, 0, 0})
	out := toOpaque(src)
	r, g, b, _ := out.At(0, 0).RGBA()
	if r < 0xf000 || g < 0xf000 || b < 0xf000 {
		t.Fatalf("透明像素应铺白底, got r=%x g=%x b=%x", r>>8, g>>8, b>>8)
	}
}

func TestLoadOversizeJPEGFallsToPlaceholder(t *testing.T) {
	// 造一张不可压缩的噪声 JPEG,MaxBytes 设得极小 → 占位
	img := image.NewRGBA(image.Rect(0, 0, 2000, 2000))
	for y := 0; y < 2000; y++ {
		for x := 0; x < 2000; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 7 % 256), uint8(y * 13 % 256), uint8((x * y) % 256), 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	cfg := defaultCfg()
	cfg.MaxBytes = 1000 // 不可能达到
	res := Load(write(t, "noise.jpg", buf.Bytes()), "noise.jpg", cfg)
	if res.Image != nil {
		t.Fatalf("超限应占位, got %d bytes", len(res.Image.Base64))
	}
	if !strings.Contains(res.Placeholder, "[image: noise.jpg 无法加载") || !strings.Contains(res.Placeholder, "超过上限") {
		t.Fatalf("placeholder wrong: %q", res.Placeholder)
	}
}

func TestLoadAutoResizeOffOversize(t *testing.T) {
	raw := makePNG(t, 50, 50, false)
	cfg := defaultCfg()
	cfg.AutoResize = false
	cfg.MaxBytes = 10
	res := Load(write(t, "a.png", raw), "a.png", cfg)
	if res.Image != nil || !strings.Contains(res.Placeholder, "auto_resize=false") {
		t.Fatalf("want placeholder mention auto_resize=false, got %+v", res)
	}
}

func TestLoadCorruptImage(t *testing.T) {
	res := Load(write(t, "x.png", []byte("not an image")), "x.png", defaultCfg())
	if res.Image != nil || !strings.Contains(res.Placeholder, "无法识别的图片格式") {
		t.Fatalf("want unrecognized placeholder, got %+v", res)
	}
	// 魔数对但内容坏 → 解码失败分支
	res = Load(write(t, "y.png", []byte("\x89PNG\r\n\x1a\nbroken")), "y.png", defaultCfg())
	if res.Image != nil || !strings.Contains(res.Placeholder, "解码失败") {
		t.Fatalf("want decode-fail placeholder, got %+v", res)
	}
}

func TestLoadMissingFile(t *testing.T) {
	res := Load(filepath.Join(t.TempDir(), "nope.png"), "nope.png", defaultCfg())
	if res.Image != nil || !strings.Contains(res.Placeholder, "读取失败") {
		t.Fatalf("want read-fail placeholder, got %+v", res)
	}
}

func TestLoadSVG(t *testing.T) {
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="100" height="50"><rect width="100" height="50" fill="red"/></svg>`)
	cfg := defaultCfg()
	cfg.SVGToPNG = false
	res := Load(write(t, "a.svg", svg), "a.svg", cfg)
	if res.Image != nil || !strings.Contains(res.Placeholder, "svg_to_png=false") {
		t.Fatalf("SVG off → placeholder, got %+v", res)
	}
	cfg.SVGToPNG = true
	res = Load(write(t, "a.svg", svg), "a.svg", cfg)
	if _, err := exec.LookPath("rsvg-convert"); err != nil {
		if _, err := exec.LookPath("magick"); err != nil {
			if _, err := exec.LookPath("convert"); err != nil {
				t.Skip("本机无 SVG 转换工具")
			}
		}
	}
	if res.Image == nil {
		t.Fatalf("SVG 应转 PNG, got %q err=%v", res.Placeholder, res.Err)
	}
	if res.Image.MIME != "image/png" {
		t.Fatalf("want image/png, got %s", res.Image.MIME)
	}
	got, _ := base64.StdEncoding.DecodeString(res.Image.Base64)
	if _, err := png.Decode(bytes.NewReader(got)); err != nil {
		t.Fatalf("转换结果不是合法 PNG: %v", err)
	}
}

func TestSniff(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		path string
		want string
	}{
		{"png", []byte("\x89PNG\r\n\x1a\nxx"), "a.png", "image/png"},
		{"jpeg", []byte("\xff\xd8\xff\xe0xx"), "a.jpg", "image/jpeg"},
		{"gif", []byte("GIF89axx"), "a.gif", "image/gif"},
		{"webp", append([]byte("RIFF\x00\x00\x00\x00WEBP"), []byte("VP8 xx")...), "a.webp", "image/webp"},
		{"svg-by-content", []byte(`<?xml version="1.0"?><svg xmlns="x"/>`), "noext", "image/svg+xml"},
		{"svg-by-ext", []byte("<!-- hi -->"), "x.svg", "image/svg+xml"},
		{"text", []byte("hello world"), "a.txt", ""},
	}
	for _, c := range cases {
		if got := Sniff(c.data, c.path); got != c.want {
			t.Errorf("%s: want %q got %q", c.name, c.want, got)
		}
	}
}

func TestIsImagePathAndAllowed(t *testing.T) {
	for _, p := range []string{"a.png", "b.JPG", "c.jpeg", "d.gif", "e.svg", "f.webp"} {
		if !IsImagePath(p) {
			t.Errorf("%s should be image", p)
		}
	}
	for _, p := range []string{"a.txt", "b.go", "png", ".pngx"} {
		if IsImagePath(p) {
			t.Errorf("%s should not be image", p)
		}
	}
	cfg := Config{Formats: "png, jpeg"}
	if !cfg.Allowed("x.png") || !cfg.Allowed("x.JPEG") || cfg.Allowed("x.gif") || cfg.Allowed("x.txt") {
		t.Fatalf("Allowed with whitelist wrong")
	}
	if !(Config{}).Allowed("x.webp") {
		t.Fatalf("empty whitelist = allow all known")
	}
}

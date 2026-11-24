package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
)

// #64:@ 引用指向图片 + 开了 [attachments]:消息里只有占位文本,图作为 ImageData
// 随附件返回;at_attach_max_bytes 对图片不生效(图片有自己的 max_bytes/max_edge)。
func TestExpandAtMessageImage(t *testing.T) {
	base := t.TempDir()
	raw := makeTinyPNG(t, 4, 2)
	if err := os.WriteFile(filepath.Join(base, "pic.png"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.AttachmentsSpec{Enabled: true, MaxBytes: config.DefaultAttachMaxBytes, MaxEdge: config.DefaultAttachMaxEdge,
		JPEGQuality: config.DefaultAttachJPEGQuality, AutoResize: true, SVGToPNG: true}
	msg, atts := expandAtMessageCfg("看看 @pic.png", base, 16, atImageLoader(cfg)) // 16 字节:图片远超,但不应被截
	if len(atts) != 1 || atts[0].Image == nil {
		t.Fatalf("want 1 image attachment, got %+v", atts)
	}
	if atts[0].Truncated || atts[0].Image.MIME != "image/png" || atts[0].Image.Width != 4 || atts[0].Image.Height != 2 {
		t.Fatalf("image attachment wrong: %+v", atts[0])
	}
	got, _ := base64.StdEncoding.DecodeString(atts[0].Image.Base64)
	if !bytes.Equal(got, raw) {
		t.Fatalf("小图应原字节透传")
	}
	if !strings.Contains(msg, "<附件 pic.png>\n[image: pic.png 4x2]\n</附件>") || strings.Contains(msg, "已截断") {
		t.Fatalf("message should carry placeholder only, got %q", msg)
	}
}

// attachments 关闭(loader=nil):图片按文本读,旧行为不变。
func TestExpandAtMessageImageDisabled(t *testing.T) {
	base := t.TempDir()
	raw := makeTinyPNG(t, 4, 2)
	os.WriteFile(filepath.Join(base, "pic.png"), raw, 0o644)
	msg, atts := expandAtMessage("看看 @pic.png", base, 32)
	if len(atts) != 1 || atts[0].Image != nil || !atts[0].Truncated {
		t.Fatalf("disabled → text attachment truncated, got %+v", atts)
	}
	if !strings.Contains(msg, "已截断") {
		t.Fatalf("old behaviour must be intact: %q", msg)
	}
}

// 加载失败(坏图):占位文案带原因进消息,不炸、不算错误。
func TestExpandAtMessageImageBroken(t *testing.T) {
	base := t.TempDir()
	os.WriteFile(filepath.Join(base, "bad.png"), []byte("nope"), 0o644)
	cfg := config.AttachmentsSpec{Enabled: true, MaxBytes: config.DefaultAttachMaxBytes, MaxEdge: config.DefaultAttachMaxEdge,
		JPEGQuality: config.DefaultAttachJPEGQuality, AutoResize: true, SVGToPNG: true}
	msg, atts := expandAtMessageCfg("看 @bad.png", base, 32, atImageLoader(cfg))
	if len(atts) != 1 || atts[0].Image != nil {
		t.Fatalf("broken → no image, got %+v", atts)
	}
	if !strings.Contains(msg, "[image: bad.png 无法加载") {
		t.Fatalf("placeholder with reason expected, got %q", msg)
	}
}

// 不存在的图片:引用原样留给模型(与文本附件同款),不调 loader。
func TestExpandAtMessageImageMissing(t *testing.T) {
	base := t.TempDir()
	cfg := config.AttachmentsSpec{Enabled: true, MaxBytes: 1, MaxEdge: 1, JPEGQuality: 1, AutoResize: true, SVGToPNG: true}
	msg, atts := expandAtMessageCfg("看 @nope.png", base, 32, atImageLoader(cfg))
	if len(atts) != 0 || msg != "看 @nope.png" {
		t.Fatalf("missing → untouched, got %q %+v", msg, atts)
	}
}

// makeImageReader:enabled=false → nil;白名单外 → 占位;成功 → 占位 WxH + ImageData。
func TestMakeImageReader(t *testing.T) {
	off := config.AttachmentsSpec{Enabled: false}
	if makeImageReader(off) != nil || atImageLoader(off) != nil {
		t.Fatalf("enabled=false 必须返回 nil")
	}
	base := t.TempDir()
	raw := makeTinyPNG(t, 3, 5)
	p := filepath.Join(base, "a.png")
	os.WriteFile(p, raw, 0o644)

	on := config.AttachmentsSpec{Enabled: true, MaxBytes: config.DefaultAttachMaxBytes, MaxEdge: config.DefaultAttachMaxEdge,
		JPEGQuality: config.DefaultAttachJPEGQuality, AutoResize: true, SVGToPNG: true}
	text, img := makeImageReader(on)(p, "a.png")
	if img == nil || text != "[image: a.png 3x5]" || img.Name != "a.png" {
		t.Fatalf("reader wrong: %q %+v", text, img)
	}

	wl := on
	wl.Formats = "jpg"
	text, img = makeImageReader(wl)(p, "a.png")
	if img != nil || !strings.Contains(text, "白名单") {
		t.Fatalf("whitelist should block png: %q %v", text, img)
	}

	os.WriteFile(filepath.Join(base, "b.png"), []byte("x"), 0o644)
	text, img = makeImageReader(on)(filepath.Join(base, "b.png"), "b.png")
	if img != nil || !strings.Contains(text, "无法加载") {
		t.Fatalf("broken → placeholder: %q %v", text, img)
	}
}

func makeTinyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{10, 20, 30, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

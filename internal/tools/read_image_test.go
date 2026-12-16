package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
)

func makePNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func fixedGate() *permission.Gate {
	return permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil) // 读默认全开(#17)
}

// #64:未注入 ImageReader(eval 路径)时图片按文本读,RunBlocks 与 Run 等价。
func TestReadFileImageWithoutReaderIsText(t *testing.T) {
	SetImageReader(nil)
	dir := t.TempDir()
	p := filepath.Join(dir, "a.png")
	if err := os.WriteFile(p, makePNGBytes(t, 4, 4), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(NewReadFile(dir, fixedGate()))
	blocks, isErr := reg.RunBlocks(context.Background(), "read_file", map[string]any{"path": "a.png"})
	if !isErr || len(blocks) != 1 || blocks[0].Type != llm.BlockText || !strings.Contains(blocks[0].Text, "二进制") {
		t.Fatalf("want 单文本块, got %+v err=%v", blocks, isErr)
	}
	text, _ := reg.Run(context.Background(), "read_file", map[string]any{"path": "a.png"})
	if text != blocks[0].Text {
		t.Fatalf("Run 与 RunBlocks 文本应一致")
	}
}

// #64:注入 ImageReader 后,图片路径返回「文本 + image 块」;文本文件不受影响。
func TestReadFileImageWithReader(t *testing.T) {
	t.Cleanup(func() { SetImageReader(nil) })
	dir := t.TempDir()
	p := filepath.Join(dir, "pic.png")
	if err := os.WriteFile(p, makePNGBytes(t, 4, 2), 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "a.txt")
	os.WriteFile(txt, []byte("hello"), 0o644)
	var gotAbs, gotRel string
	SetImageReader(func(abs, rel string) (string, *llm.ImageData) {
		gotAbs, _ = os.Readlink(abs)
		gotRel = rel
		return "[image: pic.png 4x2]", &llm.ImageData{MIME: "image/png", Base64: base64.StdEncoding.EncodeToString(makePNGBytes(t, 4, 2)), Width: 4, Height: 2, Name: "pic.png"}
	})
	reads := NewReadTracker()
	reg := NewRegistry(NewReadFileTracked(dir, fixedGate(), reads))
	blocks, isErr := reg.RunBlocks(context.Background(), "read_file", map[string]any{"path": "pic.png"})
	if isErr || len(blocks) != 2 {
		t.Fatalf("want 2 blocks, got %+v err=%v", blocks, isErr)
	}
	if blocks[0].Type != llm.BlockText || blocks[0].Text != "[image: pic.png 4x2]" {
		t.Fatalf("text block wrong: %+v", blocks[0])
	}
	if blocks[1].Type != llm.BlockImage || blocks[1].Image == nil || blocks[1].ID != "" {
		t.Fatalf("image block wrong(ID 应留空由 agent 回填): %+v", blocks[1])
	}
	if gotAbs != p || gotRel != "pic.png" {
		t.Fatalf("reader args wrong: %q %q", gotAbs, gotRel)
	}
	if !reads.Seen(p) {
		t.Fatalf("读图也应登记 read-before-edit")
	}
	// 文本文件仍单块
	blocks, _ = reg.RunBlocks(context.Background(), "read_file", map[string]any{"path": "a.txt"})
	if len(blocks) != 1 || blocks[0].Text != "hello" {
		t.Fatalf("text file should be single block, got %+v", blocks)
	}
	// reader 失败(img=nil):只有占位文本,不算错误
	SetImageReader(func(abs, rel string) (string, *llm.ImageData) { return "[image: pic.png 无法加载: x]", nil })
	blocks, isErr = reg.RunBlocks(context.Background(), "read_file", map[string]any{"path": "pic.png"})
	if isErr || len(blocks) != 1 || !strings.Contains(blocks[0].Text, "无法加载") {
		t.Fatalf("reader 失败应只给占位文本, got %+v err=%v", blocks, isErr)
	}
}

// #64:图片路径的缺参/越界/不存在仍走普通 Run 的同一条文案。
func TestReadFileImageErrorsKeepText(t *testing.T) {
	t.Cleanup(func() { SetImageReader(nil) })
	dir := t.TempDir()
	called := false
	SetImageReader(func(abs, rel string) (string, *llm.ImageData) { called = true; return "", nil })
	reg := NewRegistry(NewReadFile(dir, fixedGate()))
	blocks, isErr := reg.RunBlocks(context.Background(), "read_file", map[string]any{"path": "nope.png"})
	if !isErr || !strings.Contains(blocks[0].Text, "文件不存在") || called {
		t.Fatalf("不存在的图片应走普通文案, got %+v err=%v called=%v", blocks, isErr, called)
	}
	blocks, isErr = reg.RunBlocks(context.Background(), "read_file", map[string]any{})
	if !isErr || !strings.Contains(blocks[0].Text, "缺少 path") {
		t.Fatalf("缺参应走普通文案, got %+v", blocks)
	}
}

func TestIsImagePath(t *testing.T) {
	for _, p := range []string{"a.png", "B.JPG", "c.jpeg", "d.gif", "e.webp", "f.svg"} {
		if !IsImagePath(p) {
			t.Errorf("%s should be image", p)
		}
	}
	for _, p := range []string{"a.txt", "b.go", "png", ".pngx"} {
		if IsImagePath(p) {
			t.Errorf("%s should not be image", p)
		}
	}
}

// RunBlocks 对普通工具与 Run 等价;未知工具与 panic 走错误块。
func TestRegistryRunBlocksFallback(t *testing.T) {
	reg := NewRegistry(Tool{Name: "upper", Run: func(_ context.Context, in map[string]any) (string, bool) {
		return strings.ToUpper(in["s"].(string)), false
	}})
	blocks, isErr := reg.RunBlocks(context.Background(), "upper", map[string]any{"s": "ab"})
	if isErr || len(blocks) != 1 || blocks[0].Text != "AB" {
		t.Fatalf("fallback wrong: %+v", blocks)
	}
	if b, isErr := reg.RunBlocks(context.Background(), "nope", nil); !isErr || !strings.Contains(b[0].Text, "未知工具") {
		t.Fatalf("unknown tool wrong: %+v", b)
	}
	reg = NewRegistry(Tool{Name: "boom", Run: func(_ context.Context, in map[string]any) (string, bool) { panic("x") }})
	if b, isErr := reg.RunBlocks(context.Background(), "boom", nil); !isErr || !strings.Contains(b[0].Text, "panic") {
		t.Fatalf("panic should be error block: %+v", b)
	}
	// RunRich 返回空 → 回落 Run
	reg = NewRegistry(Tool{Name: "r", Run: func(_ context.Context, in map[string]any) (string, bool) { return "plain", false },
		RunRich: func(_ context.Context, in map[string]any) ([]llm.Block, bool) { return nil, false }})
	if b, _ := reg.RunBlocks(context.Background(), "r", nil); b[0].Text != "plain" {
		t.Fatalf("empty rich → fallback Run, got %+v", b)
	}
}

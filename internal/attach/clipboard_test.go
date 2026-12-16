package attach

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 64, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// makePNGBombHeader 构造声明超大尺寸（如 10000x10000）的合法 PNG 头，用于验证 DecodeConfig 拦截解压炸弹。
func makePNGBombHeader(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.WriteString("\x89PNG\r\n\x1a\n")
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	writePNGChunk(&buf, "IHDR", ihdr[:])
	writePNGChunk(&buf, "IEND", nil)
	return buf.Bytes()
}

func writePNGChunk(buf *bytes.Buffer, kind string, data []byte) {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	buf.Write(lenBuf[:])
	buf.WriteString(kind)
	buf.Write(data)
	h := crc32.NewIEEE()
	_, _ = h.Write([]byte(kind))
	_, _ = h.Write(data)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], h.Sum32())
	buf.Write(crcBuf[:])
}

func TestReadClipboardImageWaylandPNGAndJPEGResize(t *testing.T) {
	pngBytes := makePNG(t, 2400, 1200, false)
	env := clipboardEnv{
		GOOS: "linux",
		Getenv: func(k string) string {
			if k == "WAYLAND_DISPLAY" {
				return "wayland-0"
			}
			return ""
		},
		LookPath: func(bin string) (string, error) {
			if bin == "wl-paste" {
				return "/usr/bin/wl-paste", nil
			}
			return "", errors.New("not found")
		},
		RunCommand: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "wl-paste" {
				return nil, errors.New("unexpected binary")
			}
			if len(args) == 1 && args[0] == "--list-types" {
				return []byte("text/plain\nimage/png\n"), nil
			}
			if len(args) == 3 && args[0] == "--no-newline" && args[1] == "--type" && args[2] == "image/png" {
				return pngBytes, nil
			}
			return nil, errors.New("unexpected args")
		},
	}

	cfg := defaultCfg()
	cfg.MaxEdge = 1000
	res := readClipboardImageWithEnv(context.Background(), cfg, env)
	if res.Image == nil || res.Err != nil {
		t.Fatalf("want resized PNG image, got err=%v placeholder=%q", res.Err, res.Placeholder)
	}
	if res.Image.MIME != "image/png" || res.Image.Width != 1000 || res.Image.Height != 500 || res.Image.Name != "clipboard.png" {
		t.Fatalf("unexpected image metadata: %+v", res.Image)
	}

	// 验证 JPEG 路径（且按配置转码/保留尺寸）。
	jpgBytes := makeJPEG(t, 80, 40)
	env.RunCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "--list-types" {
			return []byte("image/jpeg\n"), nil
		}
		if len(args) == 3 && args[2] == "image/jpeg" {
			return jpgBytes, nil
		}
		return nil, errors.New("unexpected args")
	}
	res = readClipboardImageWithEnv(context.Background(), defaultCfg(), env)
	if res.Image == nil || res.Image.MIME != "image/jpeg" || res.Image.Name != "clipboard.jpg" {
		t.Fatalf("want JPEG clipboard image, got %+v err=%v", res.Image, res.Err)
	}
}

func TestReadClipboardImageX11AndDarwin(t *testing.T) {
	pngBytes := makePNG(t, 32, 24, false)

	x11Env := clipboardEnv{
		GOOS: "linux",
		Getenv: func(k string) string {
			if k == "DISPLAY" {
				return ":0"
			}
			return ""
		},
		LookPath: func(bin string) (string, error) {
			if bin == "xclip" {
				return "/usr/bin/xclip", nil
			}
			return "", errors.New("not found")
		},
		RunCommand: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "xclip" {
				return nil, errors.New("unexpected binary")
			}
			joined := strings.Join(args, " ")
			if joined == "-selection clipboard -t TARGETS -o" {
				return []byte("TARGETS\nimage/png\n"), nil
			}
			if joined == "-selection clipboard -t image/png -o" {
				return pngBytes, nil
			}
			return nil, errors.New("unexpected args")
		},
	}
	res := readClipboardImageWithEnv(context.Background(), Config{}, x11Env)
	if res.Image == nil || res.Image.Width != 32 || res.Image.Height != 24 {
		t.Fatalf("X11 clipboard failed: %+v err=%v", res.Image, res.Err)
	}

	// macOS osascript 十六进制 PNGf 回退路径。
	darwinEnv := clipboardEnv{
		GOOS:   "darwin",
		Getenv: func(string) string { return "" },
		LookPath: func(bin string) (string, error) {
			if bin == "osascript" {
				return "/usr/bin/osascript", nil
			}
			return "", errors.New("not found")
		},
		RunCommand: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "osascript" {
				return nil, errors.New("unexpected binary")
			}
			return []byte("«data PNGf" + strings.ToUpper(hex.EncodeToString(pngBytes)) + "»\n"), nil
		},
	}
	res = readClipboardImageWithEnv(context.Background(), Config{}, darwinEnv)
	if res.Image == nil || res.Image.MIME != "image/png" || res.Image.Width != 32 {
		t.Fatalf("Darwin osascript fallback failed: %+v err=%v", res.Image, res.Err)
	}
}

func TestReadClipboardImageEmptyAndMissingTool(t *testing.T) {
	// 1) 仅有纯文本 / 空剪贴板 → ErrClipboardNoImage
	textOnlyEnv := clipboardEnv{
		GOOS: "linux",
		Getenv: func(k string) string {
			if k == "WAYLAND_DISPLAY" {
				return "wayland-0"
			}
			return ""
		},
		LookPath: func(bin string) (string, error) { return "/usr/bin/" + bin, nil },
		RunCommand: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte("text/plain;charset=utf-8\n"), nil
		},
	}
	res := readClipboardImageWithEnv(context.Background(), defaultCfg(), textOnlyEnv)
	if res.Image != nil || !errors.Is(res.Err, ErrClipboardNoImage) {
		t.Fatalf("want ErrClipboardNoImage for text-only clipboard, got %+v err=%v", res, res.Err)
	}

	// 2) 无显示环境变量（如 SSH 会话）→ ErrNoClipboardTool
	sshEnv := clipboardEnv{
		GOOS:     "linux",
		Getenv:   func(string) string { return "" },
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
	}
	res = readClipboardImageWithEnv(context.Background(), defaultCfg(), sshEnv)
	if res.Image != nil || !errors.Is(res.Err, ErrNoClipboardTool) {
		t.Fatalf("want ErrNoClipboardTool for headless env, got %+v err=%v", res, res.Err)
	}

	// 3) 有 DISPLAY 但缺少 xclip 二进制 → ErrNoClipboardTool
	missingBinEnv := clipboardEnv{
		GOOS:     "linux",
		Getenv:   func(k string) string { return ":0" },
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
	}
	res = readClipboardImageWithEnv(context.Background(), defaultCfg(), missingBinEnv)
	if res.Image != nil || !errors.Is(res.Err, ErrNoClipboardTool) {
		t.Fatalf("want ErrNoClipboardTool for missing binary, got %+v err=%v", res, res.Err)
	}
}

func TestReadClipboardImageGuardsRawSizePixelBombAndTimeout(t *testing.T) {
	baseEnv := func(run func(context.Context, string, ...string) ([]byte, error)) clipboardEnv {
		return clipboardEnv{
			GOOS:       "linux",
			Getenv:     func(k string) string { return "wayland-0" },
			LookPath:   func(bin string) (string, error) { return "/usr/bin/" + bin, nil },
			RunCommand: run,
		}
	}

	// 1) 原始字节超出 20 MiB 上限：在解码前拒绝。
	oversized := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, MaxInputImageBytes+10)...)
	res := readClipboardImageWithEnv(context.Background(), defaultCfg(), baseEnv(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "--list-types" {
			return []byte("image/png\n"), nil
		}
		return oversized, nil
	}))
	if res.Image != nil || !errors.Is(res.Err, ErrImageTooLarge) {
		t.Fatalf("want ErrImageTooLarge for >20MiB input, got %+v err=%v", res, res.Err)
	}

	// 2) 解压炸弹（10000x10000 = 100MP > 64MP）：由 DecodeConfig 在全量 Decode 前拦截。
	bomb := makePNGBombHeader(10_000, 10_000)
	res = readClipboardImageWithEnv(context.Background(), defaultCfg(), baseEnv(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "--list-types" {
			return []byte("image/png\n"), nil
		}
		return bomb, nil
	}))
	if res.Image != nil || !errors.Is(res.Err, ErrImageTooManyPixels) {
		t.Fatalf("want ErrImageTooManyPixels for 100MP bomb, got %+v err=%v", res, res.Err)
	}

	// 3) 超时 / 上下文取消不阻塞。
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	res = readClipboardImageWithEnv(ctx, defaultCfg(), baseEnv(func(c context.Context, _ string, _ ...string) ([]byte, error) {
		<-c.Done()
		return nil, c.Err()
	}))
	if res.Image != nil || !errors.Is(res.Err, context.DeadlineExceeded) {
		t.Fatalf("want DeadlineExceeded on timeout, got %+v err=%v", res, res.Err)
	}
}

func TestLoadImageFileWorkspaceAndGuards(t *testing.T) {
	base := t.TempDir()
	outsideDir := t.TempDir()
	pngBytes := makePNG(t, 24, 16, false)

	relFile := filepath.Join(base, "docs", "ui.png")
	if err := os.MkdirAll(filepath.Dir(relFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(relFile, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	absFile := filepath.Join(outsideDir, "shot.png")
	if err := os.WriteFile(absFile, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// 工作区相对路径、引号包裹、以及工作区内绝对路径均可加载。
	res := LoadImageFile(context.Background(), base, `"docs/ui.png"`, DefaultConfig())
	if res.Image == nil || res.Image.Name != "docs/ui.png" || res.Image.Width != 24 {
		t.Fatalf("relative LoadImageFile failed: %+v err=%v", res.Image, res.Err)
	}
	got, _ := base64.StdEncoding.DecodeString(res.Image.Base64)
	if !bytes.Equal(got, pngBytes) {
		t.Fatal("small PNG bytes altered")
	}

	res = LoadImageFile(context.Background(), base, relFile, DefaultConfig())
	if res.Image == nil || res.Image.Name != "docs/ui.png" {
		t.Fatalf("in-workspace absolute LoadImageFile failed: %+v err=%v", res.Image, res.Err)
	}

	// [P0-1] 裸 "~" / "~/" 与空路径绝不 panic，安全拒绝。
	for _, bad := range []string{"", "   ", "~", "~/", `~\`} {
		res = LoadImageFile(context.Background(), base, bad, DefaultConfig())
		if res.Image != nil || !errors.Is(res.Err, ErrPathInvalid) {
			t.Fatalf("expected ErrPathInvalid for %q, got %+v err=%v", bad, res, res.Err)
		}
	}

	// [P0-2] 工作区外绝对路径与指向工作区外的符号链接均必须拦截。
	res = LoadImageFile(context.Background(), base, absFile, DefaultConfig())
	if res.Image != nil || !errors.Is(res.Err, ErrPathInvalid) {
		t.Fatalf("want ErrPathInvalid for out-of-workspace abs path %q, got %+v err=%v", absFile, res, res.Err)
	}
	escapeLink := filepath.Join(base, "escape.png")
	if err := os.Symlink(absFile, escapeLink); err == nil {
		res = LoadImageFile(context.Background(), base, "escape.png", DefaultConfig())
		if res.Image != nil || !errors.Is(res.Err, ErrPathInvalid) {
			t.Fatalf("want ErrPathInvalid for symlink escaping workspace, got %+v err=%v", res, res.Err)
		}
	}

	// 相对路径穿越必须拦截。
	escapeRel, err := filepath.Rel(base, absFile)
	if err != nil {
		t.Fatal(err)
	}
	res = LoadImageFile(context.Background(), base, escapeRel, DefaultConfig())
	if res.Image != nil || !errors.Is(res.Err, ErrPathInvalid) {
		t.Fatalf("want ErrPathInvalid for relative traversal %q, got %+v err=%v", escapeRel, res, res.Err)
	}

	// 像素炸弹文件拦截。
	bombPath := filepath.Join(base, "bomb.png")
	if err := os.WriteFile(bombPath, makePNGBombHeader(9000, 9000), 0o644); err != nil {
		t.Fatal(err)
	}
	res = LoadImageFile(context.Background(), base, "bomb.png", DefaultConfig())
	if res.Image != nil || !errors.Is(res.Err, ErrImageTooManyPixels) {
		t.Fatalf("want ErrImageTooManyPixels for file bomb, got %+v err=%v", res, res.Err)
	}

	// 非图片文本文件拦截。
	txtPath := filepath.Join(base, "notes.txt")
	if err := os.WriteFile(txtPath, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = LoadImageFile(context.Background(), base, "notes.txt", DefaultConfig())
	if res.Image != nil || !errors.Is(res.Err, ErrUnsupportedImage) {
		t.Fatalf("want ErrUnsupportedImage for text file, got %+v err=%v", res, res.Err)
	}
}

func makeWebPVP8X(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(22))
	buf.WriteString("WEBP")
	buf.WriteString("VP8X")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(10))
	buf.Write([]byte{0, 0, 0, 0}) // flags + reserved
	wm1 := w - 1
	hm1 := h - 1
	buf.Write([]byte{byte(wm1), byte(wm1 >> 8), byte(wm1 >> 16)})
	buf.Write([]byte{byte(hm1), byte(hm1 >> 8), byte(hm1 >> 16)})
	return buf.Bytes()
}

func makeWebPVP8L(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(17))
	buf.WriteString("WEBP")
	buf.WriteString("VP8L")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(5))
	buf.WriteByte(0x2f)
	packed := ((w - 1) & 0x3fff) | (((h - 1) & 0x3fff) << 14)
	_ = binary.Write(&buf, binary.LittleEndian, packed)
	return buf.Bytes()
}

func makeWebPVP8(w, h uint16) []byte {
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(22))
	buf.WriteString("WEBP")
	buf.WriteString("VP8 ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(10))
	buf.Write([]byte{0x10, 0x00, 0x00}) // frame tag
	buf.Write([]byte{0x9d, 0x01, 0x2a}) // VP8 keyframe start code
	_ = binary.Write(&buf, binary.LittleEndian, w&0x3fff)
	_ = binary.Write(&buf, binary.LittleEndian, h&0x3fff)
	return buf.Bytes()
}

func TestDecodeWebPAndSVGGuards(t *testing.T) {
	base := t.TempDir()

	// [P0-4] WebP VP8X 与 VP8 像素炸弹 (> 64 MP) 必须在接受前拦截。
	webpBomb := filepath.Join(base, "bomb.webp")
	if err := os.WriteFile(webpBomb, makeWebPVP8X(10_000, 10_000), 0o644); err != nil {
		t.Fatal(err)
	}
	res := LoadImageFile(context.Background(), base, "bomb.webp", DefaultConfig())
	if res.Image != nil || !errors.Is(res.Err, ErrImageTooManyPixels) {
		t.Fatalf("want ErrImageTooManyPixels for WebP VP8X bomb, got %+v err=%v", res, res.Err)
	}
	webpVP8Bomb := filepath.Join(base, "vp8bomb.webp")
	if err := os.WriteFile(webpVP8Bomb, makeWebPVP8(9000, 9000), 0o644); err != nil {
		t.Fatal(err)
	}
	res = LoadImageFile(context.Background(), base, "vp8bomb.webp", DefaultConfig())
	if res.Image != nil || !errors.Is(res.Err, ErrImageTooManyPixels) {
		t.Fatalf("want ErrImageTooManyPixels for WebP VP8 bomb, got %+v err=%v", res, res.Err)
	}

	// 合法小 WebP VP8L 与 VP8 正确解析宽高并透传。
	webpOK := filepath.Join(base, "ok.webp")
	if err := os.WriteFile(webpOK, makeWebPVP8L(320, 240), 0o644); err != nil {
		t.Fatal(err)
	}
	res = LoadImageFile(context.Background(), base, "ok.webp", DefaultConfig())
	if res.Image == nil || res.Image.Width != 320 || res.Image.Height != 240 {
		t.Fatalf("want valid WebP 320x240, got %+v err=%v", res.Image, res.Err)
	}
	webpVP8OK := filepath.Join(base, "vp8ok.webp")
	if err := os.WriteFile(webpVP8OK, makeWebPVP8(640, 480), 0o644); err != nil {
		t.Fatal(err)
	}
	res = LoadImageFile(context.Background(), base, "vp8ok.webp", DefaultConfig())
	if res.Image == nil || res.Image.Width != 640 || res.Image.Height != 480 {
		t.Fatalf("want valid WebP VP8 640x480, got %+v err=%v", res.Image, res.Err)
	}

	// [P0-4] 超大 SVG (> 2 MiB)、超大尺寸 SVG (> 64 MP) 及 >10KiB 注释掩盖的超大 SVG 均在栅格化前拦截。
	bigSVG := `<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat(" ", MaxSVGInputBytes+10) + `</svg>`
	if err := os.WriteFile(filepath.Join(base, "big.svg"), []byte(bigSVG), 0o644); err != nil {
		t.Fatal(err)
	}
	res = LoadImageFile(context.Background(), base, "big.svg", DefaultConfig())
	if res.Image != nil || !errors.Is(res.Err, ErrImageTooLarge) {
		t.Fatalf("want ErrImageTooLarge for >2MiB SVG, got %+v err=%v", res, res.Err)
	}

	bombSVG := `<svg xmlns="http://www.w3.org/2000/svg" width="20000" height="20000"><rect width="10" height="10"/></svg>`
	if err := os.WriteFile(filepath.Join(base, "bomb.svg"), []byte(bombSVG), 0o644); err != nil {
		t.Fatal(err)
	}
	res = LoadImageFile(context.Background(), base, "bomb.svg", DefaultConfig())
	if res.Image != nil || !errors.Is(res.Err, ErrImageTooManyPixels) {
		t.Fatalf("want ErrImageTooManyPixels for 20000x20000 SVG, got %+v err=%v", res, res.Err)
	}

	commentBombSVG := "<!-- " + strings.Repeat("pad", 4000) + " -->\n" + bombSVG
	if err := os.WriteFile(filepath.Join(base, "comment-bomb.svg"), []byte(commentBombSVG), 0o644); err != nil {
		t.Fatal(err)
	}
	res = LoadImageFile(context.Background(), base, "comment-bomb.svg", DefaultConfig())
	if res.Image != nil || !errors.Is(res.Err, ErrImageTooManyPixels) {
		t.Fatalf("want ErrImageTooManyPixels for >10KiB commented SVG, got %+v err=%v", res, res.Err)
	}
}

func TestRunBoundedCommandTimeoutKillsDescendantsPromptly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix process group test")
	}
	env := clipboardEnv{
		GOOS:     "linux",
		Getenv:   func(string) string { return "wayland-0" },
		LookPath: func(string) (string, error) { return "/bin/sh", nil },
		RunCommand: func(ctx context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "--list-types" {
				return []byte("image/png\n"), nil
			}
			// 派生后台子进程继承 stdout，验证超时能迅速终止整组而非卡到 30s。
			return runBoundedCommand(ctx, "sh", "-c", "sleep 30 & wait")
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := readClipboardImageWithEnv(ctx, DefaultConfig(), env)
	elapsed := time.Since(start)
	if res.Image != nil || !errors.Is(res.Err, context.DeadlineExceeded) {
		t.Fatalf("want DeadlineExceeded, got %+v err=%v", res, res.Err)
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("pipe timeout hung for %v (want <500ms)", elapsed)
	}
}

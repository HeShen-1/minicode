package attach

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/HeShen-1/minicode/internal/llm"
)

// LoadImageFile 使用与剪贴板相同的有界安全解码管线加载显式图片文件（工作区相对路径受 os.Root 约束）。
func LoadImageFile(ctx context.Context, base, rawPath string, cfg Config) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return failed(rawPath, err)
	}
	cleanPath, err := cleanUserImagePath(rawPath)
	if err != nil {
		return failed(rawPath, err)
	}

	var (
		data []byte
		name string
	)
	if filepath.IsAbs(cleanPath) {
		name = filepath.Base(cleanPath)
		data, err = readBoundedFile(nil, cleanPath)
	} else {
		if !filepath.IsLocal(cleanPath) {
			return failed(cleanPath, fmt.Errorf("%w: path escapes workspace", ErrPathInvalid))
		}
		name = filepath.ToSlash(cleanPath)
		data, err = readBoundedWorkspaceFile(base, cleanPath)
	}
	if err != nil {
		return failed(name, err)
	}
	if err := ctx.Err(); err != nil {
		return failed(name, err)
	}

	normCfg := normalizeImageConfig(cfg)
	if normCfg.Formats != "" && !normCfg.Allowed(cleanPath) {
		return failed(name, fmt.Errorf("%w: format not allowed by config", ErrUnsupportedImage))
	}
	return decodeImageBytes(ctx, data, cleanPath, name, normCfg)
}

func cleanUserImagePath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			s = strings.TrimSpace(s[1 : len(s)-1])
		}
	}
	if s == "" {
		return "", fmt.Errorf("%w: empty path", ErrPathInvalid)
	}
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", fmt.Errorf("%w: cannot resolve home directory", ErrPathInvalid)
		}
		s = filepath.Join(home, s[2:])
	}
	return filepath.Clean(s), nil
}

func readBoundedWorkspaceFile(base, relPath string) ([]byte, error) {
	if base == "" {
		return readBoundedFile(nil, relPath)
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readBoundedFile(root, relPath)
}

func readBoundedFile(root *os.Root, path string) ([]byte, error) {
	var (
		info os.FileInfo
		f    *os.File
		err  error
	)
	if root != nil {
		info, err = root.Stat(path)
	} else {
		info, err = os.Stat(path)
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: not a regular file", ErrPathInvalid)
	}
	if info.Size() > MaxInputImageBytes {
		return nil, fmt.Errorf("%w: file %d bytes exceeds %d bytes", ErrImageTooLarge, info.Size(), MaxInputImageBytes)
	}
	if root != nil {
		f, err = root.Open(path)
	} else {
		f, err = os.Open(path)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxInputImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxInputImageBytes {
		return nil, fmt.Errorf("%w: input exceeds %d bytes", ErrImageTooLarge, MaxInputImageBytes)
	}
	return data, nil
}

func normalizeImageConfig(cfg Config) Config {
	if cfg == (Config{}) {
		return DefaultConfig()
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	if cfg.MaxEdge <= 0 {
		cfg.MaxEdge = DefaultMaxEdge
	}
	if cfg.JPEGQuality <= 0 {
		cfg.JPEGQuality = DefaultJPEGQuality
	}
	return cfg
}

func decodeImageBytes(ctx context.Context, data []byte, pathHint, name string, cfg Config) Result {
	if err := ctx.Err(); err != nil {
		return failed(name, err)
	}
	cfg = normalizeImageConfig(cfg)
	if !cfg.Enabled {
		return failed(name, fmt.Errorf("%w: attachments disabled", ErrUnsupportedImage))
	}
	if len(data) == 0 {
		return failed(name, fmt.Errorf("%w: empty image data", ErrUnsupportedImage))
	}
	if len(data) > MaxInputImageBytes {
		return failed(name, fmt.Errorf("%w: input %d bytes exceeds %d bytes", ErrImageTooLarge, len(data), MaxInputImageBytes))
	}

	mime := Sniff(data, pathHint)
	switch mime {
	case "image/svg+xml":
		if !cfg.SVGToPNG {
			return failed(name, fmt.Errorf("%w: SVG conversion disabled", ErrUnsupportedImage))
		}
		pngData, err := svgToPNGContext(ctx, data, cfg.MaxEdge)
		if err != nil {
			return failed(name, fmt.Errorf("%w: SVG conversion failed: %v", ErrUnsupportedImage, err))
		}
		data, mime = pngData, "image/png"
		if len(data) > MaxInputImageBytes {
			return failed(name, fmt.Errorf("%w: converted SVG %d bytes exceeds %d bytes", ErrImageTooLarge, len(data), MaxInputImageBytes))
		}
	case "":
		return failed(name, fmt.Errorf("%w: unrecognized image format", ErrUnsupportedImage))
	case "image/webp":
		if len(data) > cfg.MaxBytes {
			return failed(name, fmt.Errorf("%w: %d bytes exceeds %d bytes", ErrImageTooLarge, len(data), cfg.MaxBytes))
		}
		return Result{Image: &llm.ImageData{
			MIME:   mime,
			Base64: base64.StdEncoding.EncodeToString(data),
			Name:   name,
		}}
	}

	if err := checkImageDimensions(bytes.NewReader(data)); err != nil {
		return failed(name, err)
	}
	if err := ctx.Err(); err != nil {
		return failed(name, err)
	}
	if !cfg.AutoResize && len(data) > cfg.MaxBytes {
		return failed(name, fmt.Errorf("%w: %d bytes exceeds %d (auto_resize=false)", ErrImageTooLarge, len(data), cfg.MaxBytes))
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return failed(name, fmt.Errorf("%w: image decode failed: %v", ErrUnsupportedImage, err))
	}
	if err := ctx.Err(); err != nil {
		return failed(name, err)
	}

	out, outMime := data, mime
	var final image.Image = img
	if cfg.AutoResize {
		res, resMime, resImg := fitImage(img, mime, cfg)
		final = resImg
		if res != nil {
			out, outMime = res, resMime
		}
	}
	width, height := final.Bounds().Dx(), final.Bounds().Dy()
	if len(out) > cfg.MaxBytes {
		if outMime == "image/jpeg" {
			out, _, _ = encodeJPEG(final, cfg.JPEGQuality/2)
		}
		if len(out) > cfg.MaxBytes {
			return failed(name, fmt.Errorf("%w: processed %d bytes exceeds %d bytes", ErrImageTooLarge, len(out), cfg.MaxBytes))
		}
	}
	return Result{Image: &llm.ImageData{
		MIME:   outMime,
		Base64: base64.StdEncoding.EncodeToString(out),
		Width:  width,
		Height: height,
		Name:   name,
	}}
}

func checkImageDimensions(r io.Reader) error {
	ic, _, err := image.DecodeConfig(r)
	if err != nil {
		return fmt.Errorf("%w: image decode failed: %v", ErrUnsupportedImage, err)
	}
	if ic.Width <= 0 || ic.Height <= 0 {
		return fmt.Errorf("%w: invalid dimensions %dx%d", ErrUnsupportedImage, ic.Width, ic.Height)
	}
	if int64(ic.Width) > MaxImagePixels/int64(ic.Height) {
		return fmt.Errorf("%w: %dx%d exceeds %d pixels", ErrImageTooManyPixels, ic.Width, ic.Height, MaxImagePixels)
	}
	return nil
}

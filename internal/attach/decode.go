package attach

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/HeShen-1/minicode/internal/llm"
)

const (
	maxSVGHeaderScanBytes = 8192
	maxBoundedSVGEdge     = 8000
)

var (
	svgWidthRe   = regexp.MustCompile(`(?i)\bwidth\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	svgHeightRe  = regexp.MustCompile(`(?i)\bheight\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	svgViewBoxRe = regexp.MustCompile(`(?i)\bviewBox\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

// LoadImageFile 使用与剪贴板相同的有界安全解码管线加载图片文件，严格圈死在工作区 base 内。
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
	if base == "" {
		base = "."
	}
	canonBase, rel, err := resolveWorkspaceImagePath(base, cleanPath)
	if err != nil {
		return failed(cleanPath, err)
	}
	name := filepath.ToSlash(rel)
	data, err := readWorkspaceRegularFile(canonBase, rel)
	if err != nil {
		return failed(name, err)
	}
	if err := ctx.Err(); err != nil {
		return failed(name, err)
	}

	normCfg := normalizeImageConfig(cfg)
	if normCfg.Formats != "" && !normCfg.Allowed(rel) {
		return failed(name, fmt.Errorf("%w: format not allowed by config", ErrUnsupportedImage))
	}
	return decodeImageBytes(ctx, data, rel, name, normCfg)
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
		if s == "~" {
			s = home
		} else {
			s = filepath.Join(home, s[2:])
		}
	}
	return filepath.Clean(s), nil
}

func resolveWorkspaceImagePath(base, cleanPath string) (string, string, error) {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrPathInvalid, err)
	}
	canonBase, err := canonicalPath(absBase)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrPathInvalid, err)
	}
	target := cleanPath
	if !filepath.IsAbs(target) {
		if !filepath.IsLocal(cleanPath) {
			return "", "", fmt.Errorf("%w: path escapes workspace", ErrPathInvalid)
		}
		target = filepath.Join(canonBase, cleanPath)
	}
	canonTarget, err := canonicalPath(target)
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(canonBase, canonTarget)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrPathInvalid, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", "", fmt.Errorf("%w: path outside workspace", ErrPathInvalid)
	}
	return canonBase, rel, nil
}

func canonicalPath(abs string) (string, error) {
	ancestor := filepath.Clean(abs)
	for {
		_, err := os.Lstat(ancestor)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) || filepath.Dir(ancestor) == ancestor {
			return "", err
		}
		ancestor = filepath.Dir(ancestor)
	}
	resolved, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return "", fmt.Errorf("%w: invalid symlink: %v", ErrPathInvalid, err)
	}
	suffix, err := filepath.Rel(ancestor, abs)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, suffix), nil
}

// readWorkspaceRegularFile 先以 O_NONBLOCK 经 os.Root 打开文件再 f.Stat()，消除 FIFO/TOCTOU 阻塞风险。
func readWorkspaceRegularFile(canonBase, relPath string) ([]byte, error) {
	root, err := os.OpenRoot(canonBase)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(relPath, os.O_RDONLY|openNonBlockingFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: not a regular file", ErrPathInvalid)
	}
	if info.Size() > MaxInputImageBytes {
		return nil, fmt.Errorf("%w: file %d bytes exceeds %d bytes", ErrImageTooLarge, info.Size(), MaxInputImageBytes)
	}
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
		if err := validateSVGForRaster(data); err != nil {
			return failed(name, err)
		}
		svgEdge := min(cfg.MaxEdge, maxBoundedSVGEdge)
		pngData, err := svgToPNGContext(ctx, data, svgEdge)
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
		w, h, err := decodeWebPDimensions(data)
		if err != nil {
			return failed(name, err)
		}
		if len(data) > cfg.MaxBytes {
			return failed(name, fmt.Errorf("%w: %d bytes exceeds %d bytes", ErrImageTooLarge, len(data), cfg.MaxBytes))
		}
		return Result{Image: &llm.ImageData{
			MIME:   mime,
			Base64: base64.StdEncoding.EncodeToString(data),
			Width:  w,
			Height: h,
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
	return checkPixelBounds(ic.Width, ic.Height)
}

func checkPixelBounds(w, h int) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("%w: invalid dimensions %dx%d", ErrUnsupportedImage, w, h)
	}
	if int64(w) > MaxImagePixels/int64(h) {
		return fmt.Errorf("%w: %dx%d exceeds %d pixels", ErrImageTooManyPixels, w, h, MaxImagePixels)
	}
	return nil
}

// decodeWebPDimensions 解析 RIFF/WEBP 头（VP8 / VP8L / VP8X）并在接受前校验像素炸弹上限。
func decodeWebPDimensions(data []byte) (int, int, error) {
	if len(data) < 20 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, fmt.Errorf("%w: invalid webp header", ErrUnsupportedImage)
	}
	var w, h int
	switch chunk := string(data[12:16]); chunk {
	case "VP8 ":
		if len(data) < 30 || data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, fmt.Errorf("%w: invalid webp VP8 frame", ErrUnsupportedImage)
		}
		w = int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
		h = int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
	case "VP8L":
		if len(data) < 25 || data[20] != 0x2f {
			return 0, 0, fmt.Errorf("%w: invalid webp VP8L frame", ErrUnsupportedImage)
		}
		v := binary.LittleEndian.Uint32(data[21:25])
		w = int(v&0x3fff) + 1
		h = int((v>>14)&0x3fff) + 1
	case "VP8X":
		if len(data) < 30 {
			return 0, 0, fmt.Errorf("%w: invalid webp VP8X frame", ErrUnsupportedImage)
		}
		w = int(uint32(data[24])|uint32(data[25])<<8|uint32(data[26])<<16) + 1
		h = int(uint32(data[27])|uint32(data[28])<<8|uint32(data[29])<<16) + 1
	default:
		return 0, 0, fmt.Errorf("%w: unsupported webp chunk %q", ErrUnsupportedImage, chunk)
	}
	if err := checkPixelBounds(w, h); err != nil {
		return 0, 0, err
	}
	return w, h, nil
}

func validateSVGForRaster(data []byte) error {
	if len(data) > MaxSVGInputBytes {
		return fmt.Errorf("%w: SVG %d bytes exceeds %d bytes", ErrImageTooLarge, len(data), MaxSVGInputBytes)
	}
	head := string(data[:min(len(data), maxSVGHeaderScanBytes)])
	low := strings.ToLower(head)
	idx := strings.Index(low, "<svg")
	if idx < 0 {
		return fmt.Errorf("%w: missing <svg> root element", ErrUnsupportedImage)
	}
	tag := head[idx:]
	if end := strings.IndexByte(tag, '>'); end >= 0 {
		tag = tag[:end+1]
	}
	if w, okW := parseSVGAttrPixels(svgWidthRe, tag); okW {
		if h, okH := parseSVGAttrPixels(svgHeightRe, tag); okH {
			if w*h > float64(MaxImagePixels) {
				return fmt.Errorf("%w: SVG dimensions exceed %d pixels", ErrImageTooManyPixels, MaxImagePixels)
			}
		}
	}
	if m := svgViewBoxRe.FindStringSubmatch(tag); len(m) > 0 {
		raw := firstNonEmpty(m[1], m[2])
		fields := strings.Fields(strings.ReplaceAll(raw, ",", " "))
		if len(fields) == 4 {
			vw, errW := strconv.ParseFloat(fields[2], 64)
			vh, errH := strconv.ParseFloat(fields[3], 64)
			if errW == nil && errH == nil && vw > 0 && vh > 0 && vw*vh > float64(MaxImagePixels) {
				return fmt.Errorf("%w: SVG viewBox exceeds %d pixels", ErrImageTooManyPixels, MaxImagePixels)
			}
		}
	}
	return nil
}

func parseSVGAttrPixels(re *regexp.Regexp, tag string) (float64, bool) {
	m := re.FindStringSubmatch(tag)
	if len(m) == 0 {
		return 0, false
	}
	val := strings.TrimSpace(firstNonEmpty(m[1], m[2]))
	if val == "" || strings.HasSuffix(val, "%") {
		return 0, false
	}
	mult := 1.0
	for _, u := range []struct {
		suffix string
		scale  float64
	}{
		{"px", 1}, {"in", 96}, {"cm", 37.8}, {"mm", 3.78}, {"pt", 96.0 / 72.0}, {"pc", 16},
	} {
		if strings.HasSuffix(strings.ToLower(val), u.suffix) {
			val = strings.TrimSpace(val[:len(val)-len(u.suffix)])
			mult = u.scale
			break
		}
	}
	n, err := strconv.ParseFloat(val, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return 0, false
	}
	return n * mult, true
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

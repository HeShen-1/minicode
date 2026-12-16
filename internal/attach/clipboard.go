package attach

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultClipboardTimeout 限制单次剪贴板读取与图片解码的最大耗时，避免阻塞交互。
	DefaultClipboardTimeout = 3 * time.Second
	// MaxInputImageBytes 在解码前硬限制原始读取字节数（20 MiB），防止 OOM。
	MaxInputImageBytes = 20 << 20
	// MaxSVGInputBytes 限制待栅格化的原始 SVG 字节数（2 MiB）。
	MaxSVGInputBytes = 2 << 20
	// MaxImagePixels 在全量解码前经 DecodeConfig 拦截解压炸弹（64 MP）。
	MaxImagePixels   int64 = 64_000_000
	maxStderrBytes         = 1024
	commandWaitDelay       = 200 * time.Millisecond
)

var (
	ErrNoClipboardTool    = errors.New("no clipboard image tool available")
	ErrClipboardNoImage   = errors.New("clipboard contains no image")
	ErrImageTooLarge      = errors.New("image exceeds size limit")
	ErrImageTooManyPixels = errors.New("image exceeds pixel limit")
	ErrUnsupportedImage   = errors.New("unsupported or invalid image")
	ErrPathInvalid        = errors.New("invalid image file path")
)

var preferredImageMIMEs = []string{
	"image/png",
	"image/jpeg",
	"image/jpg",
	"image/webp",
	"image/gif",
}

type clipboardEnv struct {
	GOOS       string
	Getenv     func(string) string
	LookPath   func(string) (string, error)
	RunCommand func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func defaultClipboardEnv() clipboardEnv {
	return clipboardEnv{
		GOOS:       runtime.GOOS,
		Getenv:     os.Getenv,
		LookPath:   exec.LookPath,
		RunCommand: runBoundedCommand,
	}
}

func runBoundedCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return runBoundedCommandWithStdin(ctx, nil, name, args...)
}

func runBoundedCommandWithStdin(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, name, args...)
	configureProcessGroup(cmd)
	cmd.WaitDelay = commandWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return killProcessGroup(cmd.Process)
		}
		return nil
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	var (
		data, errOut []byte
		readErr      error
		wg           sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		data, readErr = io.ReadAll(io.LimitReader(stdout, MaxInputImageBytes+1))
	}()
	go func() {
		defer wg.Done()
		errOut, _ = io.ReadAll(io.LimitReader(stderr, maxStderrBytes))
		_, _ = io.Copy(io.Discard, stderr)
	}()
	readDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(readDone)
	}()

	select {
	case <-readDone:
	case <-cmdCtx.Done():
		// 进程组已在 cmd.Cancel 中被 SIGKILL；若仍有脱离进程组占着管道，在 WaitDelay 后强制关闭读端避免卡死。
		timer := time.NewTimer(commandWaitDelay)
		select {
		case <-readDone:
			timer.Stop()
		case <-timer.C:
			_ = stdout.Close()
			_ = stderr.Close()
			<-readDone
		}
	}

	if len(data) > MaxInputImageBytes {
		cancel()
		_ = stdout.Close()
		_ = stderr.Close()
		_ = cmd.Wait()
		return nil, fmt.Errorf("%w: input exceeds %d bytes", ErrImageTooLarge, MaxInputImageBytes)
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if readErr != nil {
		return nil, readErr
	}
	if waitErr != nil {
		if msg := strings.TrimSpace(string(errOut)); msg != "" {
			return nil, fmt.Errorf("%w: %s", waitErr, msg)
		}
		return nil, waitErr
	}
	return data, nil
}

// ReadClipboardImage 显式读取系统剪贴板中的图片，严格受限于超时、原始字节与解码像素上限。
func ReadClipboardImage(ctx context.Context, cfg Config) Result {
	return readClipboardImageWithEnv(ctx, cfg, defaultClipboardEnv())
}

func readClipboardImageWithEnv(ctx context.Context, cfg Config, env clipboardEnv) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	cCtx, cancel := context.WithTimeout(ctx, DefaultClipboardTimeout)
	defer cancel()

	data, name, err := readClipboardBytes(cCtx, env)
	if err != nil {
		return failed("clipboard", err)
	}
	return decodeImageBytes(cCtx, data, name, name, cfg)
}

func readClipboardBytes(ctx context.Context, env clipboardEnv) ([]byte, string, error) {
	switch env.GOOS {
	case "linux":
		return readLinuxClipboard(ctx, env)
	case "darwin":
		return readDarwinClipboard(ctx, env)
	default:
		return nil, "", ErrNoClipboardTool
	}
}

func readLinuxClipboard(ctx context.Context, env clipboardEnv) ([]byte, string, error) {
	hasWayland := env.Getenv("WAYLAND_DISPLAY") != ""
	hasX11 := env.Getenv("DISPLAY") != ""

	if hasWayland {
		if _, err := env.LookPath("wl-paste"); err == nil {
			typesOut, err := env.RunCommand(ctx, "wl-paste", "--list-types")
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, ErrImageTooLarge) {
					return nil, "", normalizeClipboardReadErr(ctx, err)
				}
				if hasX11 && isDisplayConnectErr(err) {
					return readX11Clipboard(ctx, env)
				}
				return nil, "", ErrClipboardNoImage
			}
			mime := pickImageMIME(string(typesOut))
			if mime == "" {
				return nil, "", ErrClipboardNoImage
			}
			data, err := env.RunCommand(ctx, "wl-paste", "--no-newline", "--type", mime)
			if err != nil {
				return nil, "", normalizeClipboardReadErr(ctx, err)
			}
			if len(data) == 0 {
				return nil, "", ErrClipboardNoImage
			}
			return data, clipboardNameForMIME(mime), nil
		}
	}

	if hasX11 {
		return readX11Clipboard(ctx, env)
	}
	return nil, "", ErrNoClipboardTool
}

func readX11Clipboard(ctx context.Context, env clipboardEnv) ([]byte, string, error) {
	if _, err := env.LookPath("xclip"); err != nil {
		return nil, "", ErrNoClipboardTool
	}
	targetsOut, err := env.RunCommand(ctx, "xclip", "-selection", "clipboard", "-t", "TARGETS", "-o")
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, ErrImageTooLarge) {
			return nil, "", normalizeClipboardReadErr(ctx, err)
		}
		return nil, "", ErrClipboardNoImage
	}
	mime := pickImageMIME(string(targetsOut))
	if mime == "" {
		return nil, "", ErrClipboardNoImage
	}
	data, err := env.RunCommand(ctx, "xclip", "-selection", "clipboard", "-t", mime, "-o")
	if err != nil {
		return nil, "", normalizeClipboardReadErr(ctx, err)
	}
	if len(data) == 0 {
		return nil, "", ErrClipboardNoImage
	}
	return data, clipboardNameForMIME(mime), nil
}

func readDarwinClipboard(ctx context.Context, env clipboardEnv) ([]byte, string, error) {
	if _, err := env.LookPath("pngpaste"); err == nil {
		data, err := env.RunCommand(ctx, "pngpaste", "-")
		if err != nil {
			return nil, "", normalizeClipboardReadErr(ctx, err)
		}
		if len(data) == 0 {
			return nil, "", ErrClipboardNoImage
		}
		return data, "clipboard.png", nil
	}
	if _, err := env.LookPath("osascript"); err == nil {
		for _, tc := range []struct {
			class string
			name  string
		}{
			{"PNGf", "clipboard.png"},
			{"JPEG", "clipboard.jpg"},
		} {
			out, err := env.RunCommand(ctx, "osascript", "-e", fmt.Sprintf("get the clipboard as «class %s»", tc.class))
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, ErrImageTooLarge) {
					return nil, "", normalizeClipboardReadErr(ctx, err)
				}
				continue
			}
			if data, ok := parseAppleScriptData(string(out), tc.class); ok && len(data) > 0 {
				return data, tc.name, nil
			}
		}
		return nil, "", ErrClipboardNoImage
	}
	return nil, "", ErrNoClipboardTool
}

func parseAppleScriptData(raw, class string) ([]byte, bool) {
	prefix := "«data " + class
	start := strings.Index(raw, prefix)
	if start < 0 {
		return nil, false
	}
	rest := raw[start+len(prefix):]
	end := strings.Index(rest, "»")
	if end < 0 {
		return nil, false
	}
	hexBody := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, rest[:end])
	if hexBody == "" {
		return nil, false
	}
	data, err := hex.DecodeString(hexBody)
	if err != nil {
		return nil, false
	}
	return data, true
}

func normalizeClipboardReadErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, ErrImageTooLarge) {
		return err
	}
	return ErrClipboardNoImage
}

func isDisplayConnectErr(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "connect") || strings.Contains(s, "display")
}

func pickImageMIME(raw string) string {
	avail := make(map[string]string)
	for _, line := range strings.Split(raw, "\n") {
		tok := strings.TrimSpace(line)
		if semi := strings.IndexByte(tok, ';'); semi >= 0 {
			tok = strings.TrimSpace(tok[:semi])
		}
		if tok == "" {
			continue
		}
		low := strings.ToLower(tok)
		if _, exists := avail[low]; !exists {
			avail[low] = tok
		}
	}
	for _, want := range preferredImageMIMEs {
		if orig, ok := avail[want]; ok {
			return orig
		}
	}
	return ""
}

func clipboardNameForMIME(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/jpeg", "image/jpg":
		return "clipboard.jpg"
	case "image/webp":
		return "clipboard.webp"
	case "image/gif":
		return "clipboard.gif"
	default:
		return "clipboard.png"
	}
}

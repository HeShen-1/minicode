package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/theme"
)

// #97:文本回退按请求提供的路径着色,不依赖权限模态仍挂起。
func TestDiffViewerTextFallback(t *testing.T) {
	const body = "+var beta = 2"
	spectrum := theme.Spectrum()
	for _, tc := range []struct {
		name        string
		th          theme.Theme
		path        string
		colored     bool
		lineNumbers bool
	}{
		{"Go", spectrum, "/tmp/a.go", true, true},
		{"unknown extension", spectrum, "/tmp/a.txt", false, true},
		{"plain", theme.Plain(), "/tmp/a.go", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTheme(t, tc.th)
			var buf bytes.Buffer
			scr := newScreenProfile(&buf, colorprofile.TrueColor)
			src, _ := newResizeAwareSrc(t, 80, 24)
			done := make(chan struct{})
			go func() {
				defer close(done)
				runDiffViewerText(scr, src, body, tc.path)
			}()
			defer src.EndOverlay()
			out := func() string {
				scr.mu.Lock()
				defer scr.mu.Unlock()
				return buf.String()
			}
			frame := waitUntil(t, "文本 diff 回退未打开", out, func(s string) bool {
				return strings.Contains(lastFrame(s), body)
			})
			lineNumbers := func(s string) bool {
				return strings.Contains(lastFrame(s), "1 │ "+body)
			}
			if got := lineNumbers(frame); got != tc.lineNumbers {
				t.Errorf("fallback line numbers = %t, want %t", got, tc.lineNumbers)
			}
			checkColor := func(s string) {
				t.Helper()
				for _, row := range strings.Split(s, "\x1b[E") {
					if !strings.Contains(lastFrame(row), body) {
						continue
					}
					row = strings.TrimPrefix(row, "\r\x1b[2K")
					if strings.Contains(row, spectrum.HighlightSyntax("var", "go")) != tc.colored {
						t.Errorf("unexpected Go keyword color in %q", row)
					}
					if tc.colored {
						after := lipgloss.NewStyle().Foreground(lipgloss.Color(tc.th.DiffAdd)).Render(" beta = 2")
						if !strings.Contains(row, after) {
							t.Errorf("missing diff foreground after Go keyword in %q", row)
						}
					}
					if tc.th.Name == "plain" && row != body {
						t.Errorf("plain fallback body = %q, want %q", row, body)
					}
					return
				}
				t.Errorf("fallback body missing in %q", s)
			}
			checkColor(frame)
			if tc.lineNumbers {
				src.dispatch([]inputEvent{{Kind: evEcho, Text: "z"}})
				frame = waitUntil(t, "z 应隐藏文本回退行号", out, func(s string) bool {
					return strings.Contains(lastFrame(s), body) && !lineNumbers(s)
				})
				// 只检查 z 后最后一帧,避免命中旧帧。
				checkColor(frame[strings.LastIndex(frame, "\x1b[H\x1b[2J"):])
			}

			src.dispatch([]inputEvent{{Kind: evEcho, Text: "q"}})
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("q 应退出 diff 查看器")
			}
		})
	}
}

package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
)

// 单一出口的 enter / frame / teardown 字节顺序与幂等(#37)。
func TestScreenByteOrderAndTeardown(t *testing.T) {
	var buf bytes.Buffer
	s := newScreenProfile(&buf, colorprofile.TrueColor)
	s.EnterAlt(2, 20)
	got := buf.String()
	if !strings.HasPrefix(got, "\x1b[?1049h\x1b[?25l\x1b[2J\x1b[H\x1b[2;20r") {
		t.Fatalf("enter 序列错: %q", got)
	}

	buf.Reset()
	s.BeginFrame()
	s.BeginFrame() // 嵌套:只发一次开帧
	fmt.Fprint(s.writer(), "line")
	s.EndFrame() // 内层 End:帧仍开着(深度 > 0)
	if got := buf.String(); got != frameBegin+"line" {
		t.Fatalf("内层 EndFrame 不该关帧:\n got %q\nwant %q", got, frameBegin+"line")
	}
	s.EndFrame() // 最外层 End:此时才关帧
	if want := frameBegin + "line" + frameEnd; buf.String() != want {
		t.Fatalf("帧序列错:\n got %q\nwant %q", buf.String(), want)
	}

	s.BeginFrame() // 退出时仍有未关帧
	buf.Reset()
	s.Teardown()
	want := frameEnd + scrollAll + "\x1b[?1049l" + "\x1b[?25h" // 上一帧未关:先补关帧
	if buf.String() != want {
		t.Fatalf("teardown 顺序错:\n got %q\nwant %q", buf.String(), want)
	}
}

// Teardown 收尾后重复调用零字节(正常退出 / Ctrl-C / 读循环 defer 都调它)。
func TestScreenTeardownIdempotent(t *testing.T) {
	var buf bytes.Buffer
	s := newScreenProfile(&buf, colorprofile.TrueColor)
	s.EnterAlt(2, 20)
	s.BeginFrame()
	s.EndFrame()
	buf.Reset()
	s.Teardown()
	first := buf.String()
	if !strings.HasSuffix(first, "\x1b[?1049l\x1b[?25h") {
		t.Fatalf("teardown 应复位滚动区再退 alt: %q", first)
	}
	if i, j := strings.Index(first, "\x1b[?25h"), strings.Index(first, scrollAll); i < 0 || i < j {
		t.Fatalf("显光标应在复位滚动区与退 alt 之后: %q", first)
	}
	buf.Reset()
	s.Teardown()
	if buf.Len() != 0 {
		t.Fatalf("重复 teardown 不该再写: %q", buf.String())
	}
}

// EnterAlt 幂等:重复调用不重复发序列。
func TestScreenEnterAltIdempotent(t *testing.T) {
	var buf bytes.Buffer
	s := newScreenProfile(&buf, colorprofile.TrueColor)
	s.EnterAlt(2, 20)
	buf.Reset()
	s.EnterAlt(2, 20)
	if buf.Len() != 0 {
		t.Fatalf("重复 enter 不该再写: %q", buf.String())
	}
}

// 非 TTY(buffer)探测为 NoTTY:SGR 被剥掉,plain 输出逐字节保持。
func TestScreenNoTTYStripsSGR(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf)
	fmt.Fprint(s.writer(), "\x1b[31mred\x1b[0m plain")
	if got := buf.String(); got != "red plain" {
		t.Fatalf("非 TTY 应剥色: %q", got)
	}
}

// ExitAlt 也必须复位滚动区(评审修复):DECSTBM 跨屏幕缓冲存续,
// 缩窗退 line-mode 后主屏不能带着 alt 里设的滚动区。
func TestScreenExitAltResetsScrollRegion(t *testing.T) {
	var buf bytes.Buffer
	s := newScreenProfile(&buf, colorprofile.TrueColor)
	s.EnterAlt(2, 20)
	buf.Reset()
	s.ExitAlt()
	want := "\x1b[r\x1b[?1049l\x1b[?25h"
	if buf.String() != want {
		t.Fatalf("ExitAlt 顺序错:\n got %q\nwant %q", buf.String(), want)
	}
	buf.Reset()
	s.ExitAlt() // 幂等
	if buf.Len() != 0 {
		t.Fatalf("重复 ExitAlt 应零字节, got %q", buf.String())
	}
}

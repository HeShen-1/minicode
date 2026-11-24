package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/charmbracelet/colorprofile"
)

// 光标消失回归(用户报告「输入时光标有时消失」):?25h 必须在离开 alt-screen
// 之后才发——DECTCEM 在 xterm 系终端跨屏保存,先显再 ?1049l 会把主屏的
// 隐藏态恢复回来。三条退 alt 路径逐条钉死顺序。
func TestShowCursorAfterLeavingAlt(t *testing.T) {
	newS := func() (*screen, *bytes.Buffer) {
		buf := &bytes.Buffer{}
		return newScreenProfile(buf, colorprofile.TrueColor), buf
	}

	// ExitAlt(缩窗退 line-mode / [ 灌回 scrollback 之前)。
	s, buf := newS()
	s.EnterAlt(2, 20)
	buf.Reset()
	s.ExitAlt()
	if got := buf.String(); got != "\x1b[r\x1b[?1049l\x1b[?25h" {
		t.Fatalf("ExitAlt 应先退 alt 再显光标: %q", got)
	}

	// Teardown。
	s, buf = newS()
	s.EnterAlt(2, 20)
	buf.Reset()
	s.Teardown()
	if got := buf.String(); got != scrollAll+"\x1b[?1049l\x1b[?25h" {
		t.Fatalf("Teardown 应先退 alt 再显光标: %q", got)
	}

	// EndFullscreen,line-mode 起点(外部 $EDITOR 也走它)。
	s, buf = newS()
	s.BeginFullscreen()
	buf.Reset()
	s.EndFullscreen()
	if got := buf.String(); got != "\x1b[?1049l\x1b[?25h" {
		t.Fatalf("EndFullscreen 应先退 alt 再显光标: %q", got)
	}
}

// 权限模态开着时窗口缩到 line-mode(alt 被置空),ClosePermission 仍必须发
// ?25h——原先在 alt==nil 时提前 return,光标就此消失。
func TestClosePermissionShowsCursorWithoutAlt(t *testing.T) {
	var out bytes.Buffer
	b := newInputBox(&out, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.trans = newTranscript(&out, b.alt.regionTop(), b.alt.regionBottom())
	b.th = theme.Spectrum()
	b.active = true
	if !b.OpenPermission(permission.Request{Tool: "edit_file", RelPath: "a.go"}, "需确认") {
		t.Fatal("模态应能打开")
	}
	if !strings.Contains(out.String(), "\x1b[?25l") {
		t.Fatalf("模态期间应隐藏光标: %q", out.String())
	}

	b.alt = nil // 改窗缩到 line-mode
	out.Reset()
	b.ClosePermission()
	if !strings.Contains(out.String(), "\x1b[?25h") {
		t.Fatalf("无 alt 时收模态也必须恢复光标: %q", out.String())
	}
}

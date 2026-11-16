package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/mini-agent/internal/permission"
)

// 状态行五项(#24):model | profile | 权限档位 | 会话累计 in/out tokens | turn n/N。
// 渲染是纯函数:state → string;测试用 ansi.Strip 剥掉 lipgloss 样式后比对纯文本。
func TestRenderStatusLineContent(t *testing.T) {
	st := statusState{
		Model:     "glm-5.3-flash",
		Profile:   "default",
		Mode:      permission.ModeWork,
		TokensIn:  120,
		TokensOut: 45,
		Turn:      3,
		MaxTurns:  20,
	}
	plain := ansi.Strip(renderStatusLine(st))
	want := "glm-5.3-flash | default | work | in 120 out 45 | turn 3/20"
	if plain != want {
		t.Fatalf("状态行五项:\n got %q\nwant %q", plain, want)
	}
}

// 启动时(零状态)也要有一行:turn 0/20,tokens 为 0。
func TestRenderStatusLineAtStartup(t *testing.T) {
	st := statusState{Model: "glm-5.3-flash", Profile: "default",
		Mode: permission.ModeDefault, MaxTurns: 20}
	plain := ansi.Strip(renderStatusLine(st))
	if !strings.HasSuffix(plain, "in 0 out 0 | turn 0/20") {
		t.Fatalf("启动态状态行: got %q", plain)
	}
	if plain != "glm-5.3-flash | default | default | in 0 out 0 | turn 0/20" {
		t.Fatalf("启动态完整行: got %q", plain)
	}
}

// lipgloss 暗色/暗淡样式:渲染输出必须携带 faint SGR(\x1b[2m);
// 打印时经 colorprofile.Writer 自动降级(非 TTY 无码),渲染层恒有样式。
func TestRenderStatusLineStyledDim(t *testing.T) {
	st := statusState{Model: "m", Profile: "p", Mode: permission.ModeYolo, MaxTurns: 20}
	if !strings.Contains(renderStatusLine(st), "\x1b[2m") {
		t.Fatal("状态行必须带暗淡样式(ANSI faint)")
	}
}

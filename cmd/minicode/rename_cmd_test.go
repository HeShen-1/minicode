package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

func newRenameState(t *testing.T, out *bytes.Buffer) *slashState {
	t.Helper()
	msgs := []llm.Message{}
	return &slashState{
		messages: &msgs, rec: sessions.New(t.TempDir()), meta: &sessions.Meta{},
		status: &statusbar.State{Mode: permission.ModeDefault, MaxTurns: 20},
		reads:  tools.NewReadTracker(), quit: new(bool), out: out,
	}
}

func TestRenameCommandValidation(t *testing.T) {
	var out bytes.Buffer
	st := newRenameState(t, &out)

	runSlash("/rename", st)
	if !strings.Contains(out.String(), "用法") {
		t.Fatalf("空参数应报用法: %q", out.String())
	}
	out.Reset()
	runSlash("/rename "+strings.Repeat("长", 41), st)
	if !strings.Contains(out.String(), "40") {
		t.Fatalf("超长应点名: %q", out.String())
	}
	out.Reset()
	runSlash("/rename 未开始会话", st)
	if !strings.Contains(out.String(), "尚未开始") {
		t.Fatalf("未开会话应提示: %q", out.String())
	}

	// 开一场会话后重命名:写 rename 事件,id 不变。
	st.rec.Open(sessions.Meta{Cwd: "/tmp/x", StartedAt: time.Now(), Profile: "default", Model: "glm"}, "首问")
	path := st.rec.Path()
	out.Reset()
	runSlash("/rename 我的项目", st)
	if !strings.Contains(out.String(), "我的项目") || st.rec.Path() != path {
		t.Fatalf("重命名应成功且 id 不变: %q", out.String())
	}
	st.rec.Close()
}

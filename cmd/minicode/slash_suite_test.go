package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/task"
	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// slash 套件(#31):/sessions /stats /resume /exit 在 REPL 内可用,
// 与 CLI 子命令同一条数据路径;未知参数本地报错,绝不进模型。

// 隔离环境:HOME(会话根)+ MINI_AGENT_DIR(项目/沙箱根)都指向临时目录;
// base 与之同源,会话 List 的项目过滤(slug(cwd))才能对上。
func slashSuiteEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	t.Setenv("HOME", t.TempDir())
	return dir
}

func newSlashSuiteState(t *testing.T, base string, messages *[]llm.Message, reads *tools.ReadTracker, quit *bool, out *bytes.Buffer) *slashState {
	t.Helper()
	return &slashState{
		messages: messages,
		rec:      sessions.New(t.TempDir()),
		meta:     &sessions.Meta{},
		model:    "glm-5.3-flash",
		status:   &statusbar.State{Mode: permission.ModeDefault, MaxTurns: 20},
		themes:   nil,
		base:     base,
		reads:    reads,
		quit:     quit,
		out:      out,
	}
}

// /sessions 与 /usage(原 /stats):空项目给指引而不是空屏;有会话时逐行可读。
func TestRunSlashSessionsAndStats(t *testing.T) {
	slashSuiteEnv(t)
	var out bytes.Buffer
	msgs := []llm.Message{}
	reads := tools.NewReadTracker()
	quit := false
	st := newSlashSuiteState(t, slashSuiteEnv(t), &msgs, reads, &quit, &out)

	if !runSlash("/sessions", st) || !runSlash("/usage", st) {
		t.Fatal("/sessions /usage 必须本地消化")
	}
	got := out.String()
	if !strings.Contains(got, "还没有历史会话") {
		t.Fatalf("空项目应给指引, got %q", got)
	}

	// 造一场真会话再列:/sessions 一行 = 时间 + id + 摘要
	out.Reset()
	rec := sessions.New(sessions.Dir())
	meta := sessions.Meta{Cwd: st.base, StartedAt: time.Now(), Profile: "default", Model: "glm-5.3-flash"}
	rec.Open(meta, "第一场:统计一下")
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "第一场:统计一下"}}})
	rec.Close()

	if !runSlash("/sessions", st) || !runSlash("/usage", st) {
		t.Fatal("再次执行必须本地消化")
	}
	got = out.String()
	if !strings.Contains(got, "第一场:统计一下") || !strings.Contains(got, "in ") {
		t.Fatalf("有会话时应列出并聚合, got %q", got)
	}
}

// /usage 参数校验(原 /stats,#33 改名):非正整数本地报错,不炸不吞。
func TestRunSlashStatsBadArg(t *testing.T) {
	slashSuiteEnv(t)
	var out bytes.Buffer
	msgs := []llm.Message{}
	st := newSlashSuiteState(t, slashSuiteEnv(t), &msgs, tools.NewReadTracker(), new(bool), &out)
	if !runSlash("/usage zero", st) {
		t.Fatal("本地消化")
	}
	if !strings.Contains(out.String(), "正整数") {
		t.Fatalf("参数错误必须点名, got %q", out.String())
	}
}

// /resume:无参列清单;有参就地重建对话(含过时提示),不重跑副作用;
// 计数保持现状不归零(与 /new 相区分)。
func TestRunSlashResumeRebuildsHistory(t *testing.T) {
	slashSuiteEnv(t)
	var out bytes.Buffer
	msgs := []llm.Message{}
	reads := tools.NewReadTracker()
	quit := false
	st := newSlashSuiteState(t, slashSuiteEnv(t), &msgs, reads, &quit, &out)

	rec := sessions.New(sessions.Dir())
	meta := sessions.Meta{Cwd: st.base, StartedAt: time.Now(), Profile: "default", Model: "glm-5.3-flash"}
	rec.Open(meta, "旧会话首问")
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "旧会话首问"}}})
	rec.Close()
	id := task.SessionID(rec.Path())

	if !runSlash("/resume", st) { // 无参:列出可选
		t.Fatal("本地消化")
	}
	if !strings.Contains(out.String(), "旧会话首问") {
		t.Fatalf("无参 /resume 应列出会话, got %q", out.String())
	}

	out.Reset()
	if !runSlash("/resume "+id, st) {
		t.Fatal("本地消化")
	}
	if len(msgs) == 0 {
		t.Fatal("有参 /resume 必须就地重建对话历史")
	}
	if !strings.Contains(out.String(), "副作用未重跑") {
		t.Fatalf("重建提示必须在场, got %q", out.String())
	}

	out.Reset()
	if !runSlash("/resume nope", st) {
		t.Fatal("本地消化")
	}
	if !strings.Contains(out.String(), "恢复会话") || !strings.Contains(out.String(), "nope") {
		t.Fatalf("未知 id 应报错点名, got %q", out.String())
	}
}

// /exit /quit:置位 quit,REPL 主循环据此退场;对话不受影响。
func TestRunSlashExitSetsQuit(t *testing.T) {
	slashSuiteEnv(t)
	var out bytes.Buffer
	msgs := []llm.Message{}
	quit := false
	st := newSlashSuiteState(t, slashSuiteEnv(t), &msgs, tools.NewReadTracker(), &quit, &out)
	if !runSlash("/exit", st) || !quit {
		t.Fatal("/exit 必须置位 quit")
	}
	quit = false
	if !runSlash("/quit", st) || !quit {
		t.Fatal("/quit 必须置位 quit")
	}
}

// /help 清单必须覆盖全家桶(发现入口靠它)。
func TestRunSlashHelpListsSuite(t *testing.T) {
	var out bytes.Buffer
	msgs := []llm.Message{}
	st := newSlashSuiteState(t, slashSuiteEnv(t), &msgs, tools.NewReadTracker(), new(bool), &out)
	runSlash("/help", st)
	for _, want := range []string{"/new", "/resume", "/sessions", "/status", "/usage", "/theme", "/help", "/exit"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("/help 缺 %s, got %q", want, out.String())
		}
	}
}

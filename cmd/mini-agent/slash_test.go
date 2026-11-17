package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/mini-agent/internal/config"
	"github.com/HeShen-1/mini-agent/internal/llm"
	"github.com/HeShen-1/mini-agent/internal/permission"
	"github.com/HeShen-1/mini-agent/internal/sessions"
)

// 捕获状态行:printStatus 走 statusOut 包级出口,测试换成一个 buffer,
// 结束还原(状态行要立即体现 /new 的归零,#25)。
func captureStatusLine(t *testing.T, buf *bytes.Buffer) {
	t.Helper()
	old := statusOut
	statusOut = buf
	t.Cleanup(func() { statusOut = old })
}

// /new(#25):真正开新会话 —— 清空对话历史、复位会话记录器(下一个问题落进
// 全新 JSONL)、元信息重新收集且模型同源、token/turn 归零;状态行立即体现。
func TestRunSlashNewStartsFreshSession(t *testing.T) {
	t.Setenv("MINI_AGENT_DIR", t.TempDir()) // CollectMeta 的 cwd 隔离
	var buf bytes.Buffer
	captureStatusLine(t, &buf)

	root := t.TempDir()
	rec := sessions.New(root)
	meta := sessions.Meta{Cwd: "/tmp/proj", StartedAt: time.Now().Add(-time.Minute),
		Profile: "default", Model: "old-model"}
	rec.Open(meta, "第一场会话")
	firstPath := rec.Path()
	if firstPath == "" {
		t.Fatal("前置:第一场会话必须已落盘")
	}

	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "历史"}}}}
	st := &slashState{
		messages: &msgs,
		rec:      rec,
		meta:     &meta,
		model:    "glm-5.3-flash",
		status: &statusState{Model: "glm-5.3-flash", Profile: "default",
			Mode: permission.ModeDefault, TokensIn: 900, TokensOut: 120, Turn: 5, MaxTurns: config.MaxTurns},
		out: &buf,
	}

	if !runSlash("/new", st) {
		t.Fatal("/new 必须本地消化,绝不发给模型")
	}
	if msgs != nil {
		t.Fatalf("对话历史必须清空, got %d 条", len(msgs))
	}
	if rec.Path() != "" {
		t.Fatalf("会话记录器必须复位(下一问开新文件), got %q", rec.Path())
	}
	if meta.Model != "glm-5.3-flash" {
		t.Fatalf("新会话元信息的模型必须与 provider 同源, got %q", meta.Model)
	}
	if !meta.StartedAt.After(time.Now().Add(-time.Minute)) {
		t.Fatalf("新会话 StartedAt 必须重新收集, got %v", meta.StartedAt)
	}
	if !strings.Contains(ansi.Strip(buf.String()), "in 0 out 0 | turn 0/20") {
		t.Fatalf("状态行必须立即归零, got %q", ansi.Strip(buf.String()))
	}

	// 模拟下一个问题:必须开出全新文件,且 session_meta 带新模型
	rec.Open(meta, "第二场会话")
	if rec.Path() == firstPath {
		t.Fatalf("下一问必须落进全新会话文件, got %q (旧 %q)", rec.Path(), firstPath)
	}
	evs := readSessionJSONL(t, rec.Path())
	if len(evs) != 1 || evs[0]["type"] != "session_meta" {
		t.Fatalf("新会话文件必须只有自己的 session_meta, got %d events", len(evs))
	}
	if evs[0]["model"] != "glm-5.3-flash" {
		t.Fatalf("session_meta 必须带同源模型, got %v", evs[0]["model"])
	}
}

// /help(#25):列出全部内置命令,并声明斜杠输入永不发给模型。
func TestRunSlashHelpListsBuiltins(t *testing.T) {
	var buf bytes.Buffer
	st := &slashState{out: &buf}
	if !runSlash("/help", st) {
		t.Fatal("/help 必须本地消化")
	}
	out := ansi.Strip(buf.String())
	for _, want := range []string{"/new", "/help", "不会发给模型"} {
		if !strings.Contains(out, want) {
			t.Fatalf("/help 必须列出内置命令 %q:\n%s", want, out)
		}
	}
}

// 未知 /xxx(#25):明确本地报错并点名命令,绝不转发给模型。
func TestRunSlashUnknownCommandStaysLocal(t *testing.T) {
	var buf bytes.Buffer
	st := &slashState{out: &buf}
	if !runSlash("/deploy", st) {
		t.Fatal("未知 /xxx 也必须本地消化,绝不发给模型")
	}
	out := ansi.Strip(buf.String())
	if !strings.Contains(out, "/deploy") {
		t.Fatalf("报错必须点名未知命令, got %q", out)
	}
	if !strings.Contains(out, "/help") {
		t.Fatalf("报错必须指路 /help, got %q", out)
	}
}

// readSessionJSONL 测试helper:逐行解开会话 JSONL 供断言(与 sessions 包的
// readLines 同思路,但 cmd 包不想依赖它的测试内部件)。
func readSessionJSONL(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("%s: line is not valid JSON: %v", path, err)
		}
		out = append(out, m)
	}
	return out
}

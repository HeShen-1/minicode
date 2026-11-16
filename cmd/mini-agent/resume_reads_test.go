package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/permission"
	"github.com/HeShen-1/mini-agent/internal/sessions"
	"github.com/HeShen-1/mini-agent/internal/tools"
)

// --resume 后 read-before-edit 依然生效(#20 验收):原会话 read_file 过的
// 文件,从事件流重放出的已读状态喂回登记簿;resume 后不做任何活读也能
// 直接 edit_file。这就是"状态来自会话事件流(事件重放后仍生效)"的全链路。
func TestFeedReadsInheritsReadStateAcrossResume(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	base := filepath.Join(root, "proj")
	if err := os.MkdirAll(filepath.Join(base, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "notes", "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".mini-agent", "sessions", sessions.ProjectSlug(base))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	id := "20261116-100000_resume-reads"
	stream := strings.Join([]string{
		`{"type":"session_meta","cwd":"` + base + `","started_at":"2026-11-16T10:00:00+08:00","profile":"default","model":"m"}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c1","name":"read_file","input":{"path":"notes/a.txt"}}]}}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c2","name":"write_file","input":{"path":"notes/other.txt"}}]}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}

	reads := tools.NewReadTracker()
	feedReads(reads, base, id)

	// edit_file 不做任何活读,直接成功 = 已读状态跨 resume 生效
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	out, isErr := tools.NewEditFile(base, gate, reads).Run(context.Background(), map[string]any{
		"path": "notes/a.txt", "old_string": "hello", "new_string": "hi",
	})
	if isErr {
		t.Fatalf("resume 继承的已读状态应放行 edit_file, got isErr=%v out=%q", isErr, out)
	}
	if data, _ := os.ReadFile(filepath.Join(base, "notes", "a.txt")); string(data) != "hi\n" {
		t.Fatalf("替换应落盘, got %q", data)
	}

	// write_file 的调用不算读过;坏 id 静默跳过,不打断 resume
	if reads.Seen(filepath.Join(base, "notes", "other.txt")) {
		t.Fatalf("write_file 不产生已读状态")
	}
	feedReads(reads, base, "no-such-session") // 不 panic 即可
}

// REPL 注册表:edit_file 在册,read_file 是喂簿版(活会话的已读来源)。
func TestRegistryHasEditFile(t *testing.T) {
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := tools.NewReadTracker()
	reg := newToolRegistry(".", gate, reads)
	if _, ok := reg.Get("edit_file"); !ok {
		t.Fatalf("REPL 注册表应包含 edit_file")
	}
	tk, _ := reg.Get("read_file")
	if tk.Action != permission.ActionRead {
		t.Fatalf("read_file 动作声明不应变, got %q", tk.Action)
	}
}

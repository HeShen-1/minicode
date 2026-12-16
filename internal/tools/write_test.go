package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/permission"
)

func TestWriteFileOKAndConfinement(t *testing.T) {
	dir := t.TempDir()
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	tk := NewWriteFile(dir, gate)

	out, isErr := tk.Run(context.Background(), map[string]any{
		"path": "sub/ok.txt", "content": "hello",
	})
	if isErr || out == "" {
		t.Fatalf("want ok write, got isErr=%v out=%q", isErr, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "sub", "ok.txt"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("file content mismatch: %v %q", err, data)
	}

	for name, path := range map[string]string{
		"绝对路径": "/tmp/evil.txt",
		"上跳":   "../evil.txt",
	} {
		out, isErr := tk.Run(context.Background(), map[string]any{"path": path, "content": "x"})
		if !isErr || !strings.Contains(out, "路径越界") {
			t.Errorf("%s: want 越界拒绝, got isErr=%v out=%q", name, isErr, out)
		}
	}
}

// plan 档一切写直接拒(is_error 回传,错误文本指路);protect_paths 命中同拒。
func TestWriteFilePermissionDeny(t *testing.T) {
	dir := t.TempDir()
	planGate := permission.NewGate(permission.ModePlan, permission.Rules{}, nil, nil)
	out, isErr := NewWriteFile(dir, planGate).Run(context.Background(), map[string]any{
		"path": "x.txt", "content": "x",
	})
	if !isErr || !strings.Contains(out, "权限拒绝") {
		t.Fatalf("plan 档写应权限拒绝, got isErr=%v out=%q", isErr, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "x.txt")); !os.IsNotExist(err) {
		t.Fatalf("plan 档拒绝后不应落盘")
	}

	protectGate := permission.NewGate(permission.ModeYolo, permission.Rules{ProtectPaths: []string{".git/**"}}, nil, nil)
	out, isErr = NewWriteFile(dir, protectGate).Run(context.Background(), map[string]any{
		"path": ".git/config", "content": "x",
	})
	if !isErr || !strings.Contains(out, "protect_paths") {
		t.Fatalf("yolo 档 protect_paths 命中也必须拒, got isErr=%v out=%q", isErr, out)
	}
}

// Ask 流:人工批准才落盘,拒绝则返回普通结果(非错误)。
func TestWriteFileAskFlow(t *testing.T) {
	dir := t.TempDir()
	asker := func(permission.Request, string) (bool, bool) { return true, false }
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, asker, nil)
	// default 档写文件本就自动放行,这里用 protect 邻界场景造不出 Ask——
	// Ask 流的门内逻辑由 permission 包单测覆盖;此处保证批准路径不崩即可。
	out, isErr := NewWriteFile(dir, gate).Run(context.Background(), map[string]any{
		"path": "ok.txt", "content": "x",
	})
	if isErr || !strings.Contains(out, "已写入") {
		t.Fatalf("want ok write, got isErr=%v out=%q", isErr, out)
	}
}

// 问询请求要携带变更前后原文(#50 全屏查看器,评审修复):折叠 Diff 恢复不出
// 行号,查看器必须能从原文重渲染。未知档位 fail-safe 走 Ask,正好捕获请求。
func TestWriteEditAskCarriesOriginals(t *testing.T) {
	dir := t.TempDir()
	var got *permission.Request
	asker := func(req permission.Request, _ string) (bool, bool) {
		got = &req
		return false, false // 拒绝:不落盘,只验请求
	}
	gate := permission.NewGate(permission.Mode("bogus"), permission.Rules{}, asker, nil)

	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("old body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _ = NewWriteFile(dir, gate).Run(context.Background(), map[string]any{
		"path": "a.txt", "content": "new body\n",
	}); got == nil || got.Tool != "write_file" {
		t.Fatalf("应捕获 write_file 请求, got %+v", got)
	} else {
		if got.OldText != "old body\n" || got.NewText != "new body\n" {
			t.Fatalf("write_file 应带原文, got old=%q new=%q", got.OldText, got.NewText)
		}
		if got.Diff == "" || !strings.Contains(got.Diff, "+new body") {
			t.Fatalf("展示 Diff 照旧, got %q", got.Diff)
		}
	}

	got = nil
	if err := os.WriteFile(filepath.Join(dir, "e.txt"), []byte("x=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reads := NewReadTracker()
	if _, isErr := NewReadFileTracked(dir, gate, reads).Run(context.Background(),
		map[string]any{"path": "e.txt"}); isErr {
		t.Fatal("前置 read_file 失败")
	}
	if _, _ = NewEditFile(dir, gate, reads).Run(context.Background(), map[string]any{
		"path": "e.txt", "old_string": "x=1", "new_string": "x=2",
	}); got == nil || got.Tool != "edit_file" {
		t.Fatalf("应捕获 edit_file 请求, got %+v", got)
	} else if got.OldText != "x=1\n" || got.NewText != "x=2\n" {
		t.Fatalf("edit_file 应带原文, got old=%q new=%q", got.OldText, got.NewText)
	}
}

func TestRunCommandDeniedAndApproved(t *testing.T) {
	dir := t.TempDir()
	never := func(permission.Request, string) (bool, bool) { return false, false }
	denied := NewRunCommand(dir, permission.NewGate(permission.ModeDefault, permission.Rules{}, never, nil))
	out, isErr := denied.Run(context.Background(), map[string]any{"command": "echo hi"})
	if isErr || !strings.Contains(out, "用户拒绝") {
		t.Fatalf("want deny-as-info, got isErr=%v out=%q", isErr, out)
	}

	always := func(permission.Request, string) (bool, bool) { return true, false }
	approved := NewRunCommand(dir, permission.NewGate(permission.ModeDefault, permission.Rules{}, always, nil))
	out, isErr = approved.Run(context.Background(), map[string]any{"command": "echo hi"})
	if isErr || !strings.Contains(out, "hi") || !strings.Contains(out, "[exit 0]") {
		t.Fatalf("want executed output, got isErr=%v out=%q", isErr, out)
	}
}

// 权限拒绝(is_error)与人工拒绝(普通结果)要分得开:plan 档命令直接拒;
// yolo 档黑名单恒问,人工拒绝后是普通结果。
func TestRunCommandPermissionLayers(t *testing.T) {
	dir := t.TempDir()
	planGate := permission.NewGate(permission.ModePlan, permission.Rules{}, nil, nil)
	out, isErr := NewRunCommand(dir, planGate).Run(context.Background(), map[string]any{"command": "go test ./..."})
	if !isErr || !strings.Contains(out, "权限拒绝") {
		t.Fatalf("plan 档非只读命令应权限拒绝, got isErr=%v out=%q", isErr, out)
	}

	never := func(permission.Request, string) (bool, bool) { return false, false }
	yoloGate := permission.NewGate(permission.ModeYolo, permission.Rules{}, never, nil)
	out, isErr = NewRunCommand(dir, yoloGate).Run(context.Background(), map[string]any{"command": "rm -rf /"})
	if isErr || !strings.Contains(out, "用户拒绝") {
		t.Fatalf("yolo 黑名单恒问,人工拒绝是普通结果, got isErr=%v out=%q", isErr, out)
	}

	// work 档白名单内自动放行,不问人
	asked := false
	workGate := permission.NewGate(permission.ModeWork, permission.Rules{AllowCommands: []string{"echo"}}, func(permission.Request, string) (bool, bool) {
		asked = true
		return false, false
	}, nil)
	out, isErr = NewRunCommand(dir, workGate).Run(context.Background(), map[string]any{"command": "echo whitelist"})
	if isErr || !strings.Contains(out, "whitelist") || asked {
		t.Fatalf("work 白名单应自动放行不问人, got isErr=%v out=%q asked=%v", isErr, out, asked)
	}
}

// 文件编辑批准仅本会话:Gate 级语义在 permission 包测过;这里钉死
// deny 文案对模型是可执行的下一步(说明怎么解除)。
func TestWriteDenyMessageIsActionable(t *testing.T) {
	dir := t.TempDir()
	gate := permission.NewGate(permission.ModePlan, permission.Rules{}, nil, nil)
	out, _ := NewWriteFile(dir, gate).Run(context.Background(), map[string]any{"path": "x", "content": "x"})
	for _, want := range []string{"plan 档只读", "权限档位"} {
		if !strings.Contains(out, want) {
			t.Fatalf("拒绝文案应包含 %q, got %q", want, out)
		}
	}
}

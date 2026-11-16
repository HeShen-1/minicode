package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteFileOKAndConfinement(t *testing.T) {
	dir := t.TempDir()
	tk := NewWriteFile(dir)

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

func TestRunCommandDeniedAndApproved(t *testing.T) {
	dir := t.TempDir()
	denied := NewRunCommand(dir, func() bool { return false })
	out, isErr := denied.Run(context.Background(), map[string]any{"command": "ls"})
	if isErr || !strings.Contains(out, "用户拒绝") {
		t.Fatalf("want deny-as-info, got isErr=%v out=%q", isErr, out)
	}

	approved := NewRunCommand(dir, func() bool { return true })
	out, isErr = approved.Run(context.Background(), map[string]any{"command": "echo hi"})
	if isErr || !strings.Contains(out, "hi") || !strings.Contains(out, "[exit 0]") {
		t.Fatalf("want executed output, got isErr=%v out=%q", isErr, out)
	}
}

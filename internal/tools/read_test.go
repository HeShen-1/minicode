package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/permission"
)

func newTestReadFile(t *testing.T) Tool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("第一行\n第二行\n第三行\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	return NewReadFile(dir, gate)
}

func TestReadFileOK(t *testing.T) {
	tk := newTestReadFile(t)
	out, isErr := tk.Run(context.Background(), map[string]any{"path": "sample.txt"})
	if isErr || !strings.Contains(out, "第一行") {
		t.Fatalf("want ok read, got isErr=%v out=%q", isErr, out)
	}
}

func TestReadFileConfinement(t *testing.T) {
	tk := newTestReadFile(t)
	for name, path := range map[string]string{
		"绝对路径": "/etc/passwd",
		"上跳":   "../secret.txt",
	} {
		out, isErr := tk.Run(context.Background(), map[string]any{"path": path})
		if !isErr || !strings.Contains(out, "路径越界") {
			t.Errorf("%s: want 越界拒绝, got isErr=%v out=%q", name, isErr, out)
		}
	}
}

func TestReadFileMissing(t *testing.T) {
	tk := newTestReadFile(t)
	out, isErr := tk.Run(context.Background(), map[string]any{"path": "no-such.txt"})
	if !isErr || !strings.Contains(out, "错误") {
		t.Fatalf("want missing-file error, got isErr=%v out=%q", isErr, out)
	}
}

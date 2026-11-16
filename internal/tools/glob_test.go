package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/permission"
)

// writeTree 在 dir 下按相对路径建一批文件(测试夹具,read/write 测试同款 temp-dir 先例)。
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func newTestGlob(t *testing.T, files map[string]string) Tool {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	return NewGlob(dir, gate)
}

func TestGlobRecursiveMatch(t *testing.T) {
	tk := newTestGlob(t, map[string]string{
		"a.go":          "package main\n",
		"sub/b.go":      "package sub\n",
		"sub/deep/c.go": "package deep\n",
		"note.txt":      "hello\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "**/*.go"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	for _, want := range []string{"a.go", "sub/b.go", "sub/deep/c.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %s in output, got %q", want, out)
		}
	}
	if strings.Contains(out, "note.txt") {
		t.Errorf("note.txt should not match, got %q", out)
	}
	if got := strings.Count(out, "\n") + 1; got != 3 {
		t.Errorf("want 3 lines, got %d: %q", got, out)
	}
}

func TestGlobNoMatch(t *testing.T) {
	tk := newTestGlob(t, map[string]string{"note.txt": "hello\n"})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "**/*.go"})
	if isErr {
		t.Fatalf("empty result is not an error, got: %s", out)
	}
	if !strings.Contains(out, "无匹配") {
		t.Errorf("want 无匹配 notice, got %q", out)
	}
}

package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func newTestGlob(t *testing.T, files map[string]string) (Tool, string) {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	return NewGlob(dir, gate), dir
}

func TestGlobRecursiveMatch(t *testing.T) {
	tk, _ := newTestGlob(t, map[string]string{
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
	tk, _ := newTestGlob(t, map[string]string{"note.txt": "hello\n"})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "**/*.go"})
	if isErr {
		t.Fatalf("empty result is not an error, got: %s", out)
	}
	if !strings.Contains(out, "无匹配") {
		t.Errorf("want 无匹配 notice, got %q", out)
	}
}

func TestGlobMtimeSort(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"old.txt": "old\n",
		"new.txt": "new\n",
		"mid.txt": "mid\n",
	})
	base, _ := filepath.Abs(dir)
	// 人为设定 mtime:old 最旧,mid 居中,new 最新(排序必须新→旧)
	stamp := map[string]time.Time{
		"old.txt": time.Unix(1000, 0),
		"mid.txt": time.Unix(2000, 0),
		"new.txt": time.Unix(3000, 0),
	}
	for name, ts := range stamp {
		if err := os.Chtimes(filepath.Join(base, name), ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	tk := NewGlob(base, gate)
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "*.txt"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	want := "new.txt\nmid.txt\nold.txt"
	if strings.TrimSpace(out) != want {
		t.Errorf("want mtime-desc order %q, got %q", want, out)
	}
}

func TestGlobCapTruncation(t *testing.T) {
	files := make(map[string]string)
	for i := 0; i < 150; i++ {
		files[fmt.Sprintf("f%03d.txt", i)] = "x\n"
	}
	tk, dir := newTestGlob(t, files)
	// map 写入顺序随机,文件系统 mtime 粒度不可靠:显式钉死 mtime,
	// f149 最新、f000 最旧,"保留最新 100 个"才有确定答案
	for i := 0; i < 150; i++ {
		ts := time.Unix(int64(1000+i), 0)
		if err := os.Chtimes(filepath.Join(dir, fmt.Sprintf("f%03d.txt", i)), ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "*.txt"})
	if isErr {
		t.Fatalf("cap hit is not an error, got: %s", out)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != globMaxResults+1 {
		t.Fatalf("want %d lines (100 hits + marker), got %d", globMaxResults+1, len(lines))
	}
	if !strings.Contains(lines[len(lines)-1], "已截断") {
		t.Errorf("want truncation marker as final line, got %q", lines[len(lines)-1])
	}
	// 保留的是最新的 100 个:f150(最新)..f051,f000..f050 被砍
	if !strings.Contains(out, "f149.txt") || strings.Contains(out, "f049.txt") {
		t.Errorf("want newest 100 kept, out=%q", out[:200])
	}
}

func TestGlobPathScope(t *testing.T) {
	tk, _ := newTestGlob(t, map[string]string{
		"top.txt":     "t\n",
		"src/a.go":    "package a\n",
		"src/deep.go": "package deep\n",
		"docs/b.md":   "b\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "**/*.go", "path": "src"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	if !strings.Contains(out, "src/a.go") || !strings.Contains(out, "src/deep.go") {
		t.Errorf("want scoped hits, got %q", out)
	}
	if strings.Contains(out, "docs/b.md") || strings.Contains(out, "top.txt") {
		t.Errorf("path scope leaked other dirs, got %q", out)
	}
}

func TestGlobConfinement(t *testing.T) {
	tk, _ := newTestGlob(t, map[string]string{"a.txt": "a\n"})
	for name, scope := range map[string]string{
		"绝对路径": "/etc",
		"上跳":   "../",
	} {
		out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "**/*", "path": scope})
		if !isErr || !strings.Contains(out, "路径越界") {
			t.Errorf("%s: want 越界拒绝, got isErr=%v out=%q", name, isErr, out)
		}
	}
}

func TestGlobErrors(t *testing.T) {
	tk, _ := newTestGlob(t, map[string]string{"a.txt": "a\n"})
	if out, isErr := tk.Run(context.Background(), map[string]any{}); !isErr || !strings.Contains(out, "pattern") {
		t.Errorf("missing pattern: want error naming pattern, got isErr=%v out=%q", isErr, out)
	}
	if out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "*", "path": "no-such-dir"}); !isErr || !strings.Contains(out, "错误") {
		t.Errorf("missing scope dir: want error, got isErr=%v out=%q", isErr, out)
	}
}

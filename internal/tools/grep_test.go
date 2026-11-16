package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/permission"
)

func newTestGrep(t *testing.T, files map[string]string) (Tool, string) {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	return NewGrep(dir, gate), dir
}

func TestGrepFilesWithMatches(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{
		"a.go":     "package a\nfunc Hello() {}\n",
		"sub/b.go": "package sub\nfunc Hello() {}\nfunc Bye() {}\n",
		"note.txt": "Hello world\n",
		"plain.md": "no match here\n",
		"sub/c.go": "nothing\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	// 默认 files_with_matches:每文件一行、去重,内容不出现
	if len(lines) != 3 {
		t.Fatalf("want 3 file lines, got %d: %q", len(lines), out)
	}
	for _, want := range []string{"a.go", "sub/b.go", "note.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %s listed, got %q", want, out)
		}
	}
	if strings.Contains(out, "func") {
		t.Errorf("files_with_matches must not leak line content, got %q", out)
	}
}

func TestGrepNoMatch(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{"a.go": "package a\n"})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "zzz-not-there"})
	if isErr {
		t.Fatalf("empty result is not an error, got: %s", out)
	}
	if !strings.Contains(out, "无匹配") {
		t.Errorf("want 无匹配 notice, got %q", out)
	}
}

func TestGrepInvalidRegex(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{"a.go": "package a\n"})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "[unclosed"})
	if !isErr || !strings.Contains(out, "正则") {
		t.Errorf("want invalid-regex error, got isErr=%v out=%q", isErr, out)
	}
}

func TestGrepContentMode(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{
		"a.go":     "package a\nfunc Hello() {}\nfunc HelloAgain() {}\n",
		"sub/b.go": "package sub\n// Hello\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello", "mode": "content"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	for _, want := range []string{"a.go:2:func Hello() {}", "a.go:3:func HelloAgain() {}", "sub/b.go:2:// Hello"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in content output, got %q", want, out)
		}
	}
}

func TestGrepContentModeRegex(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{
		"a.go": "x := 1\ny := 2\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "^y .*2$", "mode": "content"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	if !strings.Contains(out, "a.go:2:y := 2") || strings.Contains(out, "x := 1") {
		t.Errorf("want only line 2 (regex anchored), got %q", out)
	}
}

func TestGrepCountMode(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{
		"a.go":     "Hello\nHello\nHello\n",
		"sub/b.go": "Hello\n",
		"plain.md": "nothing\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello", "mode": "count"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	if !strings.Contains(out, "a.go:3") {
		t.Errorf("want per-file count a.go:3, got %q", out)
	}
	if !strings.Contains(out, "sub/b.go:1") {
		t.Errorf("want per-file count sub/b.go:1, got %q", out)
	}
	if !strings.Contains(out, "总计 4 处") {
		t.Errorf("want grand total 4, got %q", out)
	}
	if strings.Contains(out, "plain.md") {
		t.Errorf("files without matches must not appear, got %q", out)
	}
}

func TestGrepHeadLimitFiles(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{
		"a.go": "Hello\n",
		"b.go": "Hello\n",
		"c.go": "Hello\n",
		"d.go": "Hello\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello", "head_limit": float64(2)})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 2 file lines + marker, got %d: %q", len(lines), out)
	}
	if !strings.Contains(lines[2], "已截断") {
		t.Errorf("want truncation marker as final line, got %q", lines[2])
	}
}

func TestGrepHeadLimitContent(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{
		"a.go": "Hello\nHello\nHello\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello", "mode": "content", "head_limit": float64(2)})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 2 content lines + marker, got %d: %q", len(lines), out)
	}
	if !strings.Contains(lines[0], "a.go:1:") || !strings.Contains(lines[1], "a.go:2:") {
		t.Errorf("want first two lines kept, got %q", out)
	}
	if !strings.Contains(lines[2], "已截断") || !strings.Contains(lines[2], "行") {
		t.Errorf("content marker must say lines were cut, got %q", lines[2])
	}
}

func TestGrepGitignore(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{
		".gitignore":        "log.txt\nnode_modules/\n*.tmp\n",
		"a.go":              "Hello\n",
		"log.txt":           "Hello\n",
		"node_modules/x.js": "Hello\n",
		"cache.tmp":         "Hello\n",
		"sub/.gitignore":    "*.gen.go\n",
		"sub/b.gen.go":      "Hello\n",
		"sub/keep.go":       "Hello\n",
		".git/HEAD":         "Hello\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	for _, want := range []string{"a.go", "sub/keep.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %s listed, got %q", want, out)
		}
	}
	for _, banned := range []string{"log.txt", "node_modules", "cache.tmp", "b.gen.go", ".git"} {
		if strings.Contains(out, banned) {
			t.Errorf("ignored/hidden %s must not be listed, got %q", banned, out)
		}
	}
}

// 锚定规则带通配符(Review #5):/build/*.log 这类锚定模式必须走同一个
// glob 匹配器,锚定语义(相对 .gitignore 所在目录)不变——* 不跨段,
// 别处的同名文件不受影响。
func TestGrepGitignoreAnchoredWildcard(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{
		".gitignore":      "/build/*.log\n/dist\n",
		"build/a.log":     "Hello\n",
		"build/keep.txt":  "Hello\n",
		"build/sub/b.log": "Hello\n", // * 不跨段:子目录的 .log 不在规则内
		"src/a.log":       "Hello\n", // 锚定:别处的同名文件不受影响
		"dist/x.go":       "Hello\n", // 锚定目录:整棵忽略(既有行为对照)
		"node/dist/y.go":  "Hello\n", // 锚定:别处的 dist 不受影响
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	for _, want := range []string{"build/keep.txt", "build/sub/b.log", "src/a.log", "node/dist/y.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %s listed, got %q", want, out)
		}
	}
	for _, banned := range []string{"build/a.log", "dist/x.go"} {
		if strings.Contains(out, banned) {
			t.Errorf("anchored-ignored %s must not be listed, got %q", banned, out)
		}
	}
}

func TestGrepGitignoreNegation(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{
		".gitignore":    "*.log\n!important.log\n",
		"drop.log":      "Hello\n",
		"important.log": "Hello\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	if !strings.Contains(out, "important.log") {
		t.Errorf("negated rule must re-include file, got %q", out)
	}
	if strings.Contains(out, "drop.log") {
		t.Errorf("ignored file must stay out, got %q", out)
	}
}

func TestGrepExplicitIgnoredFile(t *testing.T) {
	// rg 同款:直接点名被忽略的文件仍可搜
	tk, _ := newTestGrep(t, map[string]string{
		".gitignore": "*.log\n",
		"x.log":      "Hello\n",
	})
	out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello", "path": "x.log"})
	if isErr {
		t.Fatalf("want ok, got error: %s", out)
	}
	if !strings.Contains(out, "x.log:1:Hello") {
		t.Errorf("explicit file search must bypass ignore rules, got %q", out)
	}
}

func TestGrepConfinement(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{"a.go": "Hello\n"})
	for name, scope := range map[string]string{
		"绝对路径": "/etc",
		"上跳":   "../",
	} {
		out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "Hello", "path": scope})
		if !isErr || !strings.Contains(out, "路径越界") {
			t.Errorf("%s: want 越界拒绝, got isErr=%v out=%q", name, isErr, out)
		}
	}
}

func TestGrepErrors(t *testing.T) {
	tk, _ := newTestGrep(t, map[string]string{"a.go": "Hello\n"})
	if out, isErr := tk.Run(context.Background(), map[string]any{}); !isErr || !strings.Contains(out, "pattern") {
		t.Errorf("missing pattern: want error naming pattern, got isErr=%v out=%q", isErr, out)
	}
	if out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "x", "path": "no-such"}); !isErr || !strings.Contains(out, "错误") {
		t.Errorf("missing scope: want error, got isErr=%v out=%q", isErr, out)
	}
	if out, isErr := tk.Run(context.Background(), map[string]any{"pattern": "x", "mode": "bogus"}); !isErr || !strings.Contains(out, "mode") {
		t.Errorf("unknown mode: want error naming mode, got isErr=%v out=%q", isErr, out)
	}
}

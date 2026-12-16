package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
)

func TestRegistryCancelBeforeDispatchAndRichFallback(t *testing.T) {
	for _, early := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		if early {
			cancel()
		}
		rich := false
		reg := NewRegistry(Tool{Name: "test", RunRich: func(context.Context, map[string]any) ([]llm.Block, bool) { rich = true; cancel(); return nil, false }, Run: func(context.Context, map[string]any) (string, bool) { t.Fatal("ran after cancel"); return "", false }})
		out, bad := reg.RunBlocks(ctx, "test", nil)
		cancel()
		if !bad || !strings.Contains(out[0].Text, "取消") || rich == early {
			t.Fatal(out, rich)
		}
		if _, bad := reg.Run(ctx, "test", nil); !bad {
			t.Fatal("Run ignored cancellation")
		}
	}
}

func TestAncestorAndSwapConfinement(t *testing.T) {
	for _, op := range []string{"read", "write"} {
		for _, swap := range []bool{false, true} {
			base, outside := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(outside, "x"), []byte("secret"), 0600); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(base, "link")
			redirect := func() {
				if err := os.Symlink(outside, link); err != nil {
					t.Fatal(err)
				}
			}
			g := fixedGate()
			if swap {
				if err := os.Mkdir(link, 0700); err != nil {
					t.Fatal(err)
				}
				g.SetAudit(func(permission.PermissionAudit) {
					if err := os.Remove(link); err != nil {
						t.Fatal(err)
					}
					redirect()
				})
			} else {
				redirect()
			}
			tool, path := NewReadFile(base, g), "link/x"
			if op == "write" {
				tool, path = NewWriteFile(base, g), "link/new/x"
			}
			got, bad := tool.Run(t.Context(), map[string]any{"path": path, "content": "x"})
			if !bad || strings.Contains(got, "secret") {
				t.Fatal(op, swap, got)
			}
			if _, err := os.Stat(filepath.Join(outside, "new")); !os.IsNotExist(err) {
				t.Fatal("created directory outside workspace")
			}
		}
	}
}

func TestAtomicEditRejectsStaleReadAndApprovalRace(t *testing.T) {
	for _, when := range []string{"before", "during", "cancel"} {
		base := t.TempDir()
		path := filepath.Join(base, "f")
		put := func(body string) {
			if err := os.WriteFile(path, []byte(body), 0750); err != nil {
				t.Fatal(err)
			}
		}
		put("old")
		ctx, cancel := context.WithCancel(t.Context())
		tracker := NewReadTracker()
		g := fixedGate()
		if _, bad := NewReadFileTracked(base, g, tracker).Run(ctx, map[string]any{"path": "f"}); bad {
			t.Fatal("read failed")
		}
		switch when {
		case "before":
			put("old external")
		case "during":
			g.SetAudit(func(permission.PermissionAudit) { put("old external") })
		case "cancel":
			g.SetAudit(func(permission.PermissionAudit) { cancel() })
		}
		out, bad := NewEditFile(base, g, tracker).Run(ctx, map[string]any{"path": "f", "old_string": "old", "new_string": "new"})
		cancel()
		if !bad || when != "cancel" && !strings.Contains(out, "read_file") {
			t.Fatal(when, out)
		}
		want := "old external"
		if when == "cancel" {
			want = "old"
		}
		data, err := os.ReadFile(path)
		entries, _ := os.ReadDir(base)
		if err != nil || string(data) != want || len(entries) != 1 {
			t.Fatal(when, string(data), entries, err)
		}
	}
}

func TestWriteCanceledBeforeMkdirAndModePreserved(t *testing.T) {
	base := t.TempDir()
	g := fixedGate()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g.SetAudit(func(permission.PermissionAudit) { cancel() })
	write := NewWriteFile(base, g)
	if _, bad := write.Run(ctx, map[string]any{"path": "new/file", "content": "x"}); !bad {
		t.Fatal("cancelled write")
	}
	if _, err := os.Stat(filepath.Join(base, "new")); !os.IsNotExist(err) {
		t.Fatal("directory leaked")
	}
	path := filepath.Join(base, "script")
	if err := os.WriteFile(path, []byte("a"), 0700); err != nil {
		t.Fatal(err)
	}
	g.SetAudit(nil)
	if s, bad := write.Run(t.Context(), map[string]any{"path": "script", "content": "b"}); bad {
		t.Fatal(s)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0700 {
		t.Fatal(info, err)
	}
}

func TestBoundedPageResumption(t *testing.T) {
	base := t.TempDir()
	read := NewReadFile(base, fixedGate())
	put := func(s string) {
		if err := os.WriteFile(filepath.Join(base, "f"), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	page := func(offset, skip int) string {
		s, bad := read.Run(t.Context(), map[string]any{"path": "f", "offset": offset, "byte_offset": skip})
		if bad || !utf8.ValidString(s) || strings.Contains(s, "\r") {
			t.Fatal(s)
		}
		return s
	}
	long := strings.Repeat("界", 3000)
	put("first\r\n" + long + "\r\nlast\r\n")
	if s := page(1, 0); !strings.HasPrefix(s, "first\n[共 3 行,已读 1-1;继续读:offset=2]") {
		t.Fatal(s)
	}
	var rebuilt string
	for len(rebuilt) < len(long) {
		s := page(2, len(rebuilt))
		part, _, _ := strings.Cut(s, "\n")
		if part == "" {
			t.Fatal("no progress")
		}
		rebuilt += part
		if len(rebuilt) < len(long) && !strings.Contains(s, fmt.Sprintf("offset=2 byte_offset=%d", len(rebuilt))) {
			t.Fatal("wrong byte offset")
		}
	}
	if rebuilt != long || !strings.HasPrefix(page(3, 0), "last\n") {
		t.Fatal("lost text")
	}
	put(strings.Repeat("x\n", 500000))
	if s := page(1, 0); !strings.Contains(s, "已读 1-45;继续读:offset=46") || strings.Contains(s, "共 ") {
		t.Fatal(s)
	}
	put("x\x00y")
	if s, bad := read.Run(t.Context(), map[string]any{"path": "f"}); !bad || !strings.Contains(s, "二进制") {
		t.Fatal(s)
	}
}

func TestSymlinkedWorkspaceRoot(t *testing.T) {
	dir := t.TempDir()
	real, link, outside := filepath.Join(dir, "real_ws"), filepath.Join(dir, "link_ws"), t.TempDir()
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(real, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "f"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	reads := NewReadTracker()
	gate := fixedGate()
	write, read, edit := NewWriteFile(link, gate), NewReadFileTracked(link, gate, reads), NewEditFile(link, gate, reads)
	rel := "nested/f"
	if out, bad := write.Run(t.Context(), map[string]any{"path": rel, "content": "old"}); bad {
		t.Fatal(out)
	}
	if out, bad := read.Run(t.Context(), map[string]any{"path": filepath.Join(link, rel)}); bad || out != "old" {
		t.Fatal(out)
	}
	if out, bad := edit.Run(t.Context(), map[string]any{"path": rel, "old_string": "old", "new_string": "new"}); bad {
		t.Fatal(out)
	}
	if data, err := os.ReadFile(filepath.Join(real, rel)); err != nil || string(data) != "new" {
		t.Fatal(string(data), err)
	}
	canonical, err := filepath.EvalSymlinks(filepath.Join(real, rel))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveIn(link, rel); err != nil || got != canonical || !reads.Seen(got) {
		t.Fatal(got, err)
	}
	for _, tool := range []Tool{read, write, edit} {
		for _, path := range []string{"escape/f", "escape/missing/f", "../other"} {
			if out, bad := tool.Run(t.Context(), map[string]any{"path": path, "content": "bad", "old_string": "secret", "new_string": "bad"}); !bad || !strings.Contains(out, "越界") {
				t.Errorf("%s %s: %s", tool.Name, path, out)
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(outside, "f")); err != nil || string(data) != "secret" {
		t.Fatal(string(data), err)
	}
	if _, err := os.Stat(filepath.Join(outside, "missing")); !os.IsNotExist(err) {
		t.Fatal("created outside directory")
	}
	// 工具构造后，即使工作区别名重新指向别处，也不能把读写移到新目标。
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if out, bad := read.Run(t.Context(), map[string]any{"path": rel}); bad || out != "new" {
		t.Fatal(out)
	}
	if out, bad := write.Run(t.Context(), map[string]any{"path": filepath.Join(link, "f"), "content": "bad"}); !bad || !strings.Contains(out, "越界") {
		t.Fatal(out)
	}
}

func TestWorkspaceRootMissingOrBroken(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(link, "future")
	tool := NewWriteFile(base, fixedGate())
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	if out, bad := tool.Run(t.Context(), map[string]any{"path": "file", "content": "ok"}); bad {
		t.Fatal(out)
	}
	broken := filepath.Join(dir, "cycle")
	if err := os.Symlink(broken, broken); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveIn(broken, "file"); err == nil {
		t.Fatal("workspace symlink loop must fail closed")
	}
}

func TestResolveTargetRejectsIncompatibleRoots(t *testing.T) {
	// 绝对目标与相对根无法计算 Rel，不能拿空路径继续走权限和文件操作。
	if _, _, err := resolveTarget("relative", t.TempDir()); err == nil || !strings.Contains(err.Error(), "相对路径") {
		t.Fatal(err)
	}
}

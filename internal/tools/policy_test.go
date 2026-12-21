package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/permission"
)

// TestEnforcePolicyOnRootBidirectionalMismatch 回归 P1-2：
// raw 与 resolved 任一侧命中受保护目标且两侧不一致时（双向），必须一律拒绝。
func TestEnforcePolicyOnRootBidirectionalMismatch(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "AGENTS.md"), []byte("# ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "important.go"), []byte("package keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	pol := &WriteTargetPolicy{RelPath: "AGENTS.md", ForbidSymlink: true}

	// 方向 1：raw="AGENTS.md"，但解析结果为其他路径 "important.go"（如符号链接在 resolve 后被恢复）。
	if applies, _, err := enforcePolicyOnRoot(root, base, "AGENTS.md", "important.go", pol, true); !applies || err == nil {
		t.Fatalf("raw=AGENTS.md resolved=important.go must be rejected: applies=%v err=%v", applies, err)
	}

	// 方向 2：raw="alias.md"，解析结果为 "AGENTS.md"（经符号链接别名访问受保护目标）。
	if applies, _, err := enforcePolicyOnRoot(root, base, "alias.md", "AGENTS.md", pol, true); !applies || err == nil {
		t.Fatalf("raw=alias.md resolved=AGENTS.md must be rejected: applies=%v err=%v", applies, err)
	}

	// 正向对照：两侧一致且 Lstat 为普通文件时允许通过（ForbidExist=false）。
	if applies, info, err := enforcePolicyOnRoot(root, base, "./AGENTS.md", "AGENTS.md", pol, true); !applies || err != nil || info == nil {
		t.Fatalf("consistent regular AGENTS.md should pass: applies=%v info=%v err=%v", applies, info, err)
	}
}

// TestReadFileEnforcesForbidSymlinkPolicy 回归 P1-1：
// 携带 WriteTargetPolicy(ForbidSymlink=true) 时，read_file 禁止跟随 AGENTS.md -> secret.txt 或 alias.md -> AGENTS.md。
func TestReadFileEnforcesForbidSymlinkPolicy(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "secret.txt"), []byte("SECRET_PAYLOAD_7711\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("secret.txt", filepath.Join(base, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}

	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	readTool := NewReadFile(base, gate)
	ctx := WithWriteTargetPolicy(context.Background(), &WriteTargetPolicy{
		RelPath:       "AGENTS.md",
		ForbidExist:   true,
		ForbidSymlink: true,
	})

	out, failed := readTool.Run(ctx, map[string]any{"path": "AGENTS.md"})
	if !failed || strings.Contains(out, "SECRET_PAYLOAD_7711") {
		t.Fatalf("read_file followed symlink AGENTS.md: failed=%v out=%q", failed, out)
	}

	// 改为普通 AGENTS.md + 别名符号链接 alias.md -> AGENTS.md：直接读普通文件成功，经别名读被拒。
	if err := os.Remove(filepath.Join(base, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "AGENTS.md"), []byte("# Legit Agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", filepath.Join(base, "alias.md")); err != nil {
		t.Fatal(err)
	}
	if out, failed := readTool.Run(ctx, map[string]any{"path": "AGENTS.md"}); failed || !strings.Contains(out, "Legit Agents") {
		t.Fatalf("read_file on regular AGENTS.md failed: failed=%v out=%q", failed, out)
	}
	if out, failed := readTool.Run(ctx, map[string]any{"path": "alias.md"}); !failed || strings.Contains(out, "Legit Agents") {
		t.Fatalf("read_file via symlink alias.md -> AGENTS.md must fail: failed=%v out=%q", failed, out)
	}
}

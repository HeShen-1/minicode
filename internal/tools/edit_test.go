package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/permission"
)

// edit_file 主路径(#20):读过的文件 + 唯一命中的 old_string → 精准替换。
// 判定看磁盘上的文件内容与返回文案,不看内部实现。
func TestEditFileUniqueHitReplaces(t *testing.T) {
	dir := t.TempDir()
	src := "func a() {}\nfunc b() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "code.txt"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := NewReadTracker()
	if _, isErr := NewReadFileTracked(dir, gate, reads).Run(context.Background(),
		map[string]any{"path": "code.txt"}); isErr {
		t.Fatalf("前置 read_file 失败")
	}

	out, isErr := NewEditFile(dir, gate, reads).Run(context.Background(), map[string]any{
		"path": "code.txt", "old_string": "func b() {}", "new_string": "func b(n int) {}",
	})
	if isErr {
		t.Fatalf("唯一命中应成功替换, got isErr=%v out=%q", isErr, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "code.txt"))
	if err != nil || string(data) != "func a() {}\nfunc b(n int) {}\n" {
		t.Fatalf("磁盘内容应只动命中处, got err=%v content=%q", err, data)
	}
	if !strings.Contains(out, "已编辑") {
		t.Fatalf("成功文案应确认编辑, got %q", out)
	}
}

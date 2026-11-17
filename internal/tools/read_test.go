package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/permission"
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

// 分页(#30):offset/limit 窗口读取 + 下一步指引;夹具 300 行,窗口 45 行,
// 脚注行必须完整落在 50 行截断窗内(history.Truncate 不吃掉指引)。
func TestReadFilePagination(t *testing.T) {
	base := t.TempDir()
	full := strings.Repeat("填充内容\n", 300)
	if err := os.WriteFile(filepath.Join(base, "big.txt"), []byte(full), 0o600); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	tf := NewReadFile(base, gate)

	t.Run("默认窗口与指引", func(t *testing.T) {
		out, _ := tf.Run(context.Background(), map[string]any{"path": "big.txt"})
		lines := strings.Split(out, "\n")
		if len(lines) != 46 { // 45 内容行 + 1 指引
			t.Fatalf("默认应读 45 行 + 指引, got %d 行", len(lines))
		}
		if !strings.Contains(out, "共 300 行") || !strings.Contains(out, "offset=46") {
			t.Fatalf("指引缺失: %q", lines[len(lines)-1])
		}
	})
	t.Run("offset 翻页", func(t *testing.T) {
		out, _ := tf.Run(context.Background(), map[string]any{"path": "big.txt", "offset": 46})
		if !strings.Contains(out, "offset=91") || strings.Contains(out, "offset=46\n") {
			t.Fatalf("第二页指引错: %q", out)
		}
	})
	t.Run("offset 越界给可执行指引", func(t *testing.T) {
		out, isErr := tf.Run(context.Background(), map[string]any{"path": "big.txt", "offset": 999})
		if !isErr || !strings.Contains(out, "共 300 行") {
			t.Fatalf("越界应报错并给总行数, got %q", out)
		}
	})
	t.Run("limit 收敛到 45", func(t *testing.T) {
		out, _ := tf.Run(context.Background(), map[string]any{"path": "big.txt", "limit": 200})
		if n := strings.Count(out, "填充内容"); n != 45 {
			t.Fatalf("limit>45 应收敛, got %d 行", n)
		}
	})
	t.Run("小文件整读无指引", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(base, "small.txt"), []byte("一行\n两行\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, isErr := tf.Run(context.Background(), map[string]any{"path": "small.txt"})
		if isErr || strings.Contains(out, "offset=") || !strings.Contains(out, "两行") {
			t.Fatalf("小文件应整读无指引, got %q", out)
		}
	})
}

package sessions

import (
	"os"
	"path/filepath"
	"testing"
)

// 改名迁移(2026-11-17):首次以 minicode 运行时,~/.mini-agent 自动并入
// ~/.minicode,历史会话不丢;新目录已存在时绝不动旧目录。
func TestDirMigratesLegacyStorage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	legacy := filepath.Join(home, ".mini-agent", "sessions")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(legacy, "20261116-185842_hi.jsonl")
	if err := os.WriteFile(old, []byte("{\"type\":\"session_meta\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := Dir()
	want := filepath.Join(home, ".minicode", "sessions")
	if got != want {
		t.Fatalf("Dir = %q, 要 %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(want, "20261116-185842_hi.jsonl")); err != nil {
		t.Fatalf("旧会话文件应随目录迁移: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".mini-agent")); !os.IsNotExist(err) {
		t.Fatalf("旧目录应已不存在: %v", err)
	}
}

// 新目录已存在 → 旧目录原样保留(不合并、不覆盖)。
func TestDirKeepsLegacyWhenNewExists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	for _, name := range []string{".minicode", ".mini-agent"} {
		if err := os.MkdirAll(filepath.Join(home, name, "sessions"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".mini-agent", "sessions", "old.jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := Dir(); got != filepath.Join(home, ".minicode", "sessions") {
		t.Fatalf("Dir = %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".mini-agent", "sessions", "old.jsonl")); err != nil {
		t.Fatalf("并存时旧目录不得被动: %v", err)
	}
}

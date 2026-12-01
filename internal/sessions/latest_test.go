package sessions

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
)

// 「上次」= 本项目最新一个会话文件的头;排除当前文件;只认本项目的 slug 目录。
func TestLatestPicksNewestExcludingCurrent(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-latest"
	q := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "怎么解析 JSON 文件?"}}}
	old := writeSessionAt(t, root, cwd, "怎么解析 JSON 文件?", time.Date(2026, 11, 16, 15, 30, 45, 0, fixedTZ), q)
	mid := writeSessionAt(t, root, cwd, "第二个问题", time.Date(2026, 11, 16, 16, 0, 0, 0, fixedTZ), llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "第二个问题的真值摘要"}}})
	newest := writeSessionAt(t, root, cwd, "第三个问题", time.Date(2026, 11, 16, 16, 5, 0, 0, fixedTZ), llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "第三个问题"}}})
	writeSessionAt(t, root, "/home/river/work/other-project", "别家项目", time.Date(2026, 11, 17, 0, 0, 0, 0, fixedTZ))
	writeSessionAt(t, root, cwd, "notes", time.Date(2026, 11, 10, 0, 0, 0, 0, fixedTZ))
	junk := filepath.Join(root, ProjectSlug(cwd), "notes.txt")
	if err := os.WriteFile(junk, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ProjectSlug(cwd))

	got, ok := LatestSession(root, cwd, "")
	if !ok || got.ID+".jsonl" != newest || got.Summary != "第三个问题" {
		t.Fatalf("最新 = %+v ok=%v, want %s", got, ok, newest)
	}
	got, ok = LatestSession(root, cwd, filepath.Join(dir, newest))
	if !ok || got.ID+".jsonl" != mid || got.Summary != "第二个问题的真值摘要" {
		t.Fatalf("排除当前文件后 = %+v ok=%v, want %s", got, ok, mid)
	}
	// 排除的不是最新那个:结果不变。
	got, ok = LatestSession(root, cwd, filepath.Join(dir, old))
	if !ok || got.ID+".jsonl" != newest {
		t.Fatalf("排除旧的 = %+v ok=%v", got, ok)
	}
	if _, ok := LatestSession(root, "/home/river/work/never-started", ""); ok {
		t.Fatal("项目无会话 = false")
	}
	if _, ok := LatestSession(t.TempDir(), cwd, ""); ok {
		t.Fatal("根目录里没有项目目录 = false")
	}
	if _, ok := LatestSession("", cwd, ""); ok {
		t.Fatal("root 空 = false")
	}
}

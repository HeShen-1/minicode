package sessions

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
)

func TestRenameEventListAndPreview(t *testing.T) {
	root := t.TempDir()
	cwd := "/tmp/rename-proj"
	rec := New(root)
	meta := Meta{Cwd: cwd, StartedAt: time.Now(), Profile: "default", Model: "glm"}
	rec.Open(meta, "原始首问摘要")
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "原始首问摘要"}}})
	id := strings.TrimSuffix(filepath.Base(rec.Path()), ".jsonl")
	rec.Rename("长项目会话名")
	rec.Close()

	rows, err := List(root, cwd)
	if err != nil || len(rows) != 1 {
		t.Fatalf("want 1 row, got %d err=%v", len(rows), err)
	}
	if rows[0].Name != "长项目会话名" || rows[0].Summary != "原始首问摘要" {
		t.Fatalf("rename 不应覆盖首问摘要: %+v", rows[0])
	}

	pv := Preview(root, cwd, id)
	if len(pv) < 4 || !strings.Contains(pv[0], "长项目会话名") || !strings.Contains(pv[1], "原始首问摘要") {
		t.Fatalf("预览应名称优先、首问次行: %q", pv)
	}

	// 过滤也能命中新名。
	got := Filter(rows, "长项目会话名")
	if len(got) != 1 {
		t.Fatalf("按新名过滤应命中: %+v", got)
	}
}

func TestRenameDoesNotChangeID(t *testing.T) {
	root := t.TempDir()
	cwd := "/tmp/rename-proj-2"
	rec := New(root)
	meta := Meta{Cwd: cwd, StartedAt: time.Now(), Profile: "default", Model: "glm"}
	rec.Open(meta, "首问")
	path := rec.Path()
	id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	rec.Rename("新名")
	rec.Close()
	if rec.Path() != path {
		t.Fatalf("rename 不改文件名: %q vs %q", rec.Path(), path)
	}
	if _, err := ResolvePath(root, cwd, id); err != nil {
		t.Fatalf("旧 id 仍须可解析: %v", err)
	}
}

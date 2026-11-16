package sessions

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HeShen-1/mini-agent/internal/llm"
)

// writeSessionAt 与 writeSession 同源,但允许指定 started_at:列表排序要有可分辨的新旧。
func writeSessionAt(t *testing.T, root, cwd, question string, startedAt time.Time, msgs ...llm.Message) string {
	t.Helper()
	rec := New(root)
	rec.Open(Meta{Cwd: cwd, StartedAt: startedAt, Profile: "default", Model: "glm-5.3-flash"}, question)
	for _, m := range msgs {
		rec.Message(m)
	}
	rec.Close()
	if rec.Path() == "" {
		t.Fatal("recorder did not open a session file")
	}
	return filepath.Base(rec.Path())
}

// 列表 = 本项目的会话,新 → 旧;行内容以文件内 session_meta + 首条 user 文本为准,
// 不信任文件名(文件名摘要被消毒过,时间戳也只有秒级)。
func TestListNewestFirstWithTruthfulColumns(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	q := func(text string) llm.Message {
		return llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: text}}}
	}
	old := writeSessionAt(t, root, cwd, "怎么解析 JSON 文件?", time.Date(2026, 11, 16, 15, 30, 45, 0, fixedTZ), q("怎么解析 JSON 文件?"))
	newest := writeSessionAt(t, root, cwd, "跨项目会话怎么列出", time.Date(2026, 11, 16, 16, 0, 0, 0, fixedTZ), q("评测脚本怎么跑?"))
	writeSessionAt(t, root, "/home/river/work/other-project", "别家项目的会话", ts)
	junk := filepath.Join(root, ProjectSlug(cwd), "notes.txt")
	if err := os.WriteFile(junk, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	rows, err := List(root, cwd)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("want 2 rows (other project + non-jsonl excluded), got %d: %+v", len(rows), rows)
	}
	if rows[0].ID != trimJSONL(newest) || rows[1].ID != trimJSONL(old) {
		t.Fatalf("rows must be newest first: got %v then %v", rows[0].ID, rows[1].ID)
	}
	if !rows[0].StartedAt.Equal(time.Date(2026, 11, 16, 16, 0, 0, 0, fixedTZ)) {
		t.Fatalf("started_at must come from session_meta, got %v", rows[0].StartedAt)
	}
	if rows[0].Summary != "评测脚本怎么跑?" {
		t.Fatalf("summary must be the truthful first question, got %q", rows[0].Summary)
	}
	if rows[1].Summary != "怎么解析 JSON 文件?" {
		t.Fatalf("summary must be the truthful first question, got %q", rows[1].Summary)
	}
}

// 头部损坏/缺失的文件仍列出:时间戳与摘要回落到文件名,列表永不因一个坏文件而失败。
func TestListFallsBackWhenHeadUnreadable(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/other-proj"
	dir := filepath.Join(root, ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "20261115-101010_垃圾会话.jsonl"), []byte("不是 JSON\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rows, err := List(root, cwd)
	if err != nil {
		t.Fatalf("List must not fail on a corrupt head: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("want 1 row, got %d", len(rows))
	}
	if rows[0].ID != "20261115-101010_垃圾会话" {
		t.Fatalf("row id = %q", rows[0].ID)
	}
	if !rows[0].StartedAt.Equal(time.Date(2026, 11, 15, 10, 10, 10, 0, time.Local)) {
		t.Fatalf("fallback timestamp from filename, got %v", rows[0].StartedAt)
	}
	if rows[0].Summary != "垃圾会话" {
		t.Fatalf("fallback summary from filename, got %q", rows[0].Summary)
	}
}

func TestListNoSessionsYet(t *testing.T) {
	rows, err := List(t.TempDir(), "/home/river/work/proj-x")
	if err != nil {
		t.Fatalf("empty project must not error: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("want 0 rows, got %d", len(rows))
	}
}

// root 为空(HOME 不可用)时读路径静默降级,绝不把相对路径当会话目录扫。
func TestListDisabledRootIsEmpty(t *testing.T) {
	rows, err := List("", "/home/river/work/proj-x")
	if err != nil {
		t.Fatalf("disabled root must not error: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("disabled root must give 0 rows, got %d", len(rows))
	}
}

func trimJSONL(name string) string {
	return filepath.Base(name[:len(name)-len(".jsonl")])
}

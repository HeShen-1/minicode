package sessions

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
)

func TestForkCopiesEventsExactly(t *testing.T) {
	root := t.TempDir()
	cwd := "/home/river/work/Golang/minicode"
	rec := New(root)
	started := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	rec.Open(Meta{Cwd: cwd, StartedAt: started, Profile: "default", Model: "m"}, "第一问是什么")
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "第一问是什么"}}})
	rec.TurnStart(1)
	rec.TurnEnd(1, llm.Usage{Input: 10, Output: 2})
	srcPath := rec.Path()
	before := readLines(t, srcPath)

	newID, err := rec.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	newPath := rec.Path()
	if newPath == srcPath {
		t.Fatal("分叉应切到新文件")
	}
	if !strings.Contains(newID, "-fork-") {
		t.Fatalf("新 id 应含 fork 标记: %q", newID)
	}
	after := readLines(t, newPath)
	if !reflect.DeepEqual(before, after) { // 逐事件一致
		t.Fatalf("事件流复制不一致:\n before=%v\n after=%v", before, after)
	}
	// 旧文件原样保留
	if got := readLines(t, srcPath); !reflect.DeepEqual(got, before) {
		t.Fatal("原会话不该被修改")
	}
	// 分叉后继续写:两边都可独立重放
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "分叉后新问"}}})
	msgs, err := Replay(mustOpen(t, newPath))
	if err != nil || len(msgs) != 2 {
		t.Fatalf("分叉重放不对: len=%d err=%v", len(msgs), err)
	}
	rows, err := List(root, cwd)
	if err != nil || len(rows) != 2 {
		t.Fatalf("列表应含原会话与分叉: %d err=%v", len(rows), err)
	}
}

func mustOpen(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestLatestAndFilter(t *testing.T) {
	root := t.TempDir()
	cwd := "/tmp/proj"
	dir := filepath.Join(root, ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, question string) {
		data := `{"type":"session_meta","ts":"2026-11-20T00:00:00Z","cwd":"/tmp/proj","started_at":"2026-11-20T00:00:00Z","profile":"default","model":"m"}` + "\n" +
			`{"type":"message","ts":"2026-11-20T00:00:01Z","message":{"role":"user","blocks":[{"type":"text","text":"` + question + `"}]}}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("20261120-100000_alpha.jsonl", "alpha 问题")
	write("20261120-110000_beta.jsonl", "beta 问题")
	if got := Latest(root, cwd); got != "20261120-110000_beta" {
		t.Fatalf("Latest 应取最近: %q", got)
	}
	rows, _ := List(root, cwd)
	if got := Filter(rows, "alp"); len(got) != 1 || got[0].ID != "20261120-100000_alpha" {
		t.Fatalf("前缀/fuzzy 过滤不对: %+v", got)
	}
	prev := Preview(root, cwd, rows[0].ID)
	if len(prev) != 3 || !strings.Contains(prev[0], "首问") {
		t.Fatalf("预览应 3 行: %q", prev)
	}
}

// 评审修复:Preview 尊重 rewind 标记——undo 之后预览不得显示已撤销的问题
// 与虚高的轮数(与 Replay 同款回退)。
func TestPreviewRewindAware(t *testing.T) {
	root := t.TempDir()
	cwd := "/tmp/proj"
	dir := filepath.Join(root, ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"session_meta","ts":"2026-11-20T00:00:00Z","cwd":"/tmp/proj","started_at":"2026-11-20T00:00:00Z","profile":"default","model":"m"}` + "\n" +
		`{"type":"message","ts":"2026-11-20T00:00:01Z","message":{"role":"user","blocks":[{"type":"text","text":"q1"}]}}` + "\n" +
		`{"type":"message","ts":"2026-11-20T00:00:02Z","message":{"role":"assistant","blocks":[{"type":"text","text":"a1"}]}}` + "\n" +
		`{"type":"turn_end","ts":"2026-11-20T00:00:03Z","turn":1,"usage":{"input":10,"output":2}}` + "\n" +
		`{"type":"message","ts":"2026-11-20T00:00:04Z","message":{"role":"user","blocks":[{"type":"text","text":"q2-撤销我"}]}}` + "\n" +
		`{"type":"message","ts":"2026-11-20T00:00:05Z","message":{"role":"assistant","blocks":[{"type":"text","text":"a2-撤销我"}]}}` + "\n" +
		`{"type":"turn_end","ts":"2026-11-20T00:00:06Z","turn":2,"usage":{"input":20,"output":5}}` + "\n" +
		`{"type":"rewind","ts":"2026-11-20T00:00:07Z","rewind_keep":2,"rewind_turns":1,"rewind_in":10,"rewind_out":2}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "20261120-120000_undo.jsonl"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := Preview(root, cwd, "20261120-120000_undo")
	if len(prev) != 3 {
		t.Fatalf("预览应 3 行: %q", prev)
	}
	joined := strings.Join(prev, "\n")
	if strings.Contains(joined, "撤销我") {
		t.Fatalf("被撤销的问题不得出现在预览: %q", joined)
	}
	if !strings.Contains(prev[1], "q1") || !strings.Contains(prev[1], "a1") {
		t.Fatalf("近问应回到 q1/a1: %q", prev[1])
	}
	if !strings.Contains(prev[2], "轮数 1") {
		t.Fatalf("轮数应回退到 1: %q", prev[2])
	}
}

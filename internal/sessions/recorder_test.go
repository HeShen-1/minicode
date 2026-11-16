package sessions

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fixedTZ 固定时区:文件名与 started_at 断言不随机器时区漂移。
var fixedTZ = time.FixedZone("CST", 8*3600)

func readLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("line is not valid JSON: %v\n%s", err, sc.Text())
		}
		out = append(out, m)
	}
	return out
}

func TestOpenWritesSessionMeta(t *testing.T) {
	root := t.TempDir()
	rec := New(root)
	meta := Meta{
		Cwd:       "/home/river/work/Python/mini-agent",
		GitBranch: "worktree-agent-a88433f1cb5cb7d14",
		StartedAt: time.Date(2026, 11, 16, 15, 30, 45, 0, fixedTZ),
		Profile:   "careful",
		Model:     "glm-5.3-flash",
	}
	rec.Open(meta, "怎么解析 JSON 文件?")

	wantPath := filepath.Join(root, "home-river-work-python-mini-agent", "20261116-153045_怎么解析-JSON-文件.jsonl")
	if rec.Path() != wantPath {
		t.Fatalf("session file at wrong path: got %q want %q", rec.Path(), wantPath)
	}
	lines := readLines(t, wantPath)
	if len(lines) != 1 {
		t.Fatalf("want exactly 1 event after Open, got %d", len(lines))
	}
	m := lines[0]
	if m["type"] != "session_meta" {
		t.Fatalf("first event must be session_meta, got %v", m["type"])
	}
	for k, want := range map[string]any{
		"cwd":        "/home/river/work/Python/mini-agent",
		"git_branch": "worktree-agent-a88433f1cb5cb7d14",
		"started_at": "2026-11-16T15:30:45+08:00",
		"profile":    "careful",
		"model":      "glm-5.3-flash",
	} {
		if m[k] != want {
			t.Fatalf("session_meta.%s = %v, want %v", k, m[k], want)
		}
	}
}

func TestOpenIsIdempotent(t *testing.T) {
	root := t.TempDir()
	rec := New(root)
	meta := Meta{Cwd: "/tmp/proj", StartedAt: ts, Profile: "default", Model: "m"}
	rec.Open(meta, "first question")
	rec.Open(meta, "second question")
	lines := readLines(t, rec.Path())
	if len(lines) != 1 {
		t.Fatalf("second Open must be a no-op, got %d events", len(lines))
	}
}

func TestOpenFailureDisablesRecorderSilently(t *testing.T) {
	// root 是一个普通文件:MkdirAll 必败,Recorder 转入停用,后续调用不得 panic
	blocked := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := New(blocked)
	rec.Open(Meta{Cwd: "/tmp/proj", StartedAt: ts}, "q")
	if rec.Path() != "" {
		t.Fatalf("failed recorder must report empty path, got %q", rec.Path())
	}
	rec.TurnStart(1) // 不得 panic
	rec.Close()
}

func TestDirUnderHomeMiniAgent(t *testing.T) {
	t.Setenv("HOME", "/home/fakeuser")
	if got, want := Dir(), "/home/fakeuser/.mini-agent/sessions"; got != want {
		t.Fatalf("Dir() = %q, want %q", got, want)
	}
}

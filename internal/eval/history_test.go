package eval

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 历史序列:首次只记录;第二次与上一条对比,回归/修复/波动分别点名。
func TestAppendHistoryDiff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")

	var b bytes.Buffer
	appendHistory(&b, path, historyEntry{At: "t1", Commit: "aaa1111", Model: "m", Passed: 24, Total: 25, DurationMS: 100_000, Failed: []string{"read_last_line"}})
	if !strings.Contains(b.String(), "首次记录") {
		t.Fatalf("首次: %s", b.String())
	}
	if e, err := readLastEntry(path); err != nil || e.Commit != "aaa1111" {
		t.Fatalf("落盘读回: %+v %v", e, err)
	}

	b.Reset()
	appendHistory(&b, path, historyEntry{At: "t2", Commit: "bbb2222", Model: "m", Passed: 24, Total: 25, DurationMS: 60_000,
		Failed: []string{"read_last_line", "tool_glob"}})
	s := b.String()
	for _, want := range []string{"上次 24/25 @aaa1111", "本次 24/25 @bbb2222", "回归", "tool_glob", "×0.6"} {
		if !strings.Contains(s, want) {
			t.Fatalf("第二次输出缺 %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "修复") {
		t.Fatalf("没有修复项不该打印修复:\n%s", s)
	}

	b.Reset()
	appendHistory(&b, path, historyEntry{At: "t3", Commit: "ccc3333", Model: "m2", Passed: 25, Total: 25, DurationMS: 150_000})
	s = b.String()
	for _, want := range []string{"本次 25/25 @ccc3333", "修复", "read_last_line, tool_glob", "模型不同", "×2.5"} {
		if !strings.Contains(s, want) {
			t.Fatalf("第三次输出缺 %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "回归") {
		t.Fatalf("全过不该有回归:\n%s", s)
	}

	// 坏文件不 panic,当首次运行。
	bad := filepath.Join(t.TempDir(), "bad.jsonl")
	_ = os.WriteFile(bad, []byte("not json\n"), 0o644)
	b.Reset()
	appendHistory(&b, bad, historyEntry{At: "t", Commit: "x", Passed: 1, Total: 1})
	if !strings.Contains(b.String(), "不可读") {
		t.Fatalf("坏文件应提示不可读:\n%s", b.String())
	}
}

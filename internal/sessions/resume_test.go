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

// 用真实写路径(Recorder)造会话文件,保证读写两端始终对得上。
// question 是首问:文件名由它生成,不同 question = 不同文件。
func writeSession(t *testing.T, root, cwd, question string, msgs ...llm.Message) (id string) {
	t.Helper()
	rec := New(root)
	rec.Open(Meta{Cwd: cwd, StartedAt: ts, Profile: "default", Model: "glm-5.3-flash"}, question)
	for _, m := range msgs {
		rec.Message(m)
	}
	rec.Close()
	if rec.Path() == "" {
		t.Fatal("recorder did not open a session file")
	}
	return strings.TrimSuffix(filepath.Base(rec.Path()), ".jsonl")
}

// resume 重建的对话 = 事件重放的结果,且尾部挂上过时提示:
// 提示措辞是 #14 决议原文,模型必须逐字收到。
func TestResumeRebuildsHistoryAndAppendsStaleHint(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	q := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "把 sample.txt 复制一份"}}}
	call := llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockToolCall, ID: "call_1", Name: "write_file", Input: map[string]any{"path": "copy.txt"}},
	}}
	result := llm.Message{Role: "user", Blocks: []llm.Block{
		{Type: llm.BlockToolResult, ID: "call_1", Text: "written"},
	}}
	answer := llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "已复制"}}}
	id := writeSession(t, root, cwd, "把 sample.txt 复制一份", q, call, result, answer)

	got, err := Resume(root, cwd, id)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	want := []llm.Message{q, call, result, answer, {
		Role:   "user",
		Blocks: []llm.Block{{Type: llm.BlockText, Text: StaleHintText}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resume mismatch:\n got %+v\nwant %+v", got, want)
	}
	if !strings.Contains(StaleHintText, "工具结果可能过时,动手前先 read 确认") {
		t.Fatalf("stale hint must carry the decided wording verbatim, got %q", StaleHintText)
	}
}

// Ctrl-C 中断的会话可能停在 assistant(tool_call) 上:工具从未回填结果,
// 直发 API 必被拒(tool_use 缺 tool_result)。resume 时裁掉这截悬尾——
// 调用本身不重跑(磁盘上已有真实效果,这正是过时提示存在的原因)。
func TestResumeDropsDanglingToolCallTail(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	q := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "写个文件"}}}
	dangling := llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockText, Text: "我来写入…"},
		{Type: llm.BlockToolCall, ID: "call_9", Name: "write_file", Input: map[string]any{"path": "a.txt"}},
	}}
	id := writeSession(t, root, cwd, "写个文件", q, dangling)

	got, err := Resume(root, cwd, id)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	want := []llm.Message{q, {
		Role:   "user",
		Blocks: []llm.Block{{Type: llm.BlockText, Text: StaleHintText}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dangling tail must be trimmed:\n got %+v\nwant %+v", got, want)
	}
}

// --resume 的 id 解析:完整 stem / stem.jsonl / 唯一前缀都能命中;
// 不存在与歧义前缀显式报错,绝不猜。
func TestResolvePath(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	a := writeSession(t, root, cwd, "甲会话")
	b := writeSession(t, root, cwd, "乙会话") // 同一时间戳:时间戳前缀命中两个文件,必然歧义

	// 同秒会话共享时间戳，另建不同秒的会话验证唯一前缀。
	c := trimJSONL(writeSessionAt(t, root, cwd, "third", ts.Add(2*time.Second)))
	uniquePrefix := c[:15]
	tsPrefix := a[:len("20261116-153045")]
	cases := []struct {
		name string
		id   string
		want string
	}{{"exact stem", a, a}, {"stem with suffix", a + ".jsonl", a}, {"unique prefix", uniquePrefix, c}, {"collision suffix", b, b}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolvePath(root, cwd, tc.id)
			if err != nil {
				t.Fatalf("ResolvePath(%q): %v", tc.id, err)
			}
			if base := filepath.Base(got); strings.TrimSuffix(base, ".jsonl") != tc.want {
				t.Fatalf("ResolvePath(%q) = %q, want stem %q", tc.id, base, tc.want)
			}
		})
	}

	for name, id := range map[string]string{"missing": "20990101-000000_nope", "ambiguous prefix": tsPrefix} {
		t.Run(name, func(t *testing.T) {
			if _, err := ResolvePath(root, cwd, id); err == nil {
				t.Fatalf("ResolvePath(%q) must error, got nil", id)
			}
		})
	}
}

// 含路径成分的 id 一律拒绝(Review #11):../ 能逃出本项目的 slug 目录,
// direct 分支 stat 命中后直接读别的会话文件,必须在任何 stat/枚举之前显式报错。
func TestResolvePathRejectsPathComponents(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	// 种一个"逃出去就能读到"的目标:同根下另一个项目的会话文件
	if err := os.MkdirAll(filepath.Join(root, "home-river-work-proj-y"), 0o700); err != nil {
		t.Fatal(err)
	}
	escaped := filepath.Join(root, "home-river-work-proj-y", "20261116-120000_secret-session.jsonl")
	if err := os.WriteFile(escaped, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{
		"escape to sibling project": "../home-river-work-proj-y/20261116-120000_secret-session",
		"parent dir":                "../escape",
		"nested":                    "a/b",
		"absolute":                  "/etc/passwd",
		"dot-dot stem":              "..",
		"hidden dotdot":             "20261116-153045_..",
		"suffix escape":             "../../x.jsonl",
		"windows sep":               `a\b`,
		"windows escape":            `..\escape`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ResolvePath(root, cwd, id)
			if err == nil {
				t.Fatalf("ResolvePath(%q) must error, got %q", id, got)
			}
			if got != "" {
				t.Fatalf("拒绝时不得返回路径, got %q", got)
			}
		})
	}
}

// resume 只在本项目的 slug 目录里找,别的项目的会话不可见。
func TestResumeIsolatedByProjectSlug(t *testing.T) {
	root := t.TempDir()
	id := writeSession(t, root, "/home/river/work/other-project", "别家会话")
	if _, err := Resume(root, "/home/river/work/proj-x", id); err == nil {
		t.Fatal("resume must not find another project's sessions")
	}
}

// root 为空(HOME 不可用)时 resume 显式报错,不扫相对路径。
func TestResumeDisabledRootErrors(t *testing.T) {
	if _, err := Resume("", "/home/river/work/proj-x", "whatever"); err == nil {
		t.Fatal("resume on disabled root must error")
	}
}

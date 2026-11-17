package sessions

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/HeShen-1/mini-agent/internal/llm"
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

// 同秒同首问 → 同名文件(Review #8):第二场会话必须换名字落盘,
// 绝不能 O_APPEND 续写进另一场会话的 JSONL(列表显示一条,resume 重放交错乱流)。
func TestOpenSameSecondCollisionDisambiguates(t *testing.T) {
	root := t.TempDir()
	meta := Meta{Cwd: "/tmp/proj", StartedAt: ts, Profile: "default", Model: "m"}
	r1 := New(root)
	r1.Open(meta, "same question")
	r2 := New(root)
	r2.Open(meta, "same question")
	defer r1.Close()
	defer r2.Close()

	if r1.Path() == "" || r2.Path() == "" {
		t.Fatalf("两场会话都必须落盘, got %q / %q", r1.Path(), r2.Path())
	}
	if r1.Path() == r2.Path() {
		t.Fatalf("文件名碰撞必须消歧成两个文件, 两场共用 %q", r1.Path())
	}
	// 各文件只装自己的 session_meta,没有第二场会话的事件交错进来
	for _, rec := range []*Recorder{r1, r2} {
		if evs := readLines(t, rec.Path()); len(evs) != 1 || evs[0]["type"] != "session_meta" {
			t.Fatalf("每个会话文件应恰好一条自己的 session_meta, %q got %d events", rec.Path(), len(evs))
		}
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

// 事件流必须 jq 直读:一行一事件,IR 消息以小写 snake_case 键内嵌,
// 重放端 json.Unmarshal 直得 []llm.Message,零转换层。
func TestMessageAndTurnEvents(t *testing.T) {
	root := t.TempDir()
	rec := New(root)
	rec.Open(Meta{Cwd: "/tmp/proj", StartedAt: ts, Profile: "default", Model: "glm-5.3-flash"}, "q")
	rec.TurnStart(1)
	rec.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockToolCall, ID: "call_1", Name: "read_file", Input: map[string]any{"path": "a.go"}},
	}})
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{
		{Type: llm.BlockToolResult, ID: "call_1", Text: "package a", IsError: true},
	}})
	rec.TurnEnd(1, llm.Usage{Input: 120, Output: 45})
	rec.Close()

	lines := readLines(t, rec.Path())
	if len(lines) != 5 {
		t.Fatalf("want 5 events (meta+start+2msg+end), got %d", len(lines))
	}
	if lines[1]["type"] != "turn_start" || lines[1]["turn"] != float64(1) {
		t.Fatalf("bad turn_start: %v", lines[1])
	}
	msg := lines[2]["message"].(map[string]any) // IR 直接内嵌在 message 键下
	if msg["role"] != "assistant" {
		t.Fatalf("embedded IR: role = %v, want assistant", msg["role"])
	}
	blk := msg["blocks"].([]any)[0].(map[string]any)
	if blk["type"] != "tool_call" || blk["id"] != "call_1" || blk["name"] != "read_file" {
		t.Fatalf("embedded IR block keys must be snake_case IR fields: %v", blk)
	}
	if blk["input"].(map[string]any)["path"] != "a.go" {
		t.Fatalf("tool_call input lost: %v", blk["input"])
	}
	blk = lines[3]["message"].(map[string]any)["blocks"].([]any)[0].(map[string]any)
	if blk["type"] != "tool_result" || blk["is_error"] != true || blk["text"] != "package a" {
		t.Fatalf("tool_result block not embedded verbatim: %v", blk)
	}
	end := lines[4]
	if end["type"] != "turn_end" || end["turn"] != float64(1) {
		t.Fatalf("bad turn_end: %v", end)
	}
	if end["usage"].(map[string]any)["input"] != float64(120) || end["usage"].(map[string]any)["output"] != float64(45) {
		t.Fatalf("turn_end usage lost: %v", end["usage"])
	}
}

// compact 事件记录被替换范围 + 替换消息,重放端按事件即可重建压缩后的历史。
func TestCompactEventRecordsReplacedRange(t *testing.T) {
	root := t.TempDir()
	rec := New(root)
	rec.Open(Meta{Cwd: "/tmp/proj", StartedAt: ts, Profile: "default", Model: "m"}, "q")

	q1 := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "第一个问题"}}}
	a1 := llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "第一个回答"}}}
	q2 := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "最新问题"}}}
	for _, m := range []llm.Message{q1, a1, q2} {
		rec.Message(m)
	}
	summary := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "[之前对话的摘要] 摘要正文"}}}
	ack := llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "收到,我在这个基础上继续。"}}}
	rec.Compact(0, 2, []llm.Message{summary, ack}) // 替换 [0,2),最新一条 q2 原位保留
	rec.Close()

	lines := readLines(t, rec.Path())
	last := lines[len(lines)-1]
	if last["type"] != "compact" {
		t.Fatalf("last event must be compact, got %v", last["type"])
	}
	rep := last["replaced"].(map[string]any)
	if rep["from"] != float64(0) || rep["to"] != float64(2) {
		t.Fatalf("compact must record replaced range [from,to), got %v", rep)
	}
	if got := len(last["messages"].([]any)); got != 2 {
		t.Fatalf("compact must embed the 2 replacement messages, got %d", got)
	}

	// 重放演练:仅凭事件行重建 messages——unmarshal 进 IR,零手写转换
	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var replayed []llm.Message
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var ev event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("event line does not unmarshal into IR: %v", err)
		}
		switch ev.Type {
		case "message":
			replayed = append(replayed, *ev.Message)
		case "compact":
			out := append([]llm.Message{}, replayed[:ev.Replaced.From]...)
			out = append(out, ev.Messages...)
			out = append(out, replayed[ev.Replaced.To:]...)
			replayed = out
		}
	}
	want := []llm.Message{summary, ack, q2}
	if !reflect.DeepEqual(replayed, want) {
		t.Fatalf("replay mismatch:\n got %+v\nwant %+v", replayed, want)
	}
}

// parent_session_id(#22):task 子代理会话的血缘列,jq 直查派生关系。
func TestOpenRecordsParentSessionID(t *testing.T) {
	root := t.TempDir()
	rec := New(root)
	meta := Meta{
		Cwd:             "/home/river/work/Python/mini-agent",
		StartedAt:       time.Date(2026, 11, 16, 16, 0, 0, 0, fixedTZ),
		Profile:         "default",
		Model:           "glm-5.3-flash",
		ParentSessionID: "20261116-153045_主会话",
	}
	rec.Open(meta, "子任务:统计测试覆盖率")
	lines := readLines(t, rec.Path())
	if lines[0]["type"] != "session_meta" {
		t.Fatalf("first event must be session_meta, got %v", lines[0]["type"])
	}
	if lines[0]["parent_session_id"] != "20261116-153045_主会话" {
		t.Fatalf("session_meta must carry parent_session_id, got %v", lines[0])
	}
}

// 主会话没有父(空值):血缘列必须整列缺席(omitempty),既有列表/resume 路径零变化。
func TestOpenOmitsParentSessionIDWhenEmpty(t *testing.T) {
	root := t.TempDir()
	rec := New(root)
	rec.Open(Meta{
		Cwd:       "/home/river/work/Python/mini-agent",
		StartedAt: time.Date(2026, 11, 16, 16, 0, 0, 0, fixedTZ),
		Profile:   "default",
		Model:     "glm-5.3-flash",
	}, "首问")
	lines := readLines(t, rec.Path())
	if _, ok := lines[0]["parent_session_id"]; ok {
		t.Fatalf("main session must not carry a parent_session_id column, got %v", lines[0])
	}
}

// Reset(/new,#25):关闭当前会话文件并复位记录器——下一个 Open 必须开出
// 全新的会话文件(带自己的 session_meta),旧文件原样保留、不再被追加。
// 未开会话 / 已停用的记录器同样安全:Reset 是幂等 no-op + 复位重试。
func TestRecorderResetStartsFreshSession(t *testing.T) {
	root := t.TempDir()
	rec := New(root)
	defer rec.Close()
	meta1 := Meta{Cwd: "/tmp/proj", StartedAt: time.Date(2026, 11, 16, 15, 30, 45, 0, fixedTZ), Profile: "default", Model: "m"}
	rec.Open(meta1, "第一场会话")
	p1 := rec.Path()
	if p1 == "" {
		t.Fatal("first session must be recorded")
	}
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "第一场的内容"}}})

	rec.Reset()
	if rec.Path() != "" {
		t.Fatalf("Reset 后 Path 必须清空, got %q", rec.Path())
	}

	meta2 := Meta{Cwd: "/tmp/proj", StartedAt: time.Date(2026, 11, 16, 15, 31, 45, 0, fixedTZ), Profile: "default", Model: "m"}
	rec.Open(meta2, "第二场会话")
	p2 := rec.Path()
	if p2 == "" || p2 == p1 {
		t.Fatalf("Reset 后必须开出全新会话文件, got %q (旧 %q)", p2, p1)
	}
	// 旧文件封存:原样保留两行(meta + message),Reset 不追加不破坏
	old := readLines(t, p1)
	if len(old) != 2 || old[0]["type"] != "session_meta" || old[1]["type"] != "message" {
		t.Fatalf("旧会话文件必须原样保留, got %d events: %v", len(old), old)
	}
	// 新文件从零开始:只有自己的 session_meta
	fresh := readLines(t, p2)
	if len(fresh) != 1 || fresh[0]["type"] != "session_meta" {
		t.Fatalf("新会话文件必须只有自己的 session_meta, got %d events", len(fresh))
	}
}

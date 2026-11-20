package sessions

// #53 的两条会话数据语义回归:
//
//	A. Adopt 接管原文件续写——/continue、--resume 之后一会话一文件,
//	   任一单独 Replay 都重放出模型实见历史;
//	B. restore 事件(undo/redo 恢复态整段直存)——跨 compact 的多级 undo
//	   不再靠消息条数对位,文件重放与内存态逐消息相等。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

const withCompactAndQ3 = twoQuestions +
	`{"type":"compact","ts":"2026-11-20T00:00:07Z","replaced":{"from":0,"to":4},"messages":[{"role":"user","blocks":[{"type":"text","text":"[摘要] q1 a1 q2 a2"}]}]}` + "\n" +
	`{"type":"message","ts":"2026-11-20T00:00:08Z","message":{"role":"user","blocks":[{"type":"text","text":"q3"}]}}` + "\n" +
	`{"type":"message","ts":"2026-11-20T00:00:09Z","message":{"role":"assistant","blocks":[{"type":"text","text":"a3"}]}}` + "\n" +
	`{"type":"turn_end","ts":"2026-11-20T00:00:10Z","turn":3,"usage":{"input":30,"output":9}}` + "\n" +
	`{"type":"rewind","ts":"2026-11-20T00:00:11Z","rewind_keep":3,"rewind_turns":3,"rewind_in":60,"rewind_out":16}` + "\n"

func restoreEvent(msgs string, turns, in, out int) string {
	return `{"type":"restore","ts":"2026-11-20T00:00:12Z","messages":[` + msgs + `],` +
		`"rewind_turns":` + itoa(turns) + `,"rewind_in":` + itoa(in) + `,"rewind_out":` + itoa(out) + `}` + "\n"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// #53 B 主回归:压缩后 undo 跨回压缩前——restore 整段直存,重放结果与内存
// 快照逐消息相等(条数标记在压缩视图上必然错位:keep=4 落在 splice 后只有
// 3 条的视图上,被撤销的 q3 原样复活)。
func TestRestoreReplayAcrossCompact(t *testing.T) {
	// undo 两次:先撤 q3(回到 [摘要]),再跨过 compact 撤回 [q1,a1,q2,a2]。
	preCompact := restoreEvent(
		`{"role":"user","blocks":[{"type":"text","text":"q1"}]},`+
			`{"role":"assistant","blocks":[{"type":"text","text":"a1"}]},`+
			`{"role":"user","blocks":[{"type":"text","text":"q2"}]},`+
			`{"role":"assistant","blocks":[{"type":"text","text":"a2"}]}`,
		2, 30, 7)
	msgs, err := Replay(strings.NewReader(withCompactAndQ3 + preCompact))
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 {
		t.Fatalf("跨压缩 undo 后应回到压缩前 4 条, got %d", len(msgs))
	}
	for i, want := range []string{"q1", "a1", "q2", "a2"} {
		if msgs[i].Blocks[0].Text != want {
			t.Fatalf("第 %d 条应为 %q, got %q", i, want, msgs[i].Blocks[0].Text)
		}
	}

	// undo 之后继续提问:新消息事件追加在 restore 之后,重放 = 恢复态 + 新问。
	withNew := withCompactAndQ3 + preCompact +
		`{"type":"message","ts":"2026-11-20T00:00:13Z","message":{"role":"user","blocks":[{"type":"text","text":"q4"}]}}` + "\n"
	msgs, err = Replay(strings.NewReader(withNew))
	if err != nil || len(msgs) != 5 || msgs[4].Blocks[0].Text != "q4" {
		t.Fatalf("restore 后的新问应续在恢复态上: len=%d err=%v", len(msgs), err)
	}
}

// #53 B:restore 之后,更早的 rewind 条数标记不再权威——进程若崩溃在
// restore 与下一条检查点之间,不得按旧 keep 把恢复态误截。
func TestRestoreInvalidatesEarlierKeep(t *testing.T) {
	stream := twoQuestions +
		`{"type":"rewind","ts":"2026-11-20T00:00:07Z","rewind_keep":1,"rewind_turns":1,"rewind_in":10,"rewind_out":2}` + "\n" +
		restoreEvent(`{"role":"user","blocks":[{"type":"text","text":"q1"}]},`+
			`{"role":"assistant","blocks":[{"type":"text","text":"a1"}]}`, 1, 10, 2)
	msgs, err := Replay(strings.NewReader(stream))
	if err != nil || len(msgs) != 2 {
		t.Fatalf("restore 后不应再按旧 keep 截断: len=%d err=%v", len(msgs), err)
	}
}

// restore 事件缺载荷 = 文件损坏,显式报错绝不静默吞。
func TestRestoreRejectsMissingPayload(t *testing.T) {
	if _, err := Replay(strings.NewReader(twoQuestions + `{"type":"restore","ts":"2026-11-20T00:00:07Z"}` + "\n")); err == nil {
		t.Fatal("restore 缺载荷必须报错")
	}
}

// #53 B:stats 的累计口径随 restore 恢复为绝对值,其后的 turn_end 继续累加。
func TestStatsRestoreTotals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	stream := twoQuestions +
		`{"type":"message","ts":"2026-11-20T00:00:07Z","message":{"role":"user","blocks":[{"type":"text","text":"q3"}]}}` + "\n" +
		`{"type":"turn_end","ts":"2026-11-20T00:00:08Z","turn":3,"usage":{"input":40,"output":11}}` + "\n" +
		`{"type":"restore","ts":"2026-11-20T00:00:09Z","messages":[{"role":"user","blocks":[{"type":"text","text":"q1"}]}],"rewind_turns":2,"rewind_in":30,"rewind_out":7,"rewind_cache_read":5}` + "\n" +
		`{"type":"turn_end","ts":"2026-11-20T00:00:10Z","turn":3,"usage":{"input":8,"output":2}}` + "\n"
	if err := os.WriteFile(path, []byte(stream), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := collectFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Input != 38 || rec.Output != 9 || rec.CacheRead != 5 {
		t.Fatalf("restore 口径不对: in=%d out=%d cache=%d", rec.Input, rec.Output, rec.CacheRead)
	}
}

// #53 A:Adopt 接管原文件续写——两个进程(或 continue 前后)的事件落在同一
// JSONL,单独一次 Replay 就得到完整历史;会话列表也只有一条。
func TestAdoptAppendsToOriginalFile(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	rec := New(root)
	rec.Open(Meta{Cwd: cwd, StartedAt: ts, Profile: "default", Model: "glm-5.3-flash"}, "q1")
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "q1"}}})
	rec.Close()

	// 模拟 --continue:新进程只 Adopt 原文件,继续写。
	next := New(root)
	if err := next.Adopt(rec.Path()); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	next.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "a1"}}})
	next.Close()

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	msgs, err := Replay(f)
	if err != nil || len(msgs) != 2 || msgs[1].Blocks[0].Text != "a1" {
		t.Fatalf("单文件完整重放失败: len=%d err=%v", len(msgs), err)
	}

	// 会话列表不重复计数:一个文件一条。
	rows, err := List(root, cwd)
	if err != nil || len(rows) != 1 {
		t.Fatalf("Adopt 后列表应只有一条会话: %d err=%v", len(rows), err)
	}
}

// #53 A:合法文件可能没有尾换行(Scanner 照常解析);Adopt 必须先补换行,
// 否则 O_APPEND 续写会粘进上一行,把两个事件都弄坏。
func TestAdoptPadsMissingTrailingNewline(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "pad.jsonl")
	if err := os.WriteFile(path, []byte(strings.TrimSuffix(twoQuestions, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := New(root)
	if err := rec.Adopt(path); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "q3"}}})
	rec.Close()

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	msgs, err := Replay(f)
	if err != nil || len(msgs) != 5 {
		t.Fatalf("无尾换行文件续写后应完整重放 5 条: len=%d err=%v", len(msgs), err)
	}
}

// #53 B:/resume 预览与 Replay 同语义:restore 之后不显示被撤销的问题。
func TestPreviewHonorsRestore(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-pv"
	id := writeSession(t, root, cwd, "q1",
		llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "q1"}}},
		llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "a1"}}})
	path := filepath.Join(root, ProjectSlug(cwd), id+".jsonl")
	rec := New(root)
	if err := rec.Adopt(path); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "q2-被撤销"}}})
	rec.Restore([]llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "q1"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "a1"}}},
	}, 1, 10, 2, 0, 0)
	rec.Close()

	lines := Preview(root, cwd, id)
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, "q2-被撤销") {
		t.Fatalf("restore 后预览不该显示被撤销的问题: %q", joined)
	}
	if !strings.Contains(joined, "a1") {
		t.Fatalf("预览应含恢复态的最近回答: %q", joined)
	}
}

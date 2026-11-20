package sessions

import (
	"strings"
	"testing"
)

const twoQuestions = `{"type":"session_meta","ts":"2026-11-20T00:00:00Z","cwd":"/tmp","started_at":"2026-11-20T00:00:00Z","profile":"default","model":"m"}` + "\n" +
	`{"type":"message","ts":"2026-11-20T00:00:01Z","message":{"role":"user","blocks":[{"type":"text","text":"q1"}]}}` + "\n" +
	`{"type":"message","ts":"2026-11-20T00:00:02Z","message":{"role":"assistant","blocks":[{"type":"text","text":"a1"}]}}` + "\n" +
	`{"type":"turn_end","ts":"2026-11-20T00:00:03Z","turn":1,"usage":{"input":10,"output":2}}` + "\n" +
	`{"type":"message","ts":"2026-11-20T00:00:04Z","message":{"role":"user","blocks":[{"type":"text","text":"q2"}]}}` + "\n" +
	`{"type":"message","ts":"2026-11-20T00:00:05Z","message":{"role":"assistant","blocks":[{"type":"text","text":"a2"}]}}` + "\n" +
	`{"type":"turn_end","ts":"2026-11-20T00:00:06Z","turn":2,"usage":{"input":20,"output":5}}` + "\n"

// #51:rewind 标记让重放只保留有效前缀;最后一条标记决定当前态。
func TestRewindReplay(t *testing.T) {
	undone := twoQuestions + `{"type":"rewind","ts":"2026-11-20T00:00:07Z","rewind_keep":1,"rewind_turns":1,"rewind_in":10,"rewind_out":2}` + "\n"
	msgs, err := Replay(strings.NewReader(undone))
	if err != nil || len(msgs) != 1 {
		t.Fatalf("undo 后应只剩 1 条消息: len=%d err=%v", len(msgs), err)
	}
	redone := undone + `{"type":"rewind","ts":"2026-11-20T00:00:08Z","rewind_keep":4,"rewind_turns":2,"rewind_in":30,"rewind_out":7}` + "\n"
	msgs, err = Replay(strings.NewReader(redone))
	if err != nil || len(msgs) != 4 {
		t.Fatalf("redo 后应恢复 4 条消息: len=%d err=%v", len(msgs), err)
	}
	// 旧文件无标记:完整重放
	msgs, err = Replay(strings.NewReader(twoQuestions))
	if err != nil || len(msgs) != 4 {
		t.Fatalf("旧文件应完整重放: len=%d err=%v", len(msgs), err)
	}
}

// #51:累计口径与 reads 随 rewind 回退(状态行/stats 不重复计数)。
func TestRewindTotalsAndReads(t *testing.T) {
	undone := twoQuestions + `{"type":"rewind","ts":"2026-11-20T00:00:07Z","rewind_keep":1,"rewind_turns":1,"rewind_in":10,"rewind_out":2}` + "\n"
	turns, in, out, _, _, err := RewindTotals(strings.NewReader(undone))
	if err != nil || turns != 1 || in != 10 || out != 2 {
		t.Fatalf("rewind 后计数不对: %d %d %d err=%v", turns, in, out, err)
	}
	turns, in, out, _, _, err = RewindTotals(strings.NewReader(twoQuestions))
	if err != nil || turns != 2 || in != 30 || out != 7 {
		t.Fatalf("旧文件计数不对: %d %d %d err=%v", turns, in, out, err)
	}
	// reads 走 Replay:被回退段的 read_file 调用自然不算数
	withRead := twoQuestions + `{"type":"message","ts":"2026-11-20T00:00:06Z","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c","name":"read_file","input":{"path":"x.go"}}]}}` + "\n" +
		`{"type":"rewind","ts":"2026-11-20T00:00:07Z","rewind_keep":1,"rewind_turns":1,"rewind_in":10,"rewind_out":2}` + "\n"
	reads, err := ReadPaths(strings.NewReader(withRead))
	if err != nil || len(reads) != 0 {
		t.Fatalf("被回退的 read 不该计入: %v err=%v", reads, err)
	}
}

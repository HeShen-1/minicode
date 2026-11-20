package sessions

import (
	"os"
	"path/filepath"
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

// #51:累计口径与 reads 随 rewind 回退(stats 不重复计数)。
// 评审修复:rewind 计数口径的真值在 stats.go 的 collectFile(上线路径),
// 这里直接钉它;reads 走 Replay,被回退段的 read_file 调用自然不算数。
func TestRewindTotalsAndReads(t *testing.T) {
	writeEvents := func(content string) string {
		path := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	undone := twoQuestions + `{"type":"rewind","ts":"2026-11-20T00:00:07Z","rewind_keep":1,"rewind_turns":1,"rewind_in":10,"rewind_out":2}` + "\n"
	rec, err := collectFile(writeEvents(undone))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Input != 10 || rec.Output != 2 {
		t.Fatalf("rewind 后计数不对: in=%d out=%d", rec.Input, rec.Output)
	}

	rec, err = collectFile(writeEvents(twoQuestions))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Input != 30 || rec.Output != 7 {
		t.Fatalf("旧文件计数不对: in=%d out=%d", rec.Input, rec.Output)
	}

	// undo 后再问新问题:标记的绝对计数覆盖,其后的 turn_end 从回退点续算。
	requed := undone +
		`{"type":"message","ts":"2026-11-20T00:00:08Z","message":{"role":"user","blocks":[{"type":"text","text":"q3"}]}}` + "\n" +
		`{"type":"message","ts":"2026-11-20T00:00:09Z","message":{"role":"assistant","blocks":[{"type":"text","text":"a3"}]}}` + "\n" +
		`{"type":"turn_end","ts":"2026-11-20T00:00:10Z","turn":2,"usage":{"input":15,"output":3}}` + "\n"
	rec, err = collectFile(writeEvents(requed))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Input != 25 || rec.Output != 5 {
		t.Fatalf("undo 后新问应从回退点续算: in=%d out=%d", rec.Input, rec.Output)
	}

	// reads 走 Replay:被回退段的 read_file 调用自然不算数
	withRead := twoQuestions + `{"type":"message","ts":"2026-11-20T00:00:06Z","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c","name":"read_file","input":{"path":"x.go"}}]}}` + "\n" +
		`{"type":"rewind","ts":"2026-11-20T00:00:07Z","rewind_keep":1,"rewind_turns":1,"rewind_in":10,"rewind_out":2}` + "\n"
	reads, err := ReadPaths(strings.NewReader(withRead))
	if err != nil || len(reads) != 0 {
		t.Fatalf("被回退的 read 不该计入: %v err=%v", reads, err)
	}
}

// compact + undo 组合(评审 #14):undo 检查点的 keep 必须落在 splice 后的
// 视图上——Replay 先落实 compact 再截断,keep=压缩后长度才能正确丢弃本问。
func TestReplayCompactThenRewind(t *testing.T) {
	stream := `{"type":"session_meta","ts":"2026-11-20T00:00:00Z","cwd":"/tmp","started_at":"2026-11-20T00:00:00Z","profile":"default","model":"m"}` + "\n" +
		`{"type":"message","ts":"2026-11-20T00:00:01Z","message":{"role":"user","blocks":[{"type":"text","text":"q1"}]}}` + "\n" +
		`{"type":"message","ts":"2026-11-20T00:00:02Z","message":{"role":"assistant","blocks":[{"type":"text","text":"a1"}]}}` + "\n" +
		`{"type":"message","ts":"2026-11-20T00:00:03Z","message":{"role":"user","blocks":[{"type":"text","text":"q2"}]}}` + "\n" +
		`{"type":"message","ts":"2026-11-20T00:00:04Z","message":{"role":"user","blocks":[{"type":"text","text":"q5-本问"}]}}` + "\n" +
		`{"type":"compact","ts":"2026-11-20T00:00:05Z","replaced":{"from":0,"to":4},"messages":[{"role":"user","blocks":[{"type":"text","text":"[之前对话的摘要]"}]},{"role":"assistant","blocks":[{"type":"text","text":"收到,我在这个基础上继续。"}]}]}` + "\n" +
		`{"type":"turn_end","ts":"2026-11-20T00:00:06Z","turn":5,"usage":{"input":50,"output":9}}` + "\n" +
		`{"type":"rewind","ts":"2026-11-20T00:00:07Z","rewind_keep":2,"rewind_turns":4,"rewind_in":40,"rewind_out":7}` + "\n"
	msgs, err := Replay(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("undo 后应回到 [摘要, 确认] 2 条, got %d", len(msgs))
	}
	if !strings.HasPrefix(msgs[0].Blocks[0].Text, "[之前对话的摘要]") {
		t.Fatalf("首条应是摘要, got %q", msgs[0].Blocks[0].Text)
	}
	for _, m := range msgs {
		if strings.Contains(m.Blocks[0].Text, "本问") {
			t.Fatalf("被撤销的本问不得复活: %+v", m)
		}
	}
}

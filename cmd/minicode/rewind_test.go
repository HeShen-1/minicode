package main

import (
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

func msg(text string) llm.Message {
	return llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: text}}}
}

// #51:undo/redo 栈深 10 + 恢复历史/登记簿/状态行;redo 后再 undo 仍成立。
func TestRewindStackUndoRedo(t *testing.T) {
	reads := tools.NewReadTracker()
	reads.Mark("/tmp/a.go")
	messages := []llm.Message{msg("q1")}
	status := statusState{Turn: 1, TokensIn: 10, TokensOut: 2}
	undo, redo := rewindStack{}, rewindStack{}

	// 提问 q2 前压快照
	undo.push(snapshotRewind(messages, reads, status))
	reads.Mark("/tmp/b.go")
	messages = append(messages, msg("q2"))
	status.Turn, status.TokensIn = 2, 30

	// undo → 回到 q1 态,reads 里 b.go 消失
	snap, ok := undo.pop()
	if !ok {
		t.Fatal("undo 栈应有快照")
	}
	redo.push(snapshotRewind(messages, reads, status))
	restoreRewind(&messages, reads, &status, snap)
	if len(messages) != 1 || status.Turn != 1 || status.TokensIn != 10 || reads.Seen("/tmp/b.go") {
		t.Fatalf("undo 恢复不对: msgs=%d status=%+v", len(messages), status)
	}
	if !reads.Seen("/tmp/a.go") {
		t.Fatal("undo 不该清掉更早的 reads")
	}

	// redo → 恢复 q2 态
	snap, ok = redo.pop()
	if !ok {
		t.Fatal("redo 栈应有快照")
	}
	undo.push(snapshotRewind(messages, reads, status))
	restoreRewind(&messages, reads, &status, snap)
	if len(messages) != 2 || status.Turn != 2 || !reads.Seen("/tmp/b.go") {
		t.Fatalf("redo 恢复不对: msgs=%d status=%+v", len(messages), status)
	}

	// redo 后再 undo 仍成立
	snap, ok = undo.pop()
	if !ok || snap.status.Turn != 1 {
		t.Fatal("redo 后再 undo 应回到 q1")
	}
}

// #51:栈深上限 10。
func TestRewindStackDepth(t *testing.T) {
	s := rewindStack{}
	for i := 0; i < 15; i++ {
		s.push(rewindSnapshot{status: statusState{Turn: i}})
	}
	if len(s.items) != 10 {
		t.Fatalf("栈深应为 10, got %d", len(s.items))
	}
	if s.items[0].status.Turn != 5 {
		t.Fatalf("最旧 5 条应被丢弃, 首项 got %d", s.items[0].status.Turn)
	}
	last, _ := s.pop()
	if last.status.Turn != 14 {
		t.Fatalf("栈顶应是最新一条, got %d", last.status.Turn)
	}
}

// 评审 #14:压缩把历史改写成 [摘要, 确认, 本问] 后,栈顶快照必须重新对齐
// (去掉本问 user 消息的压缩后视图);否则 undo 的 keep 在 --resume 重放里
// 越过 splice 后长度,被撤销的一问复活。
func TestRewindRealignAfterCompact(t *testing.T) {
	reads := tools.NewReadTracker()
	status := statusState{Turn: 4, TokensIn: 100, TokensOut: 20}
	preQuestion := []llm.Message{msg("q1"), msg("a1"), msg("q2"), msg("a2")}
	undo := rewindStack{}
	undo.push(snapshotRewind(preQuestion, reads, status))

	// 本问:追加 user 消息后触发压缩(签名 [摘要, 确认, 本问])。
	compacted := []llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "[之前对话的摘要]\nq1 a1 q2 a2"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "收到,我在这个基础上继续。"}}},
		msg("q5"),
	}
	undo.realignTop(compacted[:len(compacted)-1], reads, status)

	snap, ok := undo.pop()
	if !ok {
		t.Fatal("栈顶应有快照")
	}
	var restored []llm.Message
	restoreRewind(&restored, reads, &status, snap)
	if len(restored) != 2 || !strings.HasPrefix(restored[0].Blocks[0].Text, "[之前对话的摘要]") {
		t.Fatalf("undo 应回到压缩后视图(2 条), got %d 条", len(restored))
	}
	if restored[len(restored)-1].Blocks[0].Text == "q5" {
		t.Fatal("本问的 user 消息不该在恢复结果里")
	}
}

package main

import (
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

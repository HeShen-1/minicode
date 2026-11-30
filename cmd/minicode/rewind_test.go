package main

import (
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

func msg(text string) llm.Message {
	return llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: text}}}
}

// #51:undo/redo 栈深 10 + 恢复历史/登记簿/状态行;redo 后再 undo 仍成立。
func TestRewindStackUndoRedo(t *testing.T) {
	reads := tools.NewReadTracker()
	reads.Mark("/tmp/a.go")
	messages := []llm.Message{msg("q1")}
	status := statusbar.State{Turn: 1, TokensIn: 10, TokensOut: 2}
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
		s.push(rewindSnapshot{status: statusbar.State{Turn: i}})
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

// #53 B:压缩把历史改写成 [摘要, 确认, 本问] 后,栈顶快照不再 realign——
// undo/redo 落 restore 事件(整段直存),条数跨压缩的错位根源已除;快照保持
// 「提问前」原貌,undo 连同本问触发的压缩一起回到提问前(压缩是有损的,
// 撤销一问却留下有损结果才是怪语义)。
func TestRewindUndoAfterCompactRestoresPreCompactView(t *testing.T) {
	reads := tools.NewReadTracker()
	status := statusbar.State{Turn: 4, TokensIn: 100, TokensOut: 20}
	preQuestion := []llm.Message{msg("q1"), msg("a1"), msg("q2"), msg("a2")}
	undo := rewindStack{}
	undo.push(snapshotRewind(preQuestion, reads, status))

	// 本问:追加 user 消息后触发压缩(签名 [摘要, 确认, 本问])。
	compacted := []llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "[之前对话的摘要]\nq1 a1 q2 a2"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "收到,我在这个基础上继续。"}}},
		msg("q5"),
	}
	_ = compacted // 压缩改写发生在快照之后;快照不跟着换视图(#53 B)

	snap, ok := undo.pop()
	if !ok {
		t.Fatal("栈顶应有快照")
	}
	var restored []llm.Message
	restoreRewind(&restored, reads, &status, snap)
	if len(restored) != 4 || restored[0].Blocks[0].Text != "q1" || restored[3].Blocks[0].Text != "a2" {
		t.Fatalf("undo 应回到提问前(压缩前 4 条原文), got %d 条", len(restored))
	}
	for _, m := range restored {
		if strings.HasPrefix(m.Blocks[0].Text, "[之前对话的摘要]") {
			t.Fatal("压缩产物不该出现在恢复结果里——undo 连压缩一起撤销")
		}
	}
}

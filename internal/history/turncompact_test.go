package history

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

// turnPair 一回合:assistant(tool_call) + user(tool_result)。size 为 tool_result 文本长度。
func turnPair(id string, size int) []llm.Message {
	return []llm.Message{
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockToolCall, ID: id, Name: "read_file", Input: map[string]any{"path": "x.go"}}}},
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockToolResult, ID: id, Text: strings.Repeat("结", size)}}},
	}
}

// turnHistory n 回合、总字符超过阈值,尾部是 user(tool_result) = 轮边界。
func turnHistory(n int) []llm.Message {
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "开始"}}}}
	for i := 0; i < n; i++ {
		msgs = append(msgs, turnPair(string(rune('a'+i)), 5000)...)
	}
	return msgs
}

// 轮边界触发:压成「摘要 + ack + 最近 TurnKeepPairs 回合」,保留区原样;
// 事件 from=0、to 为替换前下标;返回 true。
func TestMaybeCompactTurnKeepsRecentPairs(t *testing.T) {
	msgs := turnHistory(6)
	before := len(msgs)
	sink := &fakeSink{}
	var out strings.Builder
	if !MaybeCompactTurn(context.Background(), fakeModel{text: "摘要正文"}, &msgs, &out, sink) {
		t.Fatalf("must compact: %s", out.String())
	}
	wantLen := 2 + 2*TurnKeepPairs
	if len(msgs) != wantLen {
		t.Fatalf("want %d messages, got %d", wantLen, len(msgs))
	}
	if !strings.Contains(msgs[0].Blocks[0].Text, "摘要正文") || msgs[1].Role != "assistant" {
		t.Fatalf("head must be summary + ack, got %+v", msgs[:2])
	}
	// 保留区 = 原历史最后 2 回合,逐消息相等
	kept := msgs[2:]
	for i := range kept {
		if kept[i].Blocks[0].ID != string(rune('a'+4+i/2)) {
			t.Fatalf("kept[%d] = %+v, want the tail pairs", i, kept[i])
		}
	}
	if sink.calls != 1 || sink.from != 0 || sink.to != before-2*TurnKeepPairs {
		t.Fatalf("event span: got %+v", sink)
	}
	if !strings.Contains(out.String(), "轮边界压缩") {
		t.Fatalf("notice line missing: %q", out.String())
	}
}

// 阈值以下不动;尾部不是 user(tool_result) 不动(对话边界归 MaybeCompact)。
func TestMaybeCompactTurnSkipsWhenNotNeeded(t *testing.T) {
	small := turnHistory(1)
	if MaybeCompactTurn(context.Background(), fakeModel{}, &small, io.Discard, nil) || len(small) != 3 {
		t.Fatalf("small history must be untouched")
	}
	// 尾部是纯文本 user = 对话边界,不是轮边界
	dialog := append(turnHistory(6), llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "新问题"}}})
	n := len(dialog)
	if MaybeCompactTurn(context.Background(), fakeModel{}, &dialog, io.Discard, nil) || len(dialog) != n {
		t.Fatalf("dialog boundary is MaybeCompact's job, not this one's")
	}
	// 尾部是 assistant(悬空)= 非法切点,不动
	dangling := turnHistory(6)
	dangling = append(dangling, llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockToolCall, ID: "z", Name: "x"}}})
	n = len(dangling)
	if MaybeCompactTurn(context.Background(), fakeModel{}, &dangling, io.Discard, nil) || len(dangling) != n {
		t.Fatalf("dangling tool_call is not a turn boundary")
	}
}

// 摘要失败:原历史原样,返回 false,不发射事件。
func TestMaybeCompactTurnKeepsHistoryOnFailure(t *testing.T) {
	msgs := turnHistory(6)
	n := len(msgs)
	sink := &fakeSink{}
	if MaybeCompactTurn(context.Background(), fakeModel{fail: true}, &msgs, io.Discard, sink) {
		t.Fatal("failure must report no compaction")
	}
	if len(msgs) != n || sink.calls != 0 {
		t.Fatalf("failure must keep history and emit nothing: len=%d sink=%+v", len(msgs), sink)
	}
}

// 压缩后历史形状合法:没有悬空 tool_call——每个 tool_call 后紧跟同 ID 的
// tool_result,保留区第一句是 assistant(紧接 ack)。
func TestMaybeCompactTurnProducesValidShape(t *testing.T) {
	msgs := turnHistory(7)
	MaybeCompactTurn(context.Background(), fakeModel{text: "s"}, &msgs, io.Discard, nil)
	if msgs[1].Role != "assistant" || msgs[2].Role != "assistant" {
		t.Fatalf("shape: ack must be followed by an assistant turn, got %s/%s", msgs[1].Role, msgs[2].Role)
	}
	for i := 2; i+1 < len(msgs); i += 2 {
		a, u := msgs[i], msgs[i+1]
		if a.Role != "assistant" || u.Role != "user" || a.Blocks[0].ID != u.Blocks[0].ID || u.Blocks[0].Type != llm.BlockToolResult {
			t.Fatalf("pair %d broken: %+v / %+v", i, a, u)
		}
	}
}

// 保留区按回合成对收:历史不足 TurnKeepPairs 回合时 keep=0,不动。
func TestMaybeCompactTurnAllWithinKeep(t *testing.T) {
	// 只有 1 回合(没有更早的 user 文本):全在保留区,没有可摘要的部分
	msgs := turnPair("a", 30000)
	n := len(msgs)
	if MaybeCompactTurn(context.Background(), fakeModel{}, &msgs, io.Discard, nil) || len(msgs) != n {
		t.Fatal("nothing to summarize when everything is in the keep window")
	}
}

package history

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

// 微压缩只折叠保留区(最近 TurnKeepPairs 回合)之外的大块旧 tool_result,
// 不动最近 2 回合,并通过 CompactSink 落盘。
func TestMicroCompactFoldsOldLargeToolResults(t *testing.T) {
	msgs := turnHistory(5) // 1 user + 5*(assistant+user) = 11 条,保留最后 2 回合(4 条),前缀 7 条含 3 个大 tool_result
	sink := &fakeSink{}
	var out strings.Builder

	folded, saved := MicroCompactTurn(&msgs, &out, sink)
	if !folded || saved <= 0 {
		t.Fatalf("expected micro-compaction to fold old results, got folded=%v saved=%d", folded, saved)
	}
	if sink.calls != 1 || sink.from != 0 || sink.to != len(msgs)-2*TurnKeepPairs {
		t.Fatalf("unexpected sink event: %+v", sink)
	}
	// 早先的 3 个 tool_result 应被折叠并带工具名
	for _, idx := range []int{2, 4, 6} {
		txt := msgs[idx].Blocks[0].Text
		if !strings.Contains(txt, "[早先 read_file 输出已折叠") {
			t.Fatalf("msgs[%d] should be folded, got %q", idx, txt)
		}
	}
	// 最近 2 回合原样保留
	for _, idx := range []int{8, 10} {
		txt := msgs[idx].Blocks[0].Text
		if strings.Contains(txt, "已折叠") || len(txt) < 5000 {
			t.Fatalf("recent turn msgs[%d] must stay intact, len=%d", idx, len(txt))
		}
	}
	// 二次调用幂等:已折叠的不重复折叠
	folded2, _ := MicroCompactTurn(&msgs, io.Discard, nil)
	if folded2 {
		t.Fatal("second MicroCompactTurn should be a no-op")
	}
}

// CompactAtTurnStartWithUsage:微压缩足以压回阈值以下时,不调用昂贵的 LLM 摘要。
func TestTurnCompactorMicroCompactAvoidsLLMSummary(t *testing.T) {
	// 每回合 2500 个中文字符(7500 字节),4 回合 = 30000 字节(约 10K tokens);
	// 折叠早先 2 个后回落到 ~15000 字节(约 5K tokens),省掉 LLM 摘要。
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "开始"}}}}
	for i := 0; i < 4; i++ {
		msgs = append(msgs, turnPair(string(rune('a'+i)), 2500)...)
	}
	tc := NewTurnCompactor(nil).WithContextWindow(10000)
	var out strings.Builder
	// fakeModel{fail:true}:如果错误地调了 LLM 摘要会失败;微压缩成功时根本不调模型
	if !tc.CompactAtTurnStartWithUsage(context.Background(), fakeModel{fail: true}, &msgs, &out, 5000, false) {
		t.Fatalf("expected micro-compaction to succeed without LLM call, out=%q", out.String())
	}
	if !strings.Contains(out.String(), "微压缩") {
		t.Fatalf("expected micro-compaction notice, got %q", out.String())
	}
}

// 真实 token 占比达到 80% 时,即使字符数没超阈值也能触发压缩。
func TestTurnCompactorTriggersOnTokenRatio(t *testing.T) {
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "start"}}}}
	for i := 0; i < 4; i++ {
		msgs = append(msgs, turnPair(string(rune('a'+i)), 200)...) // 字符很小,远低于 20000
	}
	tc := NewTurnCompactor(nil).WithContextWindow(10000)
	var out strings.Builder
	// lastInputTokens=8500 >= 80% of 10000 → 触发压缩(旧结果不够 800 字,直接走全量摘要)
	if !tc.CompactAtTurnStartWithUsage(context.Background(), fakeModel{text: "token摘要"}, &msgs, &out, 8500, false) {
		t.Fatalf("expected token-ratio compaction to fire, out=%q", out.String())
	}
	if !strings.Contains(msgs[0].Blocks[0].Text, "token摘要") {
		t.Fatalf("expected summary message, got %+v", msgs[0])
	}
}

// force=true(超窗自救):即使尾部是普通 user 消息也能强制压缩旧历史。
func TestTurnCompactorForceOverflowRecovery(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: strings.Repeat("旧问", 100)}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "旧答"}}},
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "当前新问"}}},
	}
	tc := NewTurnCompactor(nil)
	var out strings.Builder
	if !tc.CompactAtTurnStartWithUsage(context.Background(), fakeModel{text: "紧急摘要"}, &msgs, &out, 0, true) {
		t.Fatalf("force compaction must succeed")
	}
	if len(msgs) != 3 || !strings.Contains(msgs[0].Blocks[0].Text, "紧急摘要") || msgs[2].Blocks[0].Text != "当前新问" {
		t.Fatalf("unexpected msgs after force compact: %+v", msgs)
	}
}
